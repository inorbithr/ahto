#!/bin/bash
# Third pass: a line uprobe through the kernel's own tracefs uprobe_events (no bpftrace),
# reading a register and a stack slot at line 28, and its cost per hit.
set -u
cd /spike/svc
export GOFLAGS=-buildvcs=false
apt-get update -qq >/dev/null 2>&1 && apt-get install -y -qq binutils >/dev/null 2>&1
mount -t tracefs nodev /sys/kernel/tracing 2>/dev/null
T=/sys/kernel/tracing
go build -o /tmp/svc .
ADDR=$(go tool objdump -s 'main.work$' /tmp/svc | awk '/main.go:28/{print $2; exit}')
go tool objdump -s 'main.work$' /tmp/svc | grep -A1 "$ADDR"
# file offset of the line's address: vaddr - segment vaddr + segment file offset
read SOFF SVA <<<$(readelf -lW /tmp/svc | awk '$1=="LOAD" && / R E / {print $2, $3; exit}')
FOFF=$(printf '0x%x' $(( ADDR - SVA + SOFF )))
echo "line28 vaddr=$ADDR text_seg_off=$SOFF text_seg_vaddr=$SVA file_off=$FOFF"

echo "== I tracefs uprobe at line 28: len(label) in x1, total at 80(sp), seconds 3 to 6"
/tmp/svc -secs 9 & P=$!; sleep 3
echo "p:spike/line28 /tmp/svc:$FOFF len_label=%x1:s64 total=+80(%sp):s64" > $T/uprobe_events && echo 1 > $T/events/spike/line28/enable
head -c 600 $T/trace_pipe | head -3 &
sleep 3
echo 0 > $T/events/spike/line28/enable; cat $T/uprobe_profile; echo "-:spike/line28" >> $T/uprobe_events
wait $P; echo "svc exit=$?"

echo "== J same probe, counting only (no trace output), seconds 3 to 6"
/tmp/svc -secs 9 & P=$!; sleep 3
echo "p:spike/line28 /tmp/svc:$FOFF" > $T/uprobe_events && echo 1 > $T/events/spike/line28/enable
echo 0 > $T/tracing_on
sleep 3
echo 0 > $T/events/spike/line28/enable; cat $T/uprobe_profile; echo "-:spike/line28" >> $T/uprobe_events; echo 1 > $T/tracing_on
wait $P; echo "svc exit=$?"
