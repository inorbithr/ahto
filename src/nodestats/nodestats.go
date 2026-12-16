// Package nodestats measures what this node uses and signs it with the node's key
// (atlas/rfc/0037): the build, CPU, memory and what the node's stores take on disk. The
// document is what GetNodeStats answers. It names no network and no peer, and its body
// holds no path, host name, user name, address or repository name.
//
// A figure the operating system cannot measure is left out, never zero: every number in
// the body is a pointer that is nil when it is absent.
package nodestats

import (
	"context"
	"crypto"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/internal/diskfree"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/perf"
)

const (
	// Schema is the document's version.
	Schema = "ahto.node.stats/v1"
	// Domain is prepended to the body before it is hashed and signed, so a signature made
	// for another purpose (a sign-in challenge, an invite) never checks as a snapshot.
	Domain = "ahto/node-stats/v1\n"

	// DefaultWindow, MinWindow and MaxWindow are the CPU window in seconds.
	DefaultWindow = 10
	MinWindow     = 1
	MaxWindow     = 60

	// WalkLimit is how long measuring one store's size may take before it is left out.
	WalkLimit = 2 * time.Second
)

// Stores are the fixed names of the sizes in Disk.Stores.
var Stores = []string{"lake", "tasks", "runs", "debug"}

// Document is the signed answer.
type Document struct {
	Schema      string `json:"schema"`
	Body        string `json:"body"` // Body as JSON; the signature covers these bytes
	Fingerprint string `json:"fingerprint"`
	Key         string `json:"key"`       // the signer's log key, hex
	Signature   string `json:"signature"` // base64
}

// Body is what was measured.
type Body struct {
	MeasuredAt    string `json:"measured_at"`
	WindowSeconds int    `json:"window_seconds"`
	Build         Build  `json:"build"`
	CPU           CPU    `json:"cpu"`
	Memory        Memory `json:"memory"`
	Disk          Disk   `json:"disk"`
	// Ingest is the remote debug intake's counters; absent when it has taken no request.
	Ingest *Ingest `json:"ingest,omitempty"`
}

// Ingest counts what the remote debug intake did, by route (issue #785). Unauthorized1m is
// the 401s of the current minute; Alerting says it passed AlertPerMinute.
type Ingest struct {
	Routes         map[string]IngestRoute `json:"routes"`
	Unauthorized1m int                    `json:"unauthorized_last_minute"`
	AlertPerMinute int                    `json:"alert_per_minute"`
	Alerting       bool                   `json:"alerting"`
}

// IngestRoute is the count of one intake route since the gateway started.
type IngestRoute struct {
	Accepted uint64 `json:"accepted"`
	// AcceptedShared and AcceptedSender split Accepted by the credential that opened the
	// request: the shared token or a per-sender token (issues #779, #912).
	AcceptedShared uint64 `json:"accepted_shared"`
	AcceptedSender uint64 `json:"accepted_sender"`
	Unauthorized   uint64 `json:"unauthorized"`
	Failed         uint64 `json:"failed"`
}

// Build is the binary that runs.
type Build struct {
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	StartedAt string `json:"started_at,omitempty"`
}

// CPU is the processor use.
type CPU struct {
	Logical        int      `json:"logical"`
	ProcessSeconds *float64 `json:"process_seconds,omitempty"` // user plus system, since the start
	ProcessCores   *float64 `json:"process_cores,omitempty"`   // the same over the window, in cores
	Load1m         *float64 `json:"load_1m,omitempty"`
}

// Memory is the memory use, in bytes.
type Memory struct {
	GoBytes               uint64  `json:"go_bytes"`
	HeapLiveBytes         uint64  `json:"heap_live_bytes"`
	PeakRSSBytes          *uint64 `json:"peak_rss_bytes,omitempty"`
	MachineBytes          *uint64 `json:"machine_bytes,omitempty"`
	MachineAvailableBytes *uint64 `json:"machine_available_bytes,omitempty"`
}

// Disk is what the stores take. A store that is not there, or whose walk timed out, has
// no entry; TimedOut names the ones that timed out.
type Disk struct {
	Stores          map[string]int64 `json:"stores,omitempty"`
	TimedOut        []string         `json:"timed_out,omitempty"`
	FilesystemBytes *uint64          `json:"filesystem_bytes,omitempty"`
	FilesystemFreeB *uint64          `json:"filesystem_free_bytes,omitempty"`
}

// Collector measures this process and signs the result.
type Collector struct {
	// Version is the build's version; Started is when the gateway started.
	Version string
	Started time.Time
	// Paths maps each of Stores to a file or folder; a name left out is not measured.
	// FilesystemDir is the folder whose filesystem is measured (the lake).
	Paths         map[string]string
	FilesystemDir string
	// Signer is the node key (ed25519). Fingerprint is the network's public value.
	Signer      crypto.Signer
	Fingerprint func() (string, error)
	// Ingest, when set, reads the remote debug intake's counters into the body.
	Ingest func() *Ingest
	// Limit is the walk limit per store, WalkLimit when zero. Now and Wait are the clock
	// and the wait; tests set them.
	Limit time.Duration
	Now   func() time.Time
	Wait  func(ctx context.Context, d time.Duration) error

	flight singleflight.Group
}

