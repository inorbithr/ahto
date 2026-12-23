package sysmem

import (
	"io"
	"os"
	pathpkg "path"
	"strconv"
	"strings"
)

// Cgroup is what this process's own cgroup v2 says about memory. Zero fields are unknown.
type Cgroup struct {
	// Limit is the lowest memory.max from the own group up to the root, in bytes; 0 for none.
	Limit uint64
	// Current is memory.current of the own group; OOMKill is the oom_kill counter of its
	// memory.events (kills inside the group since it was made).
	Current, OOMKill uint64
	// MachineOOMKill is the kernel's own count of the programs it killed for memory on the
	// whole machine since it booted (oom_kill in /proc/vmstat; every container's kills are in
	// it), and Boot is the id of that boot. Two counts compare only within one boot. Boot is
	// "" when either could not be read, and the count then says nothing.
	MachineOOMKill uint64
	Boot           string
}

// counter is the value of the line "name value" in text, and whether there is one.
func counter(text, name string) (uint64, bool) {
	for l := range strings.SplitSeq(text, "\n") {
		if v, ok := strings.CutPrefix(l, name+" "); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// addMachine sets c's machine facts from the texts of /proc/vmstat and the boot id.
func (c *Cgroup) addMachine(vmstat, boot string) {
	if n, ok := counter(vmstat, "oom_kill"); ok {
		c.MachineOOMKill, c.Boot = n, strings.TrimSpace(boot)
	}
}

// cgroupDirs is the directories below root from the group the "0::/path" line of a cgroup
// file names up to the root, own group first; nil when the file has no v2 line.
func cgroupDirs(self string) []string {
	var path string
	for _, l := range strings.Split(self, "\n") {
		if p, ok := strings.CutPrefix(l, "0::"); ok {
			path = p
		}
	}
	if path == "" {
		return nil
	}
	var dirs []string
	for dir := strings.TrimPrefix(pathpkg.Clean("/"+path), "/"); ; dir = pathpkg.Dir(dir) {
		dirs = append(dirs, dir)
		if dir == "." || dir == "" {
			return dirs
		}
	}
}

// readSmall is the text of the file name below r, "" when it cannot be read.
func readSmall(r *os.Root, name string) string {
	f, err := r.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, 4096))
	return string(b)
}

// cgroupIn is Cgroup for a cgroup file's text self and the cgroup mount root.
func cgroupIn(root, self string) Cgroup {
	dirs := cgroupDirs(self)
	if dirs == nil {
		return Cgroup{}
	}
	// os.Root keeps every read under root, whatever the cgroup file says.
	r, err := os.OpenRoot(root)
	if err != nil {
		return Cgroup{}
	}
	defer func() { _ = r.Close() }()
	var c Cgroup
	for i, dir := range dirs {
		if n, err := strconv.ParseUint(strings.TrimSpace(readSmall(r, pathpkg.Join(dir, "memory.max"))), 10, 64); err == nil && n > 0 && (c.Limit == 0 || n < c.Limit) {
			c.Limit = n
		}
		if i > 0 {
			continue
		}
		c.Current, _ = strconv.ParseUint(strings.TrimSpace(readSmall(r, pathpkg.Join(dir, "memory.current"))), 10, 64)
		c.OOMKill, _ = counter(readSmall(r, pathpkg.Join(dir, "memory.events")), "oom_kill")
	}
	return c
}

// cgroupLimitIn is CgroupLimit for a cgroup file's text self and the cgroup mount root.
func cgroupLimitIn(root, self string) uint64 { return cgroupIn(root, self).Limit }
