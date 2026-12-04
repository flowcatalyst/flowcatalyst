package provider

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
	"unicode/utf8"
)

// maxHeaderLine is where BuildMIME folds a header line (RFC 5322 2.1.1's
// recommended 78 characters).
const maxHeaderLine = 78

// BuildMIME writes a delivery's copy as an RFC 5322 message: From (with its
// display name, RFC 2047 encoded when not ASCII), Reply-To (when set), To and
// Cc (when non-empty), Subject (RFC 2047 encoded when not ASCII), Date,
// Message-ID (as given), MIME-Version, and a multipart/alternative body
// (text/plain then text/html, each UTF-8 and quoted-printable) or the one part
// there is. Lines end in CRLF and header lines are folded. A CR or LF in any
// header value is refused. No other header is written.
func BuildMIME(m Message) ([]byte, error) {
	if err := checkMIME(m); err != nil {
		return nil, err
	}

	var b bytes.Buffer
	writeHeader(&b, "From", formatAddress(m.From))
	if m.ReplyTo != "" {
		writeHeader(&b, "Reply-To", formatAddress(Address{Address: m.ReplyTo}))
	}
	if len(m.To) > 0 {
		writeHeader(&b, "To", formatAddressList(m.To))
	}
	if len(m.Cc) > 0 {
		writeHeader(&b, "Cc", formatAddressList(m.Cc))
	}
	writeHeader(&b, "Subject", encodeSubject(m.Subject))
	writeHeader(&b, "Date", m.Date.Format(time.RFC1123Z))
	writeHeader(&b, "Message-ID", m.MessageIDHeader)
	writeHeader(&b, "MIME-Version", "1.0")

	if m.Text != "" && m.HTML != "" {
		mw := multipart.NewWriter(&b)
		writeHeader(&b, "Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": mw.Boundary()}))
		b.WriteString("\r\n")
		for _, part := range []struct{ typ, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
			w, err := mw.CreatePart(textproto.MIMEHeader{
				"Content-Type":              {part.typ + "; charset=utf-8"},
				"Content-Transfer-Encoding": {"quoted-printable"},
			})
			if err != nil {
				return nil, fmt.Errorf("mail mime: %w", err)
			}
			if err := writeQP(w, part.body); err != nil {
				return nil, err
			}
		}
		if err := mw.Close(); err != nil {
			return nil, fmt.Errorf("mail mime: %w", err)
		}
		return b.Bytes(), nil
	}

	typ, body := "text/plain", m.Text
	if m.Text == "" {
		typ, body = "text/html", m.HTML
	}
	writeHeader(&b, "Content-Type", typ+"; charset=utf-8")
	writeHeader(&b, "Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	if err := writeQP(&b, body); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// checkMIME refuses a copy BuildMIME cannot write. Its errors name the
// field, never its value.
func checkMIME(m Message) error {
	if m.From.Address == "" {
		return errors.New("mail mime: no From address")
	}
	if m.Text == "" && m.HTML == "" {
		return errors.New("mail mime: no body")
	}
	if m.Date.IsZero() {
		return errors.New("mail mime: no Date")
	}
	if m.MessageIDHeader == "" {
		return errors.New("mail mime: no Message-ID")
	}
	if !utf8.ValidString(m.Subject) || !utf8.ValidString(m.Text) || !utf8.ValidString(m.HTML) {
		return errors.New("mail mime: subject or body is not UTF-8")
	}
	fields := []struct{ name, value string }{
		{"From", m.From.Address},
		{"From display name", m.From.Name},
		{"Reply-To", m.ReplyTo},
		{"Subject", m.Subject},
		{"Message-ID", m.MessageIDHeader},
	}
	for _, a := range m.To {
		fields = append(fields, struct{ name, value string }{"To", a.Address}, struct{ name, value string }{"To display name", a.Name})
	}
	for _, a := range m.Cc {
		fields = append(fields, struct{ name, value string }{"Cc", a.Address}, struct{ name, value string }{"Cc display name", a.Name})
	}
	for _, f := range fields {
		if strings.ContainsAny(f.value, "\r\n") {
			return fmt.Errorf("mail mime: CR or LF in the %s header", f.name)
		}
	}
	for _, a := range append(append([]Address{m.From}, m.To...), m.Cc...) {
		if a.Address == "" {
			return errors.New("mail mime: an empty address in a header list")
		}
	}
	return nil
}

func formatAddress(a Address) string {
	return (&mail.Address{Name: a.Name, Address: a.Address}).String()
}

func formatAddressList(as []Address) string {
	parts := make([]string, len(as))
	for i, a := range as {
		parts[i] = formatAddress(a)
	}
	return strings.Join(parts, ", ")
}

// encodeSubject RFC 2047 encodes a subject that is not printable ASCII, or
// that has a word too long to fold.
func encodeSubject(s string) string {
	if mime.QEncoding.Encode("utf-8", s) != s {
		return mime.QEncoding.Encode("utf-8", s)
	}
	for w := range strings.FieldsSeq(s) {
		if len(w) > maxHeaderLine-len("Subject: ") {
			return qEncodeASCII(s)
		}
	}
	return s
}

// qEncodeASCII is RFC 2047 "Q" encoding of printable ASCII, in encoded-words
// short enough to fold between. mime.QEncoding leaves such text as it is.
func qEncodeASCII(s string) string {
	const prefix, suffix, maxWord = "=?utf-8?q?", "?=", 75
	var words []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		var enc string
		switch {
		case c == ' ':
			enc = "_"
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("!*+-/", c) >= 0:
			enc = string(c)
		default:
			enc = fmt.Sprintf("=%02X", c)
		}
		if len(prefix)+cur.Len()+len(enc)+len(suffix) > maxWord {
			words = append(words, prefix+cur.String()+suffix)
			cur.Reset()
		}
		cur.WriteString(enc)
	}
	if cur.Len() > 0 {
		words = append(words, prefix+cur.String()+suffix)
	}
	return strings.Join(words, " ")
}

// writeHeader writes "Name: value" folded at spaces so a line stays within
// maxHeaderLine where the value allows it, each line ending in CRLF.
func writeHeader(b *bytes.Buffer, name, value string) {
	line := name + ":"
	lineLen := len(line)
	b.WriteString(line)
	words := strings.Split(value, " ")
	for i, w := range words {
		// Never fold before an empty word: a line of only whitespace is not allowed.
		if i > 0 && w != "" && lineLen+1+len(w) > maxHeaderLine {
			b.WriteString("\r\n")
			lineLen = 0
		}
		b.WriteByte(' ')
		b.WriteString(w)
		lineLen += 1 + len(w)
	}
	b.WriteString("\r\n")
}

func writeQP(w io.Writer, body string) error {
	qp := quotedprintable.NewWriter(w)
	if _, err := qp.Write([]byte(body)); err != nil {
		return fmt.Errorf("mail mime: %w", err)
	}
	if err := qp.Close(); err != nil {
		return fmt.Errorf("mail mime: %w", err)
	}
	return nil
}
