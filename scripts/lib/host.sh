# shellcheck shell=bash
# host.sh holds what the speed scripts read from the machine they run on. Source it, do not
# run it:
#   . "$(dirname "$0")/lib/host.sh"

# loadavg prints the 1-minute load average (macOS: sysctl, Linux: /proc/loadavg).
loadavg() {
	if [[ $(uname) == Darwin ]]; then sysctl -n vm.loadavg | tr -d '{}' | awk '{print $1}'
	else awk '{print $1}' /proc/loadavg; fi
}
