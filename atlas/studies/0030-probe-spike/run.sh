#!/bin/bash
# Runs inside a throwaway container: docker run --rm --privileged -v <spike>:/spike golang:1.27-bookworm bash /spike/run.sh
set -u
cd /spike/svc
export GOFLAGS=-buildvcs=false
echo "== env"; uname -srm; go version
apt-get update -qq >/dev/null 2>&1 && apt-get install -y -qq bpftrace binutils >/dev/null 2>&1
bpftrace --version
go install github.com/go-delve/delve/cmd/dlv@v1.27.2 >/dev/null 2>&1; dlv version | head -2
mount -t tracefs nodev /sys/kernel/tracing 2>/dev/null; mount -t debugfs nodev /sys/kernel/debug 2>/dev/null

go build -o /tmp/svc . && go build -gcflags='all=-N -l' -o /tmp/svc-nl .

echo "== probe line 28 in the optimized build"
go tool objdump -s 'main.work$' /tmp/svc | grep -E 'main.go:(22|28)' | head -12
ADDR=$(go tool objdump -s 'main.work$' /tmp/svc | awk '/main.go:28/{print $2; exit}')
START=$(go tool nm /tmp/svc | awk '$3=="main.work"{print $1}')
OFF=$((0x${ADDR#0x} - 0x$START)); echo "work=0x$START line28=$ADDR offset=$OFF"

echo "== A baseline (8 s)"
/tmp/svc -secs 8

echo "== B dlv trace (ptrace) attached from second 3 to 6 (10 s run)"
/tmp/svc -secs 10 & P=$!; sleep 3
dlv trace --pid $P 'main.work' > /tmp/dlvtrace.out 2>&1 & D=$!; sleep 3; kill -INT $D; sleep 1; kill -9 $D 2>/dev/null
wait $P; echo "dlv trace lines: $(grep -c 'main.work' /tmp/dlvtrace.out)"; head -4 /tmp/dlvtrace.out

echo "== C dlv trace --ebpf"
/tmp/svc -secs 4 & P=$!; sleep 1
dlv trace --ebpf --pid $P 'main.work' 2>&1 | head -5 & sleep 2; pkill -INT -f 'dlv trace' ; wait $P

echo "== D bpftrace uprobe at function entry, reading arg i (R0 on arm64), from second 3 to 6"
/tmp/svc -secs 10 & P=$!; sleep 3
bpftrace -e "uprobe:/tmp/svc:main.work { @hits = count(); @i_max = max(reg(\"r0\")); }" > /tmp/bt1.out 2>&1 & B=$!
sleep 3; kill -INT $B; wait $B; wait $P; cat /tmp/bt1.out

echo "== E bpftrace uprobe at line 28 (offset $OFF), from second 3 to 6"
/tmp/svc -secs 10 & P=$!; sleep 3
bpftrace -e "uprobe:/tmp/svc:main.work+$OFF { @hits = count(); }" > /tmp/bt2.out 2>&1 & B=$!
sleep 3; kill -INT $B; wait $B; wait $P; cat /tmp/bt2.out

echo "== F uretprobe on main.work (Go stack moves)"
/tmp/svc -secs 6 & P=$!; sleep 2
bpftrace -e "uretprobe:/tmp/svc:main.work { @r = count(); }" > /tmp/bt3.out 2>&1 & B=$!
sleep 3; kill -INT $B; wait $B; wait $P; echo "svc exit=$?"; cat /tmp/bt3.out

echo "== G locals at line 28 with dlv, optimized build"
printf 'break main.go:28\ncontinue\nargs\nlocals\nexit -c\n' | dlv exec /tmp/svc --allow-non-terminal-interactive=true -- -secs 2 2>&1 | grep -vE '^\s*$' | head -20
echo "== H locals at line 28 with dlv, -N -l build"
printf 'break main.go:28\ncontinue\nargs\nlocals\nexit -c\n' | dlv exec /tmp/svc-nl --allow-non-terminal-interactive=true -- -secs 2 2>&1 | grep -vE '^\s*$' | head -20
echo "== DWARF location lists for work's variables, optimized build"
objdump --dwarf=info /tmp/svc 2>/dev/null | awk '/DW_AT_name.*: work$/{f=1} f&&/DW_TAG_subprogram/&&n++>0{exit} f' | grep -E 'DW_AT_name|DW_AT_location' | head -16
