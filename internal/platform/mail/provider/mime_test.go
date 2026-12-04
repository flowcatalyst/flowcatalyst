package provider

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildMIMEMultipart(t *testing.T) {
	t.Parallel()
	raw, err := BuildMIME(testMessage())
	require.NoError(t, err)

	assertCRLF(t, raw)
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)

	assert.Equal(t, `"Orders" <orders@example.com>`, msg.Header.Get("From"))
	assert.Equal(t, "<help@example.com>", msg.Header.Get("Reply-To"))
	assert.Equal(t, `"Ann" <ann@example.org>, <bob@example.org>`, msg.Header.Get("To"))
	assert.Equal(t, "<carol@example.org>", msg.Header.Get("Cc"))
	assert.Equal(t, "Your order", msg.Header.Get("Subject"))
	assert.Equal(t, "Fri, 04 Dec 2026 10:30:00 +0000", msg.Header.Get("Date"))
	assert.Equal(t, "<mld_0ABC.msg_0DEF@example.com>", msg.Header.Get("Message-ID"))
	assert.Equal(t, "1.0", msg.Header.Get("MIME-Version"))

	var names []string
	for k := range msg.Header {
		names = append(names, k)
	}
	assert.ElementsMatch(t, []string{"From", "Reply-To", "To", "Cc", "Subject", "Date", "Message-Id", "Mime-Version", "Content-Type"}, names,
		"no header beyond the listed ones")

	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", mt)
	mr := multipart.NewReader(msg.Body, params["boundary"])

	p, err := mr.NextRawPart()
	require.NoError(t, err)
	assert.Equal(t, "text/plain; charset=utf-8", p.Header.Get("Content-Type"))
	assert.Equal(t, "quoted-printable", p.Header.Get("Content-Transfer-Encoding"))
	body, err := io.ReadAll(p)
	require.NoError(t, err)
	assert.Equal(t, "Hello Ann\r\nYour order is on its way.", decodeQP(t, body))

	p, err = mr.NextRawPart()
	require.NoError(t, err)
	assert.Equal(t, "text/html; charset=utf-8", p.Header.Get("Content-Type"))
	body, err = io.ReadAll(p)
	require.NoError(t, err)
	assert.Equal(t, "<p>Hello Ann</p>", decodeQP(t, body))

	_, err = mr.NextRawPart()
	assert.ErrorIs(t, err, io.EOF)
}

func TestBuildMIMESinglePart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text, html, typ, want string
	}{
		{"text only", "Grüße aus Köln", "", "text/plain; charset=utf-8", "Grüße aus Köln"},
		{"html only", "", "<p>Hi</p>", "text/html; charset=utf-8", "<p>Hi</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := testMessage()
			m.Text, m.HTML, m.ReplyTo, m.Cc = tc.text, tc.html, "", nil
			raw, err := BuildMIME(m)
			require.NoError(t, err)
			assertCRLF(t, raw)
			msg, err := mail.ReadMessage(bytes.NewReader(raw))
			require.NoError(t, err)
			assert.Empty(t, msg.Header.Get("Reply-To"))
			assert.Empty(t, msg.Header.Get("Cc"))
			_, hasCc := msg.Header["Cc"]
			assert.False(t, hasCc)
			assert.Equal(t, tc.typ, msg.Header.Get("Content-Type"))
			assert.Equal(t, "quoted-printable", msg.Header.Get("Content-Transfer-Encoding"))
			body, err := io.ReadAll(msg.Body)
			require.NoError(t, err)
			assert.Equal(t, tc.want, decodeQP(t, body))
		})
	}
}

func TestBuildMIMEEncodesNonASCII(t *testing.T) {
	t.Parallel()
	m := testMessage()
	m.From.Name = "Bestellungen Müller"
	m.Subject = "Ihre Bestellung ist unterwegs — vielen Dank für Ihren Einkauf bei uns, wir freuen uns über Ihre Treue"
	raw, err := BuildMIME(m)
	require.NoError(t, err)
	assertCRLF(t, raw)
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		// Folded: an encoded-word (75 characters) after "Subject: " is the longest.
		assert.LessOrEqual(t, len(line), 84, "line %q", line)
		for _, r := range line {
			require.Less(t, r, rune(128), "non-ASCII in %q", line)
		}
	}

	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	dec := new(mime.WordDecoder)
	subject, err := dec.DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, m.Subject, subject)
	from, err := msg.Header.AddressList("From")
	require.NoError(t, err)
	require.Len(t, from, 1)
	assert.Equal(t, "Bestellungen Müller", from[0].Name)
	assert.Equal(t, "orders@example.com", from[0].Address)
}

func TestBuildMIMELongASCIIWord(t *testing.T) {
	t.Parallel()
	m := testMessage()
	m.Subject = "Ref " + strings.Repeat("x", 200) + " done"
	raw, err := BuildMIME(m)
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		// Folded: an encoded-word (75 characters) after "Subject: " is the longest.
		assert.LessOrEqual(t, len(line), 84, "line %q", line)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, m.Subject, subject)
}

func TestBuildMIMERefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Message)
	}{
		{"CR in subject", func(m *Message) { m.Subject = "Hi\rBcc: x@example.com" }},
		{"LF in subject", func(m *Message) { m.Subject = "Hi\nBcc: x@example.com" }},
		{"LF in from name", func(m *Message) { m.From.Name = "A\nB" }},
		{"LF in from address", func(m *Message) { m.From.Address = "a@example.com\n" }},
		{"LF in reply-to", func(m *Message) { m.ReplyTo = "a@example.com\nX: y" }},
		{"LF in to name", func(m *Message) { m.To[0].Name = "A\nB" }},
		{"CR in cc address", func(m *Message) { m.Cc[0].Address = "c@example.org\r" }},
		{"LF in message id", func(m *Message) { m.MessageIDHeader = "<a@b>\nX: y" }},
		{"no body", func(m *Message) { m.Text, m.HTML = "", "" }},
		{"no from", func(m *Message) { m.From.Address = "" }},
		{"no date", func(m *Message) { m.Date = time.Time{} }},
		{"no message id", func(m *Message) { m.MessageIDHeader = "" }},
		{"empty to address", func(m *Message) { m.To[1].Address = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := testMessage()
			tc.change(&m)
			raw, err := BuildMIME(m)
			require.Error(t, err)
			assert.Nil(t, raw)
			assert.NotContains(t, err.Error(), "example")
		})
	}
}

func assertCRLF(t *testing.T, raw []byte) {
	t.Helper()
	for i, c := range raw {
		if c == '\n' {
			require.True(t, i > 0 && raw[i-1] == '\r', "bare LF at byte %d", i)
		}
		if c == '\r' {
			require.True(t, i+1 < len(raw) && raw[i+1] == '\n', "bare CR at byte %d", i)
		}
	}
}

func decodeQP(t *testing.T, b []byte) string {
	t.Helper()
	out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(b)))
	require.NoError(t, err)
	return string(out)
}
