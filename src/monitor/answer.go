package monitor

import (
	"context"
	"crypto/tls"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/secscan"
)

// Parts is the time of a check in parts, in milliseconds.
type Parts struct {
	DNS, Connect, TLS, Wait, Receive uint16
}

// Detail is what a check found beyond its Result. It is not in the history: the runner keeps
// that of the last failed check, in memory.
type Detail struct {
	Parts      Parts
	HTTPStatus uint16
	GRPCStatus string // the name of the gRPC code or of the health status, never the server's text
	Text       string // what the server said: short, masked, and a stranger's
}

// stopwatch takes the times of one check. The hooks of a connection may run beside each other and
// after the check has ended, so every mark is atomic; a mark is ns since start, 0 for none.
type stopwatch struct {
	start                                             time.Time
	dns0, dns1, conn0, conn1, tls0, tls1, sent, first atomic.Int64
	peer                                              atomic.Pointer[net.TCPAddr]
}

func newStopwatch() *stopwatch { return &stopwatch{start: time.Now()} }

func (c *stopwatch) now() int64 { return max(int64(time.Since(c.start)), 1) }

// begin marks the first of several, such as the first address a name is tried at; end the last.
func (c *stopwatch) begin(m *atomic.Int64) { m.CompareAndSwap(0, c.now()) }
func (c *stopwatch) end(m *atomic.Int64)   { m.Store(c.now()) }

func (c *stopwatch) connected(conn net.Conn) {
	if a, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		c.peer.Store(a)
	}
}

// trace is ctx with the hooks of c, for net/http and for a net.Dialer.
func (c *stopwatch) trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSStart:     func(httptrace.DNSStartInfo) { c.begin(&c.dns0) },
		DNSDone:      func(httptrace.DNSDoneInfo) { c.end(&c.dns1) },
		ConnectStart: func(string, string) { c.begin(&c.conn0) },
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				c.begin(&c.conn1)
			}
		},
		TLSHandshakeStart: func() { c.begin(&c.tls0) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				c.end(&c.tls1)
			}
		},
		GotConn:              func(i httptrace.GotConnInfo) { c.connected(i.Conn) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { c.end(&c.sent) },
		GotFirstResponseByte: func() { c.begin(&c.first) },
	})
}

// parts is the time so far. A part that began and did not end lasts until now, so the parts of a
// check that ran out of time say where it waited.
func (c *stopwatch) parts() Parts {
	now := c.now()
	ms := func(from, to int64) uint16 {
		if from == 0 {
			return 0
		}
		if to == 0 {
			to = now
		}
		return uint16(min(max(to-from, 0)/int64(time.Millisecond), 65535))
	}
	p := Parts{DNS: ms(c.dns0.Load(), c.dns1.Load()), Connect: ms(c.conn0.Load(), c.conn1.Load()), TLS: ms(c.tls0.Load(), c.tls1.Load()),
		Wait: ms(c.sent.Load(), c.first.Load())}
	if f := c.first.Load(); f != 0 {
		p.Receive = ms(f, now)
	}
	return p
}

const (
	// maxRead is the most of a body that is read for its text, and tail the part at its end that
	// is never shown when there was more: a secret may be cut in half there, and half a secret is
	// not found.
	maxRead = 8 << 10
	tail    = 4 << 10
	maxText = 512
)

// textOf is what the failed answer resp says, short and masked; "" when it may not be shown: the
// monitor is private, or peer, the address of this very connection, is of this machine or its
// networks, where the gateway may reach what others cannot. The rules are in RFC 0057.
func (p *NetProber) textOf(resp *http.Response, private bool, peer *net.TCPAddr) string {
	if private || peer == nil {
		return ""
	}
	kind, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if cs := strings.ToLower(params["charset"]); err != nil || cs != "" && cs != "utf-8" && cs != "us-ascii" {
		return ""
	}
	page := kind == "text/html" || kind == "application/xhtml+xml"
	if !page && kind != "text/plain" && kind != "application/json" && kind != "application/xml" && kind != "text/xml" &&
		!strings.HasSuffix(kind, "+json") && !strings.HasSuffix(kind, "+xml") {
		return ""
	}
	if a, ok := netip.AddrFromSlice(peer.IP); !ok || !p.showable(a.Unmap()) {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxRead+1))
	if len(b) == 0 || err != nil && len(b) <= maxRead {
		return "" // half a body may hold half a secret
	}
	cut := len(b) > maxRead
	if cut {
		b = b[:maxRead]
		for i := 0; i < utf8.UTFMax-1 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) {
		return ""
	}
	if text := string(b); !page {
		return short(text, cut)
	} else if t, ok := title(text); ok {
		return short(t, false)
	}
	return ""
}

// title is the text of the title of an HTML page.
func title(page string) (string, bool) {
	lower := strings.ToLower(page)
	if len(lower) != len(page) { // a letter whose lower case has another length: offsets would not fit
		return "", false
	}
	_, after, ok := strings.Cut(lower, "<title")
	if !ok {
		return "", false
	}
	from := strings.IndexByte(after, '>')
	if from < 0 {
		return "", false
	}
	to := strings.Index(after, "</title")
	if to < from {
		return "", false
	}
	at := len(page) - len(after)
	return html.UnescapeString(page[at+from+1 : at+to]), true
}

// unescape takes out the escapes of a JSON string that stand in the middle of a word or an address.
var unescape = strings.NewReplacer(`\n`, "\n", `\r`, "\n", `\t`, "\t", `\/`, "/", `\"`, `"`, `\u0026`, "&")

// openKey is a private key whose end was cut off: the rules know only a whole one.
var openKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY.*`)

// short is text without control and invisible characters, masked, on one line and cut, in this
// order: a secret is found only when it is whole. Such a character can stand in the middle of a
// secret, or be what sets it off from the word before, so the text is masked before they go out too:
// where the two do not agree a part of a secret may be left, and there is no text. cut says that
// text was longer.
func short(text string, cut bool) string {
	text = unescape.Replace(text)
	seen := visible(text)
	masked := mask(seen)
	if len(seen) != len(text) && visible(mask(text)) != masked {
		return ""
	}
	text = openKey.ReplaceAllString(masked, "[secret]")
	if cut {
		text = text[:max(0, len(text)-tail)]
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxText {
		text = text[:maxText]
	}
	return strings.ToValidUTF8(text, "")
}

// visible is text without the characters nobody sees; lines and tabs stay.
func visible(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return r
	}, text)
}

func mask(text string) string { return secscan.Redact(git.Redact(text)) }
