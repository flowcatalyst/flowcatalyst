package provider

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSMTP is a small SMTP server for tests: EHLO, STARTTLS, AUTH PLAIN,
// MAIL, RCPT, DATA, RSET, NOOP and QUIT, with scriptable replies.
type fakeSMTP struct {
	ln       net.Listener
	tls      *tls.Config
	implicit bool
	noTLS    bool // do not offer STARTTLS
	user     string
	pass     string

	// Replies to override ("" = success).
	mailReply, rcptReply, dataReply, endReply string
	stall                                     bool // never answer the greeting

	wg    sync.WaitGroup
	mu    sync.Mutex
	conns []net.Conn
	got   []received
}

// received is what one conversation delivered.
type received struct {
	tls      bool
	authUser string
	from     string
	rcpts    []string
	data     string
}

func startFakeSMTP(t *testing.T, cert testCert, setup func(*fakeSMTP)) *fakeSMTP {
	t.Helper()
	s := &fakeSMTP{
		tls:  &tls.Config{Certificates: []tls.Certificate{cert.tls}, MinVersion: tls.VersionTLS12},
		user: "mailer", pass: "test-password",
	}
	if setup != nil {
		setup(s)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	if s.implicit {
		ln = tls.NewListener(ln, s.tls)
	}
	s.ln = ln
	s.wg.Go(s.serve)
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
	return s
}

func (s *fakeSMTP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeSMTP) received() []received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]received(nil), s.got...)
}

// serve accepts until the listener is closed.
func (s *fakeSMTP) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return // listener closed
		}
		s.mu.Lock()
		s.conns = append(s.conns, c)
		s.mu.Unlock()
		s.wg.Go(func() { s.handle(c) })
	}
}

// handle runs one conversation until QUIT or the connection closes.
func (s *fakeSMTP) handle(c net.Conn) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().UTC().Add(10 * time.Second))
	if s.stall {
		_, _ = c.Read(make([]byte, 1)) // until the client gives up
		return
	}
	tp := textproto.NewConn(c)
	_, isTLS := c.(*tls.Conn)
	var cur received
	reply := func(line string) { _ = tp.PrintfLine("%s", line) }
	reply("220 fake ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			lines := []string{"250-fake"}
			if !isTLS && !s.noTLS {
				lines = append(lines, "250-STARTTLS")
			}
			if isTLS {
				lines = append(lines, "250-AUTH PLAIN")
			}
			lines = append(lines, "250 8BITMIME")
			for _, l := range lines {
				reply(l)
			}
		case "HELO":
			reply("250 fake")
		case "STARTTLS":
			if isTLS || s.noTLS {
				reply("503 not now")
				continue
			}
			reply("220 go ahead")
			tc := tls.Server(c, s.tls)
			if err := tc.Handshake(); err != nil {
				return
			}
			c, isTLS = tc, true
			tp = textproto.NewConn(tc)
			cur = received{}
		case "AUTH":
			mech, initial, _ := strings.Cut(arg, " ")
			if !isTLS || mech != "PLAIN" {
				reply("504 no")
				continue
			}
			raw, _ := base64.StdEncoding.DecodeString(initial)
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == s.user && parts[2] == s.pass {
				cur.authUser = parts[1]
				reply("235 ok")
			} else {
				reply("535 5.7.8 authentication failed")
			}
		case "MAIL":
			if s.mailReply != "" {
				reply(s.mailReply)
				continue
			}
			cur.tls = isTLS
			cur.from = strings.Trim(strings.TrimPrefix(arg, "FROM:"), "<>")
			if i := strings.Index(cur.from, "> "); i >= 0 {
				cur.from = cur.from[:i]
			}
			reply("250 ok")
		case "RCPT":
			if s.rcptReply != "" {
				reply(s.rcptReply)
				continue
			}
			cur.rcpts = append(cur.rcpts, strings.Trim(strings.TrimPrefix(arg, "TO:"), "<>"))
			reply("250 ok")
		case "DATA":
			if s.dataReply != "" {
				reply(s.dataReply)
				continue
			}
			reply("354 go ahead")
			data, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			if s.endReply != "" {
				reply(s.endReply)
				continue
			}
			cur.data = string(data)
			s.mu.Lock()
			s.got = append(s.got, cur)
			s.mu.Unlock()
			reply("250 2.0.0 queued as ABC")
		case "RSET":
			cur = received{tls: isTLS, authUser: cur.authUser}
			reply("250 ok")
		case "NOOP":
			reply("250 ok")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 unknown")
		}
	}
}

