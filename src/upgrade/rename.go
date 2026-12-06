package upgrade

import (
	"time"
)

// Right after a file is written, a virus scanner or indexer can hold it open for a moment
// without delete sharing, and Windows then refuses to rename it. renameRetry tries again,
// with a growing wait, while retryable says the error is that kind, for at most limit.
// Any other error returns at once.
const (
	renameLimit = 5 * time.Second
	renameFirst = 25 * time.Millisecond
	renameMax   = 500 * time.Millisecond
)

func renameRetry(rename func(from, to string) error, retryable func(error) bool, limit, first time.Duration, from, to string) error {
	deadline := time.Now().Add(limit)
	wait := first
	for {
		err := rename(from, to)
		if err == nil || !retryable(err) || !time.Now().Add(wait).Before(deadline) {
			return err
		}
		time.Sleep(wait)
		wait = min(2*wait, renameMax)
	}
}
