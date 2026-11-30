//go:build unix && !linux

package guest

import (
	"errors"
	"os/exec"
)

func startCgroup(*exec.Cmd, string) (group, error) {
	return nil, errors.New("cgroups need Linux")
}
