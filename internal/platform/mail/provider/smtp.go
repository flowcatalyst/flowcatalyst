package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// The SMTP TLS modes.
const (
	SMTPStartTLS = "starttls"
	SMTPImplicit = "implicit"
)

// SMTPConfig configures the SMTP provider. TLS is always required.
type SMTPConfig struct {
	Host               string
	Port               int // 0 = 587
	Username, Password string
	TLS                string        // "starttls" (default) or "implicit"
	TLSConfig          *tls.Config   // nil: ServerName Host, at least TLS 1.2
	Timeout            time.Duration // 0 = 30s, for the whole conversation
	LocalName          string        // the EHLO name; "" = "localhost"
}

// SMTP sends through an SMTP relay, over TLS only (docs/mail-spec.md 6.4).
type SMTP struct {
	addr      string
	host      string
	user, pwd string
	implicit  bool
	tls       *tls.Config
	timeout   time.Duration
	localName string
}

// NewSMTP builds the SMTP provider.
func NewSMTP(cfg SMTPConfig) (*SMTP, error) {
	if cfg.Host == "" {
		return nil, errors.New("smtp: no host")
	}
	port := cfg.Port
	if port == 0 {
		port = 587
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("smtp: the port is out of range")
	}
	var implicit bool
	switch strings.ToLower(cfg.TLS) {
	case "", SMTPStartTLS:
	case SMTPImplicit:
		implicit = true
	default:
		return nil, errors.New(`smtp: TLS must be "starttls" or "implicit"`)
	}
	var tc *tls.Config
	if cfg.TLSConfig != nil {
		tc = cfg.TLSConfig.Clone()
	} else {
		tc = &tls.Config{}
	}
	if tc.ServerName == "" {
		tc.ServerName = cfg.Host
	}
	if tc.MinVersion < tls.VersionTLS12 {
		tc.MinVersion = tls.VersionTLS12
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &SMTP{
		addr:      net.JoinHostPort(cfg.Host, strconv.Itoa(port)),
		host:      cfg.Host,
		user:      cfg.Username,
		pwd:       cfg.Password,
		implicit:  implicit,
		tls:       tc,
		timeout:   timeout,
		localName: cfg.LocalName,
	}, nil
}

// Name is "smtp".
func (s *SMTP) Name() string { return "smtp" }

// Send runs one SMTP conversation over TLS: AUTH PLAIN when a username is
// set, MAIL FROM the sender, RCPT TO the one recipient, DATA the MIME.
func (s *SMTP) Send(ctx context.Context, m Message) (Sent, error) {
	if m.Recipient == "" || strings.ContainsAny(m.Recipient, "\r\n") || strings.ContainsAny(m.From.Address, "\r\n") {
		return Sent{}, sendErr(Unusable, "SMTP_INVALID_ADDRESS", errors.New("smtp: the sender or the recipient is not a single address"))
	}
	raw, err := BuildMIME(m)
	if err != nil {
		return Sent{}, sendErr(Unusable, "MAIL_MIME_INVALID", err)
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return Sent{}, sendErr(Transient, "SMTP_DIAL", err)
	}
	// The connection dies with the context; the deadline bounds every read
	// and write in between.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(deadline); err != nil {
		return Sent{}, sendErr(Transient, "SMTP_CONNECTION", err)
	}

	if s.implicit {
		tc := tls.Client(conn, s.tls)
		if err := tc.HandshakeContext(ctx); err != nil {
			return Sent{}, tlsError(err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return Sent{}, replyError(ctx, "greeting", err, Unusable)
	}
	defer func() { _ = c.Close() }()
	localName := s.localName
	if localName == "" {
		localName = "localhost"
	}
	// Say EHLO explicitly so its failure is reported as such (Extension
	// below would hide it).
	if err := c.Hello(localName); err != nil {
		return Sent{}, replyError(ctx, "EHLO", err, Unusable)
	}
	if !s.implicit {
		ok, _ := c.Extension("STARTTLS")
		if !ok {
			return Sent{}, sendErr(Unusable, "SMTP_NO_STARTTLS", errors.New("smtp: the server does not offer STARTTLS"))
		}
		if err := c.StartTLS(s.tls); err != nil {
			if _, ok := errors.AsType[*textproto.Error](err); ok {
				return Sent{}, replyError(ctx, "STARTTLS", err, Unusable)
			}
			return Sent{}, tlsError(err)
		}
	}
	if _, isTLS := c.TLSConnectionState(); !isTLS {
		return Sent{}, sendErr(Unusable, "SMTP_NO_TLS", errors.New("smtp: the connection is not encrypted"))
	}
	if s.user != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return Sent{}, sendErr(Unusable, "SMTP_NO_AUTH", errors.New("smtp: the server does not offer AUTH"))
		}
		if err := c.Auth(smtp.PlainAuth("", s.user, s.pwd, s.host)); err != nil {
			return Sent{}, replyError(ctx, "AUTH", err, Unusable)
		}
	}
	if err := c.Mail(m.From.Address); err != nil {
		return Sent{}, replyError(ctx, "MAIL FROM", err, Unusable)
	}
	if err := c.Rcpt(m.Recipient); err != nil {
		return Sent{}, replyError(ctx, "RCPT TO", err, Refused)
	}
	w, err := c.Data()
	if err != nil {
		return Sent{}, replyError(ctx, "DATA", err, Refused)
	}
	if _, err := w.Write(raw); err != nil {
		return Sent{}, replyError(ctx, "DATA", err, Refused)
	}
	if err := w.Close(); err != nil {
		return Sent{}, replyError(ctx, "DATA", err, Refused)
	}
	// The message is accepted; a failed QUIT changes nothing.
	_ = c.Quit()
	return Sent{ProviderMessageID: strings.Trim(m.MessageIDHeader, "<>")}, nil
}