func newTestSMTP(t *testing.T, cert testCert, srv *fakeSMTP, change func(*SMTPConfig)) *SMTP {
	t.Helper()
	cfg := SMTPConfig{
		Host:      "127.0.0.1",
		Port:      srv.port(),
		Username:  "mailer",
		Password:  "test-password",
		TLSConfig: &tls.Config{RootCAs: cert.pool, MinVersion: tls.VersionTLS12},
		Timeout:   5 * time.Second,
	}
	if srv.implicit {
		cfg.TLS = SMTPImplicit
	}
	if change != nil {
		change(&cfg)
	}
	p, err := NewSMTP(cfg)
	require.NoError(t, err)
	return p
}

func TestSMTPSendStartTLS(t *testing.T) {
	t.Parallel()
	cert := newTestCert(t)
	srv := startFakeSMTP(t, cert, nil)
	p := newTestSMTP(t, cert, srv, nil)
	assert.Equal(t, "smtp", p.Name())

	sent, err := p.Send(context.Background(), testMessage())
	require.NoError(t, err)
	assert.Equal(t, "mld_0ABC.msg_0DEF@example.com", sent.ProviderMessageID)

	got := srv.received()
	require.Len(t, got, 1)
	assert.True(t, got[0].tls, "the message travels encrypted")
	assert.Equal(t, "mailer", got[0].authUser)
	assert.Equal(t, "orders@example.com", got[0].from)
	assert.Equal(t, []string{"ann@example.org"}, got[0].rcpts)
	want, err := BuildMIME(testMessage())
	require.NoError(t, err)
	headerEnd := strings.Index(string(want), "Content-Type")
	assert.Equal(t, string(want[:headerEnd]), strings.ReplaceAll(got[0].data, "\n", "\r\n")[:headerEnd])
	assert.Contains(t, got[0].data, "To: \"Ann\" <ann@example.org>, <bob@example.org>")
	assert.Contains(t, got[0].data, "Cc: <carol@example.org>")
}

func TestSMTPSendImplicitTLS(t *testing.T) {
	t.Parallel()
	cert := newTestCert(t)
	srv := startFakeSMTP(t, cert, func(s *fakeSMTP) { s.implicit = true })
	p := newTestSMTP(t, cert, srv, nil)
	_, err := p.Send(context.Background(), testMessage())
	require.NoError(t, err)
	got := srv.received()
	require.Len(t, got, 1)
	assert.True(t, got[0].tls)
	assert.Equal(t, "mailer", got[0].authUser)
}

func TestSMTPSendWithoutAuth(t *testing.T) {
	t.Parallel()
	cert := newTestCert(t)
	srv := startFakeSMTP(t, cert, nil)
	p := newTestSMTP(t, cert, srv, func(c *SMTPConfig) { c.Username, c.Password = "", "" })
	_, err := p.Send(context.Background(), testMessage())
	require.NoError(t, err)
	got := srv.received()
	require.Len(t, got, 1)
	assert.Empty(t, got[0].authUser)
	assert.True(t, got[0].tls)
}

func TestSMTPSendErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setup  func(*fakeSMTP)
		config func(*SMTPConfig)
		kind   ErrorKind
		code   string
	}{
		{"no STARTTLS offered", func(s *fakeSMTP) { s.noTLS = true }, nil, Unusable, "SMTP_NO_STARTTLS"},
		{"bad credentials", nil, func(c *SMTPConfig) { c.Password = "wrong" }, Unusable, "SMTP_535"},
		{"untrusted certificate", nil, func(c *SMTPConfig) { c.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12} }, Unusable, "SMTP_TLS_CERTIFICATE"},
		{"wrong host name", nil, func(c *SMTPConfig) { c.TLSConfig.ServerName = "mail.example.com" }, Unusable, "SMTP_TLS_CERTIFICATE"},
		{"sender refused", func(s *fakeSMTP) { s.mailReply = "553 5.7.1 sender <orders@example.com> not allowed" }, nil, Unusable, "SMTP_553"},
		{"sender deferred", func(s *fakeSMTP) { s.mailReply = "451 4.3.0 try later" }, nil, Transient, "SMTP_451"},
		{"recipient refused", func(s *fakeSMTP) { s.rcptReply = "550 5.1.1 <ann@example.org> user unknown" }, nil, Refused, "SMTP_550"},
		{"recipient deferred", func(s *fakeSMTP) { s.rcptReply = "450 4.2.1 mailbox busy" }, nil, Transient, "SMTP_450"},
		{"data refused", func(s *fakeSMTP) { s.dataReply = "554 5.3.4 no" }, nil, Refused, "SMTP_554"},
		{"message refused", func(s *fakeSMTP) { s.endReply = "552 5.3.4 message too big" }, nil, Refused, "SMTP_552"},
		{"message deferred", func(s *fakeSMTP) { s.endReply = "421 4.3.0 shutting down" }, nil, Transient, "SMTP_421"},
		{"timeout", func(s *fakeSMTP) { s.stall = true }, func(c *SMTPConfig) { c.Timeout = 200 * time.Millisecond }, Transient, "SMTP_TIMEOUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cert := newTestCert(t)
			srv := startFakeSMTP(t, cert, tc.setup)
			p := newTestSMTP(t, cert, srv, tc.config)
			_, err := p.Send(context.Background(), testMessage())
			require.Error(t, err)
			var se *SendError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, tc.kind, se.Kind, se.Error())
			assert.Equal(t, tc.code, se.Code)
			assertNoPrivateText(t, err)
			assert.NotContains(t, err.Error(), "test-password")
			assert.Empty(t, srv.received(), "nothing was delivered")
		})
	}
}

func TestSMTPSendDialFails(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	p, err := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: port, Timeout: time.Second})
	require.NoError(t, err)
	_, err = p.Send(context.Background(), testMessage())
	require.Error(t, err)
	assert.Equal(t, Transient, KindOf(err))
}

func TestSMTPSendContextCancelled(t *testing.T) {
	t.Parallel()
	cert := newTestCert(t)
	srv := startFakeSMTP(t, cert, func(s *fakeSMTP) { s.stall = true })
	p := newTestSMTP(t, cert, srv, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now().UTC()
	_, err := p.Send(ctx, testMessage())
	require.Error(t, err)
	assert.Equal(t, Transient, KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestSMTPSendRefusesBadAddresses(t *testing.T) {
	t.Parallel()
	p, err := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: 1})
	require.NoError(t, err)
	for _, change := range []func(*Message){
		func(m *Message) { m.Recipient = "" },
		func(m *Message) { m.Recipient = "ann@example.org\r\nRCPT TO:<x@example.org>" },
		func(m *Message) { m.Subject = "a\nb" },
	} {
		m := testMessage()
		change(&m)
		_, err := p.Send(context.Background(), m)
		require.Error(t, err)
		assert.Equal(t, Unusable, KindOf(err))
	}
}

func TestNewSMTP(t *testing.T) {
	t.Parallel()
	p, err := NewSMTP(SMTPConfig{Host: "smtp.example.com"})
	require.NoError(t, err)
	assert.Equal(t, "smtp.example.com:587", p.addr)
	assert.False(t, p.implicit)
	assert.Equal(t, "smtp.example.com", p.tls.ServerName)
	assert.Equal(t, uint16(tls.VersionTLS12), p.tls.MinVersion)
	assert.Equal(t, 30*time.Second, p.timeout)

	p, err = NewSMTP(SMTPConfig{Host: "smtp.example.com", Port: 465, TLS: "implicit"})
	require.NoError(t, err)
	assert.Equal(t, "smtp.example.com:465", p.addr)
	assert.True(t, p.implicit)

	for _, cfg := range []SMTPConfig{{}, {Host: "h", TLS: "none"}, {Host: "h", Port: 70000}} {
		_, err := NewSMTP(cfg)
		require.Error(t, err)
	}

	state, err := p.DomainStatus(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, DomainVerified, state)
	records, err := p.RegisterDomain(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Empty(t, records)
}
