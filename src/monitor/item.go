// Package monitor runs HTTP, TCP and gRPC health checks that are kept as data in the saved settings
// (monitors.items), on the gateway's one tick loop, and keeps each result as an 8-byte
// sample in a fixed-size ring file per monitor (atlas/rfc/0057, atlas/prd/0016). The
// service (MonitorService) lists, adds and removes monitors and reads their runs.
//
// The word is "monitor" and "check", never "probe": a probe is a debugger line probe
// (atlas/prd/0005).
package monitor

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/loopback"
)

// The kinds of check.
const (
	KindHTTP = "http"
	KindTCP  = "tcp"
	KindGRPC = "grpc"
)

// The bounds of a monitor and of the loop (atlas/rfc/0057 section 2).
const (
	MinInterval      = 30    // seconds
	MaxInterval      = 86400 // seconds
	DefaultTimeoutMS = 5000
	MinTimeoutMS     = 100
	MaxTimeoutMS     = 30000
	DefaultFailAfter = 2
	MaxFailAfter     = 5
	DefaultMax       = 64
	MaxMax           = 256
	DefaultWorkers   = 8
	MaxWorkers       = 32
	MaxNameLen       = 64
	MaxTags          = 10
	// Retention is how long samples are kept.
	Retention = 14 * 24 * time.Hour
)

// Item is one monitor as the settings hold it.
type Item struct {
	ID           string            `yaml:"id"`
	Name         string            `yaml:"name"`
	Kind         string            `yaml:"kind"`
	Target       string            `yaml:"target"`
	IntervalSecs int               `yaml:"interval_secs"`
	TimeoutMS    int               `yaml:"timeout_ms,omitempty"`
	ExpectStatus int               `yaml:"expect_status,omitempty"`
	MaxMS        int               `yaml:"max_ms,omitempty"`
	FailAfter    int               `yaml:"fail_after,omitempty"`
	Private      bool              `yaml:"private,omitempty"`
	Paused       bool              `yaml:"paused,omitempty"`
	Tags         map[string]string `yaml:"tags,omitempty"`
	// CreatedBy is the person who added it, kept as the gateway named them.
	CreatedBy string `yaml:"created_by,omitempty"`
	// Format is written only when a monitor uses something newer than the first format, so that an
	// ahto that does not know it keeps the monitor instead of refusing to start (load).
	Format int `yaml:"format,omitempty"`
	// Unknown is the keys this ahto does not know: a mistake, unless Format is a later one.
	Unknown map[string]any `yaml:",inline"`
}

// knownFormat is the newest format of a saved monitor this ahto checks.
const knownFormat = 1

// later reports whether it was saved by an ahto that knows more.
func (it *Item) later() bool { return it.Format > knownFormat }

// load is normalize for a monitor the settings hold. One of a later format is kept, paused, and
// only what this ahto itself uses of it is checked: the name here, the id by its caller.
func (it *Item) load(allowPrivate bool) error {
	if it.later() {
		it.Paused = true
		if it.IntervalSecs < MinInterval || it.IntervalSecs > MaxInterval {
			it.IntervalSecs = MaxInterval
		}
		return it.named()
	}
	if it.Format < 0 {
		return invalid("format %d is not a format", it.Format)
	}
	if len(it.Unknown) > 0 {
		return invalid("a monitor has no field %q", slices.Min(slices.Collect(maps.Keys(it.Unknown))))
	}
	return it.normalize(allowPrivate)
}

// named trims and checks the name.
func (it *Item) named() error {
	it.Name = strings.TrimSpace(it.Name)
	if n := len([]rune(it.Name)); n < 1 || n > MaxNameLen || strings.ContainsFunc(it.Name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return invalid("name is 1 to %d characters, no control characters", MaxNameLen)
	}
	return nil
}

// Settings is the monitors section of the settings.
type Settings struct {
	// Max is how many monitors the gateway runs. A change applies after a restart.
	Max int `yaml:"max"`
	// Concurrency is how many checks run at once, 1 to 32. A change applies after a restart.
	Concurrency int `yaml:"concurrency"`
	// AllowPrivate lets a monitor that sets private reach a loopback, private or
	// link-local address (atlas/rfc/0057 question 2). Off by default. A change applies
	// after a restart.
	AllowPrivate bool `yaml:"allow_private"`
	// Dir is where the history files are kept, one ring file per monitor. Default: the
	// monitors folder of the data directory. A change applies after a restart.
	Dir string `yaml:"dir"`
	// Items are the monitors. The service saves added ones in the saved settings file;
	// a config file may list more, which the service cannot remove.
	Items []Item `yaml:"items"`
}

