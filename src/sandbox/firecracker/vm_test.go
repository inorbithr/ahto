package firecracker

import (
	"encoding/json"
	"strings"
	"testing"
)

// goodConfig is what GET /vm/config answers for machine{VCPU: 1, MemMiB: 256}.
const goodConfig = `{"machine-config":{"vcpu_count":1,"mem_size_mib":256,"smt":false},
 "drives":[{"drive_id":"rootfs","path_on_host":"/rootfs.ext4","is_root_device":true,"is_read_only":true},
           {"drive_id":"work","path_on_host":"/work.ext4","is_root_device":false,"is_read_only":false}],
 "vsock":{"guest_cid":3,"uds_path":"/vsock/v.sock"},"network-interfaces":[],"balloon":null,"mmds-config":null}`

func TestCheckVersion(t *testing.T) {
	for _, v := range []string{"1.17.0", "1.18.0", "v1.18.0", "2.0.0", "1.18.0-dev"} {
		if err := checkVersion(v); err != nil {
			t.Errorf("%s refused: %v", v, err)
		}
	}
	for _, v := range []string{"1.16.2", "1.16.9", "0.25.0", "", "1.18", "x.y.z", "1.-1.0"} {
		if err := checkVersion(v); err == nil {
			t.Errorf("%s accepted", v)
		}
	}
}

func TestCheckConfigRefusesExtraDevices(t *testing.T) {
	m := machine{VCPU: 1, MemMiB: 256}
	var good vmConfig
	if err := json.Unmarshal([]byte(goodConfig), &good); err != nil {
		t.Fatal(err)
	}
	if err := m.checkConfig(good); err != nil {
		t.Fatalf("good config: %v", err)
	}
	for name, patch := range map[string]func(*vmConfig){
		"net": func(c *vmConfig) {
			c.NetworkInterfaces = json.RawMessage(`[{"iface_id":"eth0","host_dev_name":"tap0"}]`)
		},
		"balloon":   func(c *vmConfig) { c.Balloon = json.RawMessage(`{"amount_mib":64}`) },
		"hotplug":   func(c *vmConfig) { c.MemoryHotplug = json.RawMessage(`{"total_size_mib":1024}`) },
		"mmds":      func(c *vmConfig) { c.MMDS = json.RawMessage(`{"network_interfaces":["eth0"]}`) },
		"pmem":      func(c *vmConfig) { c.Pmem = json.RawMessage(`[{"id":"p"}]`) },
		"enclave":   func(c *vmConfig) { c.Enclave = json.RawMessage(`{"cid":5}`) },
		"memory":    func(c *vmConfig) { c.MachineConfig.MemSizeMiB = 4096 },
		"smt":       func(c *vmConfig) { c.MachineConfig.SMT = true },
		"rw root":   func(c *vmConfig) { c.Drives[0].IsReadOnly = false },
		"3 drives":  func(c *vmConfig) { c.Drives = append(c.Drives, drive{DriveID: "x", PathOnHost: "/x"}) },
		"host path": func(c *vmConfig) { c.Drives[1].PathOnHost = "/etc/shadow" },
		"no vsock":  func(c *vmConfig) { c.Vsock = nil },
		"vsock cid": func(c *vmConfig) { c.Vsock = &vsockDev{GuestCID: 2, UDSPath: jailVsock} },
	} {
		var c vmConfig
		_ = json.Unmarshal([]byte(goodConfig), &c)
		patch(&c)
		if err := m.checkConfig(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBootArgs(t *testing.T) {
	for _, bad := range []string{"console=", "mitigations=off", "nokaslr", "init=/bin/sh"} {
		if strings.Contains(bootArgs, bad) {
			t.Errorf("boot args hold %q", bad)
		}
	}
}
