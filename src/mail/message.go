package mail

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
	"time"
	"unicode"
)

// The limits of a message.
const (
	maxSubject = 200
	maxBody    = 64 << 10
)

// Message is one mail to one person. The sender's address comes from the settings.
type Message struct {
	To      string
	Subject string
	// Text is the plain text; HTML, when set, says the same.
	Text string
	HTML string
}

// build checks m and returns it as it goes over the wire.
func build(from string, m Message, now time.Time) ([]byte, error) {
	if err := CheckAddress(m.To); err != nil {
		return nil, fmt.Errorf("the recipient: %w", err)
	}
	// "=?" starts an encoded word: the reader's program would show other text than ahto checked.
	if len(m.Subject) > maxSubject || strings.Contains(m.Subject, "=?") || strings.ContainsFunc(m.Subject, unicode.IsControl) {
		return nil, fmt.Errorf("the subject: over %d bytes, or with a control character or =?", maxSubject)
	}
	if m.Text == "" || len(m.Text)+len(m.HTML) > maxBody {
		return nil, errors.New("the body: no text, or over 64 KiB")
	}
	var out bytes.Buffer
	header := func(k, v string) { out.WriteString(k + ": " + v + "\r\n") }
	header("From", from)
	header("To", m.To)
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", "<"+rand.Text()+from[strings.LastIndexByte(from, '@'):]+">")
	header("MIME-Version", "1.0")
	if m.HTML == "" {
		header("Content-Type", "text/plain; charset=utf-8")
		header("Content-Transfer-Encoding", "quoted-printable")
		out.WriteString("\r\n")
		if err := quoted(&out, m.Text); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	}
	parts := multipart.NewWriter(&out)
	header("Content-Type", "multipart/alternative; boundary="+parts.Boundary())
	out.WriteString("\r\n")
	for _, p := range []struct{ kind, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {p.kind + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, err
		}
		if err := quoted(w, p.body); err != nil {
			return nil, err
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// quoted writes body as quoted-printable, with every kind of line end made one.
func quoted(w io.Writer, body string) error {
	q := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(q, strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")); err != nil {
		return err
	}
	return q.Close()
}