// SetDefaults fills the settings the environment starts from.
func (s *Settings) SetDefaults() {
	s.Max, s.Concurrency, s.Dir = DefaultMax, DefaultWorkers, datadir.Join("monitors")
}

// Validate reports every problem of the settings, with the first bad monitor's name.
func (s Settings) Validate() error {
	var errs []error
	if s.Max < 1 || s.Max > MaxMax {
		errs = append(errs, fmt.Errorf("monitors.max %d is not 1 to %d", s.Max, MaxMax))
	}
	if s.Concurrency < 1 || s.Concurrency > MaxWorkers {
		errs = append(errs, fmt.Errorf("monitors.concurrency %d is not 1 to %d", s.Concurrency, MaxWorkers))
	}
	if len(s.Items) > 0 && s.Dir == "" {
		errs = append(errs, errors.New("monitors.dir is empty: set it, or HOME or XDG_DATA_HOME"))
	}
	if len(s.Items) > s.Max {
		errs = append(errs, fmt.Errorf("monitors.items holds %d monitors, monitors.max is %d", len(s.Items), s.Max))
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i := range s.Items {
		it := s.Items[i]
		if err := it.load(s.AllowPrivate); err != nil {
			errs = append(errs, fmt.Errorf("monitors.items[%d]: %s", i, status.Convert(err).Message()))
			continue
		}
		if !idPattern.MatchString(it.ID) {
			errs = append(errs, fmt.Errorf("monitors.items[%d]: id must be 1 to 64 letters, digits, - or _ (it names a file)", i))
			continue
		}
		if ids[it.ID] || names[it.Name] {
			errs = append(errs, fmt.Errorf("monitors.items[%d]: an id and a name must be set and unique", i))
		}
		ids[it.ID], names[it.Name] = true, true
	}
	return errors.Join(errs...)
}

// idPattern is the one shape of a monitor id: it joins a file name in the ring directory.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func invalid(format string, a ...any) error {
	return status.Errorf(codes.InvalidArgument, "monitor: "+format, a...)
}

// room is how many samples Retention holds at the interval of it.
func (it *Item) room() uint32 { return uint32(Retention/time.Second) / uint32(it.IntervalSecs) }

// targetHash names the target in the history file; never 0.
func (it *Item) targetHash() uint32 { return max(fnv32(it.Target), 1) }

// judgesAs reports whether a check of it and one of o would be the same check with the same verdict.
func (it *Item) judgesAs(o *Item) bool {
	return it.Kind == o.Kind && it.Target == o.Target && it.TimeoutMS == o.TimeoutMS && it.ExpectStatus == o.ExpectStatus &&
		it.MaxMS == o.MaxMS && it.FailAfter == o.FailAfter && it.Private == o.Private
}

// maxRing is the most of it: at the shortest interval.
const maxRing = uint32(Retention/time.Second) / MinInterval

// normalize fills the defaults of it and checks every field. An error never repeats the
// target: a URL may hold a secret.
func (it *Item) normalize(allowPrivate bool) error {
	if err := it.named(); err != nil {
		return err
	}
	if it.IntervalSecs < MinInterval || it.IntervalSecs > MaxInterval {
		return invalid("interval_secs %d is not %d to %d", it.IntervalSecs, MinInterval, MaxInterval)
	}
	if it.TimeoutMS == 0 {
		it.TimeoutMS = min(DefaultTimeoutMS, it.IntervalSecs*1000)
	}
	if it.TimeoutMS < MinTimeoutMS || it.TimeoutMS > MaxTimeoutMS || it.TimeoutMS > it.IntervalSecs*1000 {
		return invalid("timeout_ms %d is not %d to %d and at most the interval", it.TimeoutMS, MinTimeoutMS, MaxTimeoutMS)
	}
	if it.FailAfter == 0 {
		it.FailAfter = DefaultFailAfter
	}
	if it.FailAfter < 1 || it.FailAfter > MaxFailAfter {
		return invalid("fail_after %d is not 1 to %d", it.FailAfter, MaxFailAfter)
	}
	if it.MaxMS < 0 || it.MaxMS > MaxTimeoutMS*4 {
		return invalid("max_ms %d is not 0 to %d", it.MaxMS, MaxTimeoutMS*4)
	}
	if it.ExpectStatus != 0 && (it.ExpectStatus < 100 || it.ExpectStatus > 599) {
		return invalid("expect_status %d is not 0 or 100 to 599", it.ExpectStatus)
	}
	if len(it.Tags) > MaxTags {
		return invalid("at most %d tags", MaxTags)
	}
	for k, v := range it.Tags {
		if !tagText(k) || !tagText(v) {
			return invalid("a tag key and value are 1 to 64 letters, digits and . _ : / -")
		}
	}
	if it.Private && !allowPrivate {
		return status.Error(codes.FailedPrecondition, "monitor: private is set but monitors.allow_private is off")
	}
	host, _, err := it.endpoint()
	if err != nil {
		return err
	}
	if !it.Private || !allowPrivate {
		if why := specialHost(host); why != "" {
			return invalid("the target is a %s address: set private on the monitor and monitors.allow_private in the settings to reach it", why)
		}
	}
	return nil
}

