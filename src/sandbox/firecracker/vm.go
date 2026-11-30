package firecracker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// MinVersion is the oldest Firecracker the provider runs. Older releases lack the jailer
// fix of 2026-01-23 (GHSA-36j2-f825-qvgc).
const MinVersion = "1.17.0"

// GuestInit is where the image puts the guest agent; the kernel starts it as PID 1.
const GuestInit = "/sbin/ahto-guest"

// bootArgs keeps the boot short and the guest quiet: no serial console, no modules, a
// reboot that exits the VMM, and no self-tests. Firecracker adds pci=off. Mitigations
// stay on.
const bootArgs = "reboot=k panic=1 nomodule 8250.nr_uarts=0 i8042.noaux i8042.nomux " +
	"i8042.nopnp i8042.dumbkbd swiotlb=noforce cryptomgr.notests quiet loglevel=0 init=" + GuestInit

// Paths inside the jail. Firecracker resolves them after chroot.
const (
	jailKernel = "/vmlinux"
	jailRootfs = "/rootfs.ext4"
	jailWork   = "/work.ext4"
	jailVsock  = "/vsock/v.sock"
	jailAPI    = "/run/firecracker.socket"
	guestCID   = 3
)

// checkVersion refuses a VMM older than MinVersion or a version it cannot read.
func checkVersion(v string) error {
	got, ok := parseVersion(v)
	if !ok {
		return fmt.Errorf("firecracker: cannot read VMM version %q", v)
	}
	min, _ := parseVersion(MinVersion)
	for i := range got {
		if got[i] != min[i] {
			if got[i] < min[i] {
				return fmt.Errorf("firecracker: VMM %s is older than the minimum %s", v, MinVersion)
			}
			return nil
		}
	}
	return nil
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	v, _, _ = strings.Cut(v, "-") // 1.18.0-dev
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// machine is what the provider configures in one VM.
type machine struct {
	VCPU, MemMiB int
}

// configure lists the API calls that set up a VM, in order.
func (m machine) configure() []struct {
	path string
	body any
} {
	return []struct {
		path string
		body any
	}{
		{"/machine-config", machineConfig{VCPUCount: m.VCPU, MemSizeMiB: m.MemMiB}},
		{"/boot-source", bootSource{KernelImagePath: jailKernel, BootArgs: bootArgs}},
		{"/drives/rootfs", drive{DriveID: "rootfs", PathOnHost: jailRootfs, IsRootDevice: true, IsReadOnly: true}},
		{"/drives/work", drive{DriveID: "work", PathOnHost: jailWork}},
		{"/vsock", vsockDev{GuestCID: guestCID, UDSPath: jailVsock}},
	}
}

// checkConfig refuses a VM whose configuration is not exactly what configure set: any
// network interface, balloon, hotplug memory, MMDS, pmem, entropy or enclave device, a
// drive other than the read-only root and the work disk, or other memory and CPUs.
func (m machine) checkConfig(c vmConfig) error {
	for name, raw := range map[string]json.RawMessage{
		"network interface": c.NetworkInterfaces, "balloon": c.Balloon, "memory hotplug": c.MemoryHotplug,
		"MMDS": c.MMDS, "pmem": c.Pmem, "entropy": c.Entropy, "enclave": c.Enclave,
	} {
		if present(raw) {
			return fmt.Errorf("firecracker: the VM has a %s device, which the provider never sets", name)
		}
	}
	if c.MachineConfig.VCPUCount != m.VCPU || c.MachineConfig.MemSizeMiB != m.MemMiB || c.MachineConfig.SMT {
		return fmt.Errorf("firecracker: machine config is %+v, not the %d vCPUs and %d MiB set", c.MachineConfig, m.VCPU, m.MemMiB)
	}
	want := map[string]drive{
		"rootfs": {DriveID: "rootfs", PathOnHost: jailRootfs, IsRootDevice: true, IsReadOnly: true},
		"work":   {DriveID: "work", PathOnHost: jailWork},
	}
	if len(c.Drives) != len(want) {
		return fmt.Errorf("firecracker: the VM has %d drives, not %d", len(c.Drives), len(want))
	}
	for _, d := range c.Drives {
		if w, ok := want[d.DriveID]; !ok || w != d {
			return fmt.Errorf("firecracker: unexpected drive %+v", d)
		}
	}
	if c.Vsock == nil || c.Vsock.GuestCID != guestCID || c.Vsock.UDSPath != jailVsock {
		return fmt.Errorf("firecracker: vsock is %+v, not CID %d at %s", c.Vsock, guestCID, jailVsock)
	}
	return nil
}

func present(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && !bytes.Equal(t, []byte("null")) && !bytes.Equal(t, []byte("[]")) && !bytes.Equal(t, []byte("{}"))
}