// Window clamps a requested window in seconds: 0 is DefaultWindow, the rest is kept in
// MinWindow..MaxWindow.
func Window(seconds int32) int {
	switch {
	case seconds == 0:
		return DefaultWindow
	case seconds < MinWindow:
		return MinWindow
	case seconds > MaxWindow:
		return MaxWindow
	}
	return int(seconds)
}

// Snapshot measures over window seconds (already clamped by Window) and signs. A call
// made while another one waits shares that wait and its answer, whatever window it asked.
func (c *Collector) Snapshot(ctx context.Context, window int) (*Document, error) {
	if c == nil || c.Signer == nil {
		return nil, errors.New("nodestats: no node key")
	}
	ch := c.flight.DoChan("snapshot", func() (any, error) {
		// The wait belongs to every caller, so it outlives the first one's context.
		return c.measure(context.WithoutCancel(ctx), window)
	})
	select {
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*Document), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) measure(ctx context.Context, window int) (*Document, error) {
	start, startAt := cpuSeconds(), c.now()
	wait := tick.Sleep
	if c.Wait != nil {
		wait = c.Wait
	}
	if err := wait(ctx, time.Duration(window)*time.Second); err != nil {
		return nil, err
	}
	end, endAt := cpuSeconds(), c.now()

	b := Body{
		MeasuredAt:    endAt.UTC().Format(time.RFC3339),
		WindowSeconds: window,
		Build:         Build{Version: c.Version, GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH},
		CPU:           CPU{Logical: runtime.NumCPU()},
	}
	if !c.Started.IsZero() {
		b.Build.StartedAt = c.Started.UTC().Format(time.RFC3339)
	}
	b.Build.Commit, _ = buildinfo.VCS()
	if end != nil {
		b.CPU.ProcessSeconds = end
		if start != nil {
			if el := endAt.Sub(startAt).Seconds(); el > 0 {
				cores := (*end - *start) / el
				b.CPU.ProcessCores = &cores
			}
		}
	}
	b.CPU.Load1m = load1m()
	b.Memory = memory()
	b.Disk = c.disk(ctx)
	if c.Ingest != nil {
		b.Ingest = c.Ingest()
	}
	return c.sign(&b)
}

func memory() Memory {
	total, heap := perf.GoMemory()
	m := Memory{GoBytes: total, HeapLiveBytes: heap, PeakRSSBytes: peakRSS()}
	m.MachineBytes, m.MachineAvailableBytes = sysmem.Machine()
	return m
}

// disk walks each store for its size, at most WalkLimit each, and measures the lake's
// filesystem.
func (c *Collector) disk(ctx context.Context) Disk {
	var d Disk
	for _, name := range Stores {
		path, ok := c.Paths[name]
		if !ok || path == "" {
			continue
		}
		limit := c.Limit
		if limit <= 0 {
			limit = WalkLimit
		}
		sctx, cancel := context.WithTimeout(ctx, limit)
		n, err := size(sctx, path)
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			d.TimedOut = append(d.TimedOut, name)
		case err == nil:
			if d.Stores == nil {
				d.Stores = map[string]int64{}
			}
			d.Stores[name] = n
		}
	}
	if c.FilesystemDir != "" {
		if t, f, ok := diskfree.Usage(c.FilesystemDir); ok {
			d.FilesystemBytes, d.FilesystemFreeB = &t, &f
		}
	}
	return d
}

// size is the bytes of the files under path, or of the file itself and its write-ahead
// log. It stops with ctx's error when ctx ends first, and with the error that says path
// is not there when it is not.
func size(ctx context.Context, path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() {
		n := fi.Size()
		if w, err := os.Stat(path + ".wal"); err == nil {
			n += w.Size()
		}
		return n, nil
	}
	var n int64
	err = filepath.WalkDir(path, func(_ string, e fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil || e.IsDir() {
			return nil //nolint:nilerr // a file that went away mid-walk is not an error
		}
		if i, err := e.Info(); err == nil {
			n += i.Size()
		}
		return nil
	})
	return n, err
}

// sign signs b.
func (c *Collector) sign(b *Body) (*Document, error) {
	body, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	key, err := p2p.KeyV2(c.Signer)
	if err != nil {
		return nil, err
	}
	fp := ""
	if c.Fingerprint != nil {
		if fp, err = c.Fingerprint(); err != nil {
			return nil, err
		}
	}
	sig, err := p2p.SignDomain(c.Signer, Domain, body)
	if err != nil {
		return nil, err
	}
	return &Document{
		Schema: Schema, Body: string(body), Fingerprint: fp,
		Key: hex.EncodeToString(key), Signature: base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// Verify checks d's signature against its own key and answers the body it covers. It
// proves the document is whole and came from the holder of that key, not whose key it is:
// that is for the caller to compare with a key it knows.
func Verify(d *Document) (*Body, error) {
	if d.Schema != Schema {
		return nil, errors.New("nodestats: not a " + Schema + " document")
	}
	key, err := hex.DecodeString(d.Key)
	if err != nil {
		return nil, errors.New("nodestats: the key is not hex")
	}
	sig, err := base64.StdEncoding.DecodeString(d.Signature)
	if err != nil {
		return nil, errors.New("nodestats: the signature is not base64")
	}
	if !p2p.VerifyDomain(key, Domain, []byte(d.Body), sig) {
		return nil, errors.New("nodestats: the signature does not match the body")
	}
	var b Body
	if err := json.Unmarshal([]byte(d.Body), &b); err != nil {
		return nil, err
	}
	return &b, nil
}