func tagText(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._:/-", r) {
			return false
		}
	}
	return true
}

// endpoint checks the kind and the target and answers the host and the port to dial (the
// scheme's default for an http target with none). http wants a URL with no user, no query
// and no fragment; tcp wants host:port.
func (it *Item) endpoint() (host, port string, err error) {
	switch it.Kind {
	case KindHTTP:
		u, err := url.Parse(it.Target)
		switch {
		case err != nil || u.Host == "" || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https"):
			return "", "", invalid("an http target is an http or https URL with a host")
		case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
			return "", "", invalid("an http target has no user, query or fragment: a secret there would be kept and shown")
		}
		port = u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		} else if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", "", invalid("the target port is not 1 to 65535")
		}
		return u.Hostname(), port, nil
	case KindTCP:
		h, p, err := net.SplitHostPort(it.Target)
		if n, perr := strconv.Atoi(p); err != nil || h == "" || perr != nil || n < 1 || n > 65535 {
			return "", "", invalid("a tcp target is host:port")
		}
		return h, p, nil
	case KindGRPC:
		_, h, p, _, ok := it.grpcTarget()
		if !ok {
			return "", "", invalid("a grpc target is grpc://host:port or, with TLS, grpcs://host:port, and /name behind it asks for one service: 1 to 200 letters, digits and . _ -")
		}
		if it.ExpectStatus != 0 {
			return "", "", invalid("expect_status is for an http target")
		}
		return h, p, nil
	}
	return "", "", invalid("kind is %q, %q or %q", KindHTTP, KindTCP, KindGRPC)
}

// grpcTarget is the parts of a grpc target. A percent sign is refused with the rest of what a
// URL may hold: nothing in it is read twice.
func (it *Item) grpcTarget() (tls bool, host, port, service string, ok bool) {
	rest, plain := strings.CutPrefix(it.Target, "grpc://")
	if !plain {
		if rest, tls = strings.CutPrefix(it.Target, "grpcs://"); !tls {
			return false, "", "", "", false
		}
	}
	hostport, service, named := strings.Cut(rest, "/")
	host, port, err := net.SplitHostPort(hostport)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || n < 1 || n > 65535 || host == "" || strings.ContainsAny(hostport, "@%?# \\") || strings.ContainsFunc(hostport, unicode.IsControl) || named && !servicePattern.MatchString(service) {
		return false, "", "", "", false
	}
	return tls, host, port, service, true
}

// servicePattern is a gRPC service name as a target may hold it.
var servicePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// dest is where a check connects: the lower-cased host and the port, so every URL of one
// server (path, case, explicit default port) is one destination. The key of the limit on
// out-of-schedule checks.
func (it *Item) dest() (string, error) {
	h, p, err := it.endpoint()
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(p) // ":0443" is ":443"
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(strings.TrimSuffix(strings.ToLower(h), "."), strconv.Itoa(n)), nil
}

// specialHost says why a literal address, or localhost, is not a public one; "" for a
// name (which the dial checks when it connects) or a public address. It reuses the ranges
// of package egress.
func specialHost(host string) string {
	if loopback.Host(host) {
		return "loopback"
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return egress.Special(a)
	}
	return ""
}
