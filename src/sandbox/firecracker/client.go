package firecracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// client talks to one Firecracker process over its API socket. It covers only the calls
// the provider makes. The answers come from a process that runs guest-facing code, so
// every body read is bounded.
type client struct {
	http *http.Client
}

// maxBody bounds an API answer. The largest is GET /vm/config, a few KiB.
const maxBody = 1 << 20

// newClient returns a client that reaches the API through dial. The provider passes a
// dial that opens the jail's socket without following a symlink (vsock.DialUnix): the
// jail owns the directory the socket is in.
func newClient(dial func(ctx context.Context) (net.Conn, error)) *client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx)
		},
		DisableCompression: true,
		MaxIdleConns:       1,
		IdleConnTimeout:    30 * time.Second,
	}
	return &client{http: &http.Client{Transport: tr, Timeout: 10 * time.Second}}
}

func (c *client) close() { c.http.CloseIdleConnections() }

// apiError is an answer outside 2xx, with Firecracker's fault_message.
type apiError struct {
	Method, Path string
	Status       int
	Fault        string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("firecracker: %s %s: %d %s", e.Method, e.Path, e.Status, e.Fault)
}

func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("firecracker: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("firecracker: %s %s: %w", method, path, err)
	}
	if len(b) > maxBody {
		return fmt.Errorf("firecracker: %s %s: answer over %d bytes", method, path, maxBody)
	}
	if resp.StatusCode/100 != 2 {
		var f struct {
			Fault string `json:"fault_message"`
		}
		_ = json.Unmarshal(b, &f)
		if f.Fault == "" {
			f.Fault = http.StatusText(resp.StatusCode)
		}
		return &apiError{Method: method, Path: path, Status: resp.StatusCode, Fault: f.Fault}
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("firecracker: %s %s: %w", method, path, err)
		}
	}
	return nil
}

// API bodies, as the v1.18.0 spec names them.

type machineConfig struct {
	VCPUCount  int  `json:"vcpu_count"`
	MemSizeMiB int  `json:"mem_size_mib"`
	SMT        bool `json:"smt"`
}

type bootSource struct {
	KernelImagePath string `json:"kernel_image_path"`
	BootArgs        string `json:"boot_args"`
}

type drive struct {
	DriveID      string `json:"drive_id"`
	PathOnHost   string `json:"path_on_host"`
	IsRootDevice bool   `json:"is_root_device"`
	IsReadOnly   bool   `json:"is_read_only"`
}

type vsockDev struct {
	GuestCID uint32 `json:"guest_cid"`
	UDSPath  string `json:"uds_path"`
}

type action struct {
	ActionType string `json:"action_type"`
}

type instanceInfo struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	VMMVersion string `json:"vmm_version"`
	AppName    string `json:"app_name"`
}

// vmConfig is GET /vm/config. Fields the provider never sets are kept raw: any value
// there means the VM has a device it must not have.
type vmConfig struct {
	MachineConfig     machineConfig   `json:"machine-config"`
	Drives            []drive         `json:"drives"`
	Vsock             *vsockDev       `json:"vsock"`
	NetworkInterfaces json.RawMessage `json:"network-interfaces"`
	Balloon           json.RawMessage `json:"balloon"`
	MemoryHotplug     json.RawMessage `json:"memory-hotplug"`
	MMDS              json.RawMessage `json:"mmds-config"`
	Entropy           json.RawMessage `json:"entropy"`
	Pmem              json.RawMessage `json:"pmem"`
	Enclave           json.RawMessage `json:"enclave"`
}

func (c *client) info(ctx context.Context) (instanceInfo, error) {
	var i instanceInfo
	err := c.do(ctx, http.MethodGet, "/", nil, &i)
	return i, err
}

func (c *client) vmConfig(ctx context.Context) (vmConfig, error) {
	var v vmConfig
	err := c.do(ctx, http.MethodGet, "/vm/config", nil, &v)
	return v, err
}

func (c *client) put(ctx context.Context, path string, body any) error {
	return c.do(ctx, http.MethodPut, path, body, nil)
}

// waitReady polls GET / until the API answers or ctx ends.
func (c *client) waitReady(ctx context.Context) (instanceInfo, error) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		i, err := c.info(short)
		cancel()
		if err == nil {
			return i, nil
		}
		var api *apiError
		if errors.As(err, &api) {
			return i, err
		}
		select {
		case <-ctx.Done():
			return i, fmt.Errorf("firecracker: API socket never answered: %w", err)
		case <-tick.C:
		}
	}
}
