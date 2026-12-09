//go:build darwin

package history

import (
	"os/exec"
)

// sandboxExec is macOS's sandbox launcher. It is deprecated by Apple but works without root;
// the profile allows everything except the network.
const sandboxExec = "/usr/bin/sandbox-exec"

const noNetworkProfile = "(version 1)(allow default)(deny network*)"

// isolateNetwork runs cmd under sandbox-exec with a profile that denies the network.
func isolateNetwork(cmd *exec.Cmd) error {
	cmd.Args = append([]string{sandboxExec, "-p", noNetworkProfile}, cmd.Args...)
	cmd.Path = sandboxExec
	return nil
}
