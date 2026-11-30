package firecracker

import (
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
)

func validConfig() Config {
	return Config{Jailer: "/opt/fc/jailer", Firecracker: "/opt/fc/firecracker", Kernel: "/opt/fc/vmlinux",
		Rootfs: "/opt/fc/rootfs.ext4", BaseDir: "/srv/jails"}
}

func TestConfigDefaults(t *testing.T) {
	c, err := validConfig().withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	if c.ParentCgroup != "ahto-sandbox" || c.UIDBase != 900000 || c.MaxSandboxes != 64 || c.BootTimeout != 30*time.Second {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestConfigRefused(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"relative jailer":   func(c *Config) { c.Jailer = "jailer" },
		"empty kernel":      func(c *Config) { c.Kernel = "" },
		"relative base":     func(c *Config) { c.BaseDir = "jails" },
		"relative mkfs":     func(c *Config) { c.Mkfs = "mkfs.ext4" },
		"cgroup path":       func(c *Config) { c.ParentCgroup = "../system.slice" },
		"cgroup nested":     func(c *Config) { c.ParentCgroup = "a/b" },
		"root uid range":    func(c *Config) { c.UIDBase = 1 },
		"uid overflow":      func(c *Config) { c.UIDBase = 1<<31 - 10 },
		"too many":          func(c *Config) { c.MaxSandboxes = 5000 },
		"negative count":    func(c *Config) { c.MaxSandboxes = -1 },
		"negative deadline": func(c *Config) { c.BootTimeout = -time.Second },
	} {
		c := validConfig()
		edit(&c)
		if _, err := c.withDefaults(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestResolve(t *testing.T) {
	s, err := resolve(sandbox.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.id, "sb-") || len(s.id) != 19 || !sandbox.ValidID(s.id) {
		t.Fatalf("id %q", s.id)
	}
	if s.machine.VCPU != DefaultVCPU || s.machine.MemMiB != DefaultMemMiB || s.workMiB != DefaultWorkMiB {
		t.Fatalf("defaults: %+v", s)
	}
	s2, _ := resolve(sandbox.Spec{})
	if s2.id == s.id {
		t.Fatal("two generated ids are equal")
	}
	s, err = resolve(sandbox.Spec{ID: "job-7", VCPU: 2, MemMiB: 1024, WorkMiB: 64, Egress: &sandbox.Egress{Hosts: []string{"github.com"}}})
	if err != nil || s.id != "job-7" || s.machine != (machine{VCPU: 2, MemMiB: 1024}) || s.workMiB != 64 {
		t.Fatalf("%+v %v", s, err)
	}
	for name, spec := range map[string]sandbox.Spec{
		"bad id":         {ID: "../x"},
		"too many cpus":  {VCPU: MaxVCPU + 1},
		"negative cpus":  {VCPU: -1},
		"small memory":   {MemMiB: 64},
		"large memory":   {MemMiB: MaxMemMiB + 1},
		"small disk":     {WorkMiB: 8},
		"large disk":     {WorkMiB: MaxWorkMiB + 1},
		"egress no host": {Egress: &sandbox.Egress{}},
	} {
		if _, err := resolve(spec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCapabilities(t *testing.T) {
	var p Provider
	c := p.Capabilities()
	if p.Name() != "firecracker" || c.Isolation != "microvm" || c.Network != "egress-gate" || c.MaxVCPU != MaxVCPU {
		t.Fatalf("%s %+v", p.Name(), c)
	}
}