// replyError classifies a failed SMTP step: a 5xx reply is permanentKind
// (Refused for RCPT TO and DATA, Unusable before), a 4xx reply Transient, and
// a dropped connection or a timeout Transient. The server's reply text is not
// kept: it can quote an address.
func replyError(ctx context.Context, stage string, err error, permanentKind ErrorKind) *SendError {
	if tpErr, ok := errors.AsType[*textproto.Error](err); ok {
		code := "SMTP_" + strconv.Itoa(tpErr.Code)
		cause := fmt.Errorf("smtp: %s answered %d", stage, tpErr.Code)
		switch {
		case tpErr.Code == 535 || tpErr.Code == 534 || tpErr.Code == 530:
			return sendErr(Unusable, code, cause)
		case tpErr.Code >= 500:
			return sendErr(permanentKind, code, cause)
		default:
			return sendErr(Transient, code, cause)
		}
	}
	// The context's end closes the connection, racing the read deadline:
	// ask the context first.
	switch ctxErr := ctx.Err(); {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return sendErr(Transient, "SMTP_TIMEOUT", fmt.Errorf("smtp: %s timed out", stage))
	case ctxErr != nil:
		return sendErr(Transient, "SMTP_CANCELLED", fmt.Errorf("smtp: %s: %w", stage, ctxErr))
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return sendErr(Transient, "SMTP_TIMEOUT", fmt.Errorf("smtp: %s timed out", stage))
	}
	return sendErr(Transient, "SMTP_CONNECTION", fmt.Errorf("smtp: %s failed: %w", stage, scrubSMTP(err)))
}

// scrubSMTP keeps an error that is not a server reply, unless its text could
// carry the conversation (net/smtp's own errors quote no address; a
// protocol error can quote a line).
func scrubSMTP(err error) error {
	if _, ok := errors.AsType[textproto.ProtocolError](err); ok {
		return errors.New("protocol error")
	}
	return err
}

// tlsError classifies a failed handshake: a certificate that does not verify
// is Unusable (the relay is misconfigured or not the relay); anything else
// Transient.
func tlsError(err error) *SendError {
	var (
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		invalid     x509.CertificateInvalidError
		verifyErr   *tls.CertificateVerificationError
	)
	if errors.As(err, &unknownAuth) || errors.As(err, &hostErr) || errors.As(err, &invalid) || errors.As(err, &verifyErr) {
		return sendErr(Unusable, "SMTP_TLS_CERTIFICATE", err)
	}
	return sendErr(Transient, "SMTP_TLS", err)
}

// RegisterDomain has nothing to register: the relay decides what it accepts.
func (s *SMTP) RegisterDomain(context.Context, string) ([]DNSRecord, error) { return nil, nil }

// DomainStatus is always VERIFIED.
func (s *SMTP) DomainStatus(context.Context, string) (DomainState, error) {
	return DomainVerified, nil
}
