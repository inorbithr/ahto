package agent

import (
	"strconv"
	"sync"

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
}

// count is how many detached runs person has, and how many the gateway has.
func (d *detached) count(person string) (mine, gateway int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.person[person], d.total
}

// admit takes a place for a detached run of person under the caps (0 refuses every run)
// and returns the function that gives it back, which is safe to call twice. A refusal is
// RESOURCE_EXHAUSTED with the reason and the facts a program reads.
func (d *detached) admit(person string, perPerson, gateway int) (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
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
	var once sync.Once
	return func() {
		once.Do(func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.person[person]--; d.person[person] <= 0 {
				delete(d.person, person)
			}
			d.total--
		})
	}, nil
}
