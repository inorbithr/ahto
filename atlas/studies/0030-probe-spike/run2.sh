#!/bin/bash
# Second pass: a line uprobe with --unsafe, and dlv trace given time to detach cleanly.
set -u
cd /spike/svc
export GOFLAGS=-buildvcs=false
apt-get update -qq >/dev/null 2>&1 && apt-get install -y -qq bpftrace >/dev/null 2>&1
go install github.com/go-delve/delve/cmd/dlv@v1.27.2 >/dev/null 2>&1
mount -t tracefs nodev /sys/kernel/tracing 2>/dev/null; mount -t debugfs nodev /sys/kernel/debug 2>/dev/null
go build -o /tmp/svc .
ADDR=$(go tool objdump -s 'main.work$' /tmp/svc | awk '/main.go:28/{print $2; exit}')
START=$(go tool nm /tmp/svc | awk '$3=="main.work"{print $1}')
OFF=$((0x${ADDR#0x} - 0x$START)); echo "line28 offset=$OFF"

echo "== E2 bpftrace --unsafe uprobe at line 28, reading R1 and R5 (registers live there), seconds 3 to 6"
/tmp/svc -secs 9 & P=$!; sleep 3
bpftrace --unsafe -e "uprobe:/tmp/svc:main.work+$OFF { @hits = count(); @r1 = max(reg(\"r1\")); @r5 = lhist(reg(\"r5\"), 0, 16, 1); }" > /tmp/bt2.out 2>&1 & B=$!
sleep 3; kill -INT $B; wait $B; wait $P; echo "svc exit=$?"; cat /tmp/bt2.out

echo "== B2 dlv trace (ptrace) seconds 3 to 6, then SIGINT and 6 s to detach"
/tmp/svc -secs 14 & P=$!; sleep 3
dlv trace --pid $P 'main.work' > /tmp/dlvtrace.out 2>&1 & D=$!
sleep 3; kill -INT $D; sleep 6; kill -0 $D 2>/dev/null && echo "dlv still running"
wait $P; echo "svc exit=$?"; echo "dlv trace lines: $(grep -c 'main.work' /tmp/dlvtrace.out)"; tail -3 /tmp/dlvtrace.out
