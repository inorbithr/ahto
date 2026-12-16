package agent

import (
	"context"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/inorbithr/ahto/src/protocol"
)

// ReasonTooManyDetachedRuns is the ErrorInfo reason of a keep_running run refused for the
// caps agents.max_detached_per_person and agents.max_detached. Its metadata has cap
// (person or gateway), limit and count, and for the gateway cap person_limit and person_count.
const ReasonTooManyDetachedRuns = "too_many_detached_runs"

// ReasonKeepRunningNeedsRunTable is the reason of a keep_running run on a server with no run
// table: the table is where a run that outlived its call is read.
const ReasonKeepRunningNeedsRunTable = "keep_running_needs_run_table"

// detached counts the runs that live on after their call (RunRequest.keep_running), by the
// person that started them. A run is in it from its admission until its row ended.
type detached struct {
	mu     sync.Mutex
	person map[string]int
	total  int
	// cancel holds the cancel function of every kept run, so a closing gateway can stop them
	// all; closing is set by stopAll, after which no run is admitted.
	cancel  map[uint64]context.CancelFunc
	next    uint64
	closing bool
	live    sync.WaitGroup
}

// ReasonShuttingDown is the reason of a keep_running run refused while the gateway closes.
const ReasonShuttingDown = "shutting_down"

// KeptStopWait is how long a closing gateway waits for the kept runs it cancelled to end and
// record their final state, before it goes on closing the run table.
const KeptStopWait = 30 * time.Second

// stopAll cancels every kept run and refuses new ones. It waits up to wait for the runs to
// end (their rows final, their places given back) and says how many were still going.
func (d *detached) stopAll(wait time.Duration) (left int) {
	d.mu.Lock()
	d.closing = true
	for _, c := range d.cancel {
		c()
	}
	d.mu.Unlock()
	done := make(chan struct{})
	go func() { d.live.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(wait):
	}
	_, left = d.count("")
	return left
}

// count is how many detached runs person has, and how many the gateway has.
func (d *detached) count(person string) (mine, gateway int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.person[person], d.total
}

// admit takes a place for a detached run of person under the caps (0 refuses every run)
// and returns the function that gives it back, which is safe to call twice. cancel is the
// run's cancel function, kept until it is given back so stopAll can reach it. A refusal is
// RESOURCE_EXHAUSTED with the reason and the facts a program reads.
func (d *detached) admit(person string, perPerson, gateway int, cancel context.CancelFunc) (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing {
		return nil, protocol.ReasonStatus(codes.Unavailable, ReasonShuttingDown, "the gateway is closing; no run is kept now", nil)
	}
	mine := d.person[person]
	var md map[string]string
	switch {
	case mine >= perPerson:
		md = map[string]string{"cap": "person", "limit": strconv.Itoa(perPerson), "count": strconv.Itoa(mine)}
	case d.total >= gateway:
		md = map[string]string{
			"cap": "gateway", "limit": strconv.Itoa(gateway), "count": strconv.Itoa(d.total),
			"person_limit": strconv.Itoa(perPerson), "person_count": strconv.Itoa(mine),
		}
	}
	if md != nil {
		return nil, protocol.ReasonStatus(codes.ResourceExhausted, ReasonTooManyDetachedRuns,
			"too many runs are kept running: "+md["cap"]+" limit "+md["limit"]+" (agents.max_detached_per_person, agents.max_detached); wait for one to end", md)
	}
	if d.person == nil {
		d.person = map[string]int{}
	}
	d.person[person]++
	d.total++
	d.live.Add(1)
	if d.cancel == nil {
		d.cancel = map[uint64]context.CancelFunc{}
	}
	d.next++
	key := d.next
	d.cancel[key] = cancel
	var once sync.Once
	return func() {
		once.Do(func() {
			defer d.live.Done()
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.cancel, key)
			if d.person[person]--; d.person[person] <= 0 {
				delete(d.person, person)
			}
			d.total--
		})
	}, nil
}
