//go:build !unix

package agent

import "errors"

func (u *runUser) checkHome() error { return errors.New("running as another user needs a Unix system") }

func dataOwner() int { return -1 }

func (u *runUser) chownDir(string) error {
	return errors.New("running as another user needs a Unix system")
}
