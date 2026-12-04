package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/sdk"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// MailAddress is a recipient or a list member as the framework writes it.
type MailAddress struct {
	_       struct{} `additionalProperties:"true"`
	Address string   `json:"address,omitempty"`
	Name    string   `json:"name,omitempty"`
}

// MailItem is one item: a MAIL row's payload (the framework's contract section 15). Every member is
// optional to the schema and other members are allowed, so a bad item is refused alone
// (INVALID_ITEM), never the whole request.
type MailItem struct {
	_              struct{}      `additionalProperties:"true"`
	ID             string        `json:"id,omitempty" doc:"The message's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id the application already sent is answered DUPLICATE"`
	Type           string        `json:"type,omitempty" doc:"A synced mail type of an application the caller reaches"`
	To             []MailAddress `json:"to,omitempty" doc:"At least one; to, cc and bcc together at most 50"`
	Cc             []MailAddress `json:"cc,omitempty"`
	Bcc            []MailAddress `json:"bcc,omitempty"`
	Sender         string        `json:"sender,omitempty" doc:"A sender code of the application ([a-z][a-z0-9-]*); default when absent"`
	ReplyTo        string        `json:"replyTo,omitempty"`
	Subject        string        `json:"subject,omitempty" doc:"1 to 255 characters, no line break"`
	Text           string        `json:"text,omitempty"`
	HTML           string        `json:"html,omitempty"`
	Reference      string        `json:"reference,omitempty" doc:"Optional, at most 255 characters, no line break"`
	CorrelationID  string        `json:"correlationId,omitempty" doc:"1 to 100 characters"`
	ClientCode     string        `json:"clientCode,omitempty" doc:"The client's identifier (or its clt_ id); absent: a mail with no client"`
	IdempotencyKey string        `json:"idempotencyKey,omitempty" doc:"Optional, at most 100 bytes: a second item with the key is DUPLICATE"`
	ExpiresAt      string        `json:"expiresAt,omitempty" doc:"RFC 3339: a delivery not sent by then is dropped EXPIRED"`
}

// MailBatchRequest is the body of POST /api/mail/batch.
type MailBatchRequest struct {
	Items []MailItem `json:"items"`
}

// MailResult is one item's outcome, positional (docs/mail-spec.md section 4.2).
type MailResult struct {
	ID     string `json:"id"`
	Status string `json:"status" enum:"SUCCESS,BAD_REQUEST,FORBIDDEN"`
	Code   string `json:"code" enum:"ACCEPTED,DUPLICATE,TYPE_NOT_FOUND,TYPE_NOT_OWNED,SENDER_NOT_FOUND,CLIENT_NOT_FOUND,CLIENT_FORBIDDEN,INVALID_ITEM"`
	Error  string `json:"error,omitempty"`
}

// MailBatchResponse is the answer of POST /api/mail/batch.
type MailBatchResponse struct {
	Results []MailResult `json:"results"`
}

// The result codes.
const (
	CodeAccepted        = "ACCEPTED"
	CodeDuplicate       = "DUPLICATE"
	CodeTypeNotFound    = "TYPE_NOT_FOUND"
	CodeTypeNotOwned    = "TYPE_NOT_OWNED"
	CodeSenderNotFound  = "SENDER_NOT_FOUND"
	CodeClientNotFound  = "CLIENT_NOT_FOUND"
	CodeClientForbidden = "CLIENT_FORBIDDEN"
	CodeInvalidItem     = "INVALID_ITEM"
)

var messageIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

type refusal struct{ code, message string }

func (r *refusal) result(id string) MailResult {
	status := "BAD_REQUEST"
	if r.code == CodeTypeNotOwned || r.code == CodeClientForbidden {
		status = "FORBIDDEN"
	}
	return MailResult{ID: id, Status: status, Code: r.code, Error: r.code + ": " + r.message}
}

// prepared is an item that passed every check.
type prepared struct {
	idx       int
	item      *MailItem
	ty        *mailtype.Type
	client    *client.Client
	expiresAt time.Time
}

// rateLimited is the whole-batch refusal of an application paused at ingest or over its rate:
// 429 with Retry-After, so the outbox keeps the rows and spends no attempt.
type rateLimited struct {
	retryAfter time.Duration
	Code       string `json:"error"`
	Message    string `json:"message"`
}

func (e *rateLimited) Error() string  { return e.Message }
func (e *rateLimited) GetStatus() int { return http.StatusTooManyRequests }
func (e *rateLimited) GetHeaders() http.Header {
	secs := max(1, int((e.retryAfter+time.Second-1)/time.Second))
	return http.Header{"Retry-After": []string{strconv.Itoa(secs)}}
}

const pausedRetryAfter = 5 * time.Second

func (s *State) ingest(ctx context.Context, req *apicommon.In[MailBatchRequest]) (*apicommon.Out[MailBatchResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, PermIngest); err != nil {
		return nil, err
	}
	items := req.Body.Items
	if len(items) > mail.MaxBatchItems {
		return nil, httperror.BadRequest("BATCH_TOO_LARGE", fmt.Sprintf("max %d items per batch", mail.MaxBatchItems))
	}
	now := s.now()
	results := make([]MailResult, len(items))
	c := s.confine(ac)
	var ok []prepared
	perApp := map[string]int{}
	appCode := map[string]string{}
	for i := range items {
		p, ref, err := s.prepare(ctx, c, now, &items[i])
		if err != nil {
			return nil, err
		}
		if ref != nil {
			results[i] = ref.result(items[i].ID)
			mail.IngestItems.WithLabelValues(c.applicationLabel(items[i].Type), ref.code).Inc()
			continue
		}
		p.idx = i
		ok = append(ok, *p)
		perApp[p.ty.ApplicationID]++
		appCode[p.ty.ApplicationID] = p.ty.ApplicationCode
	}
	q := dbq.New(s.Pool)
	for appID, n := range perApp {
		if wait, code, admitted := s.admit(ctx, q, appID, n); !admitted {
			mail.IngestRejected.WithLabelValues(appCode[appID], code).Inc()
			return nil, &rateLimited{retryAfter: wait, Code: code, Message: "the application " + appCode[appID] + " may not send mail now; retry later"}
		}
	}
	if len(ok) > 0 {
		if err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			return s.write(ctx, tx, ac, now, ok, results)
		}); err != nil {
			return nil, usecase.Internal("MAIL", "recording the mail failed", err)
		}
		for _, p := range ok {
			mail.IngestItems.WithLabelValues(p.ty.ApplicationCode, results[p.idx].Code).Inc()
		}
	}
	return &apicommon.Out[MailBatchResponse]{Body: MailBatchResponse{Results: results}}, nil
}

// write records the accepted items in tx: their ingest keys (a duplicate answers the first
// message's id), messages and deliveries, then wakes the sender.
func (s *State) write(ctx context.Context, tx pgx.Tx, ac *auth.AuthContext, now time.Time, ok []prepared, results []MailResult) error {
	q := dbq.New(tx)
	var dp dbq.MailDeliveriesInsertParams
	dp.CreatedAt = now
	accepted := 0
	for _, p := range ok {
		it := p.item
		clientKey, clientID := "", (*string)(nil)
		if p.client != nil {
			id := string(p.client.ID)
			clientKey, clientID = id, &id
		}
		dup, err := s.claimKey(ctx, q, p.ty.ApplicationID, "ID", "", it.ID, it.ID, now)
		if err != nil {
			return err
		}
		if dup == "" && it.IdempotencyKey != "" {
			if dup, err = s.claimKey(ctx, q, p.ty.ApplicationID, "KEY", clientKey, it.IdempotencyKey, it.ID, now); err != nil {
				return err
			}
		}
		if dup != "" {
			results[p.idx] = MailResult{ID: dup, Status: "SUCCESS", Code: CodeDuplicate}
			continue
		}
		headers, err := json.Marshal(struct {
			To []MailAddress `json:"to"`
			Cc []MailAddress `json:"cc,omitempty"`
		}{it.To, it.Cc})
		if err != nil {
			return err
		}
		if err := q.MailMessageInsert(ctx, dbq.MailMessageInsertParams{
			ID: it.ID, CreatedAt: now, ApplicationID: p.ty.ApplicationID, ApplicationCode: p.ty.ApplicationCode,
			ClientID: clientID, TypeID: p.ty.ID, TypeCode: p.ty.Code, SenderCode: nonEmpty(it.Sender),
			ReplyTo: nonEmpty(it.ReplyTo), Subject: it.Subject, TextBody: nonEmpty(it.Text), HtmlBody: nonEmpty(it.HTML),
			Headers: headers, Reference: nonEmpty(it.Reference), CorrelationID: it.CorrelationID,
			IdempotencyKey: nonEmpty(it.IdempotencyKey), ExpiresAt: p.expiresAt, ReceivedBy: ac.PrincipalID,
		}); err != nil {
			return fmt.Errorf("insert message: %w", err)
		}
		for _, r := range []struct {
			role string
			list []MailAddress
		}{{"TO", it.To}, {"CC", it.Cc}, {"BCC", it.Bcc}} {
			for _, a := range r.list {
				lower := strings.ToLower(a.Address)
				dp.Ids = append(dp.Ids, tsid.Generate(tsid.MailDelivery))
				dp.MessageIds = append(dp.MessageIds, it.ID)
				dp.ApplicationIds = append(dp.ApplicationIds, p.ty.ApplicationID)
				dp.ClientIds = append(dp.ClientIds, clientKey)
				dp.TypeIds = append(dp.TypeIds, p.ty.ID)
				dp.Subdomains = append(dp.Subdomains, p.ty.Subdomain)
				dp.Recipients = append(dp.Recipients, a.Address)
				dp.RecipientsLower = append(dp.RecipientsLower, lower)
				dp.Roles = append(dp.Roles, r.role)
				dp.Fingerprints = append(dp.Fingerprints, mail.Fingerprint(p.ty.ApplicationCode, clientKey, p.ty.Code, lower, it.Subject, it.Text, it.HTML))
				dp.ExpiresAts = append(dp.ExpiresAts, p.expiresAt)
			}
		}
		results[p.idx] = MailResult{ID: it.ID, Status: "SUCCESS", Code: CodeAccepted}
		accepted++
	}
	if accepted == 0 {
		return nil
	}
	if err := q.MailDeliveriesInsert(ctx, dp); err != nil {
		return fmt.Errorf("insert deliveries: %w", err)
	}
	return q.MailIngestedNotify(ctx)
}

// claimKey inserts an ingest key; when it is already there it returns the stored message id.
func (s *State) claimKey(ctx context.Context, q *dbq.Queries, appID, kind, clientKey, key, messageID string, now time.Time) (string, error) {
	n, err := q.MailIngestKeyInsert(ctx, dbq.MailIngestKeyInsertParams{
		ApplicationID: appID, Kind: kind, ClientKey: clientKey, Key: key, MessageID: messageID, CreatedAt: now,
	})
	if err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	if n > 0 {
		return "", nil
	}
	first, err := q.MailIngestKeyFind(ctx, dbq.MailIngestKeyFindParams{ApplicationID: appID, Kind: kind, ClientKey: clientKey, Key: key})
	if err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	return first, nil
}

// admit decides whether an application may deliver n items now (section 4.2): false with the time
// to wait when it is paused at ingest or over its rate (a token bucket per application and per
// process, from mail_app_settings, default 50 a second, burst 500).
func (s *State) admit(ctx context.Context, q *dbq.Queries, appID string, n int) (time.Duration, string, bool) {
	r, burst := float64(mail.DefaultIngestRate), mail.DefaultIngestBurst
	st, err := q.MailAppSettingsFind(ctx, appID)
	if err == nil {
		if st.IngestPaused {
			return pausedRetryAfter, "MAIL_INGEST_PAUSED", false
		}
		if st.IngestRate != nil {
			r = float64(*st.IngestRate)
		}
		if st.IngestBurst != nil {
			burst = int(*st.IngestBurst)
		}
	}
	s.mu.Lock()
	if s.limiters == nil {
		s.limiters = map[string]*rate.Limiter{}
	}
	lim := s.limiters[appID]
	if lim == nil {
		lim = rate.NewLimiter(rate.Limit(r), burst)
		s.limiters[appID] = lim
	} else {
		if lim.Limit() != rate.Limit(r) {
			lim.SetLimit(rate.Limit(r))
		}
		if lim.Burst() != burst {
			lim.SetBurst(burst)
		}
	}
	s.mu.Unlock()
	n = min(n, burst)
	now := time.Now()
	res := lim.ReserveN(now, n)
	if !res.OK() {
		return time.Second, "MAIL_INGEST_RATE", false
	}
	if d := res.DelayFrom(now); d > 0 {
		res.CancelAt(now)
		return d, "MAIL_INGEST_RATE", false
	}
	return 0, "", true
}

// prepare checks one item (section 4.1): shape, type (ownership before existence), client, sender.
func (s *State) prepare(ctx context.Context, c *confinement, now time.Time, it *MailItem) (*prepared, *refusal, error) {
	invalid := func(format string, args ...any) (*prepared, *refusal, error) {
		return nil, &refusal{CodeInvalidItem, fmt.Sprintf(format, args...)}, nil
	}
	if !messageIDPattern.MatchString(it.ID) {
		return invalid("id is 1 to 64 characters [0-9A-Za-z_-]")
	}
	if len(it.To) == 0 {
		return invalid("to names at least one recipient")
	}
	if n := len(it.To) + len(it.Cc) + len(it.Bcc); n > mail.MaxRecipients {
		return invalid("at most %d recipients in all", mail.MaxRecipients)
	}
	for _, list := range [][]MailAddress{it.To, it.Cc, it.Bcc} {
		for _, a := range list {
			if err := mail.CheckAddress(a.Address); err != nil {
				return invalid("a recipient: %s", err.Error())
			}
			if err := mail.CheckText(a.Name, mail.MaxDisplayName); err != nil {
				return invalid("a recipient's name %s", err.Error())
			}
		}
	}
	if it.ReplyTo != "" {
		if err := mail.CheckAddress(it.ReplyTo); err != nil {
			return invalid("replyTo: %s", err.Error())
		}
	}
	if it.Sender != "" && !mail.SenderCodeValid(it.Sender) {
		return invalid("sender is a code [a-z][a-z0-9-]*, at most %d", mail.MaxSenderCode)
	}
	if it.Subject == "" {
		return invalid("subject is required")
	}
	if err := mail.CheckText(it.Subject, mail.MaxSubject); err != nil {
		return invalid("subject %s", err.Error())
	}
	if it.Text == "" && it.HTML == "" {
		return invalid("text or html is required")
	}
	if !utf8.ValidString(it.Text) || !utf8.ValidString(it.HTML) {
		return invalid("text and html are UTF-8")
	}
	if len(it.Text)+len(it.HTML) > mail.MaxBodyBytes {
		return invalid("text and html together are at most %d bytes", mail.MaxBodyBytes)
	}
	if it.Reference != "" {
		if err := mail.CheckText(it.Reference, mail.MaxReference); err != nil {
			return invalid("reference %s", err.Error())
		}
	}
	if it.CorrelationID == "" || utf8.RuneCountInString(it.CorrelationID) > mail.MaxCorrelationID {
		return invalid("correlationId is 1 to %d characters", mail.MaxCorrelationID)
	}
	if it.IdempotencyKey != "" && (strings.TrimSpace(it.IdempotencyKey) == "" || len(it.IdempotencyKey) > mail.MaxIdempotencyKey) {
		return invalid("idempotencyKey is not blank and at most %d bytes", mail.MaxIdempotencyKey)
	}
	cfg := s.Config.WithDefaults()
	expires := now.Add(mail.DefaultHold)
	if it.ExpiresAt != "" {
		at, err := time.Parse(time.RFC3339Nano, it.ExpiresAt)
		if err != nil {
			return invalid("expiresAt is an RFC 3339 instant")
		}
		expires = at.UTC()
	}
	expires = minTime(expires, now.Add(cfg.MaxHold))

	ty, ref, err := c.mailType(ctx, it.Type)
	if err != nil || ref != nil {
		return nil, ref, err
	}
	var cl *client.Client
	if strings.TrimSpace(it.ClientCode) != "" {
		if cl, ref, err = c.client(ctx, it.ClientCode, ty); err != nil || ref != nil {
			return nil, ref, err
		}
	}
	code := it.Sender
	if code == "" {
		code = mail.DefaultSender
	}
	if code != mail.DefaultSender || cfg.PlatformDomain == "" {
		var clientID *string
		if cl != nil {
			id := string(cl.ID)
			clientID = &id
		}
		exists, err := dbq.New(s.Pool).MailSenderCodeExists(ctx, dbq.MailSenderCodeExistsParams{ApplicationID: ty.ApplicationID, Code: code, ClientID: clientID})
		if err != nil {
			return nil, nil, usecase.Internal("REPO", "sender lookup failed", err)
		}
		if !exists {
			return nil, &refusal{CodeSenderNotFound, "the application " + ty.ApplicationCode + " has no sender " + code}, nil
		}
	}
	return &prepared{item: it, ty: ty, client: cl, expiresAt: expires}, nil, nil
}

// confinement resolves and checks what an item names, memoised for one request: an
// application-scoped caller reaches only its own applications' types (checked on the code's first
// segment before the type is looked up), and the client must exist, be reachable by the caller
// and be served by the type's application.
type confinement struct {
	s       *State
	ac      *auth.AuthContext
	scope   *sdk.AppScope
	types   map[string]*mailtype.Type
	clients map[string]*client.Client
	served  map[[2]string]bool
}

func (s *State) confine(ac *auth.AuthContext) *confinement {
	return &confinement{
		s: s, ac: ac, scope: sdk.NewAppScope(s.Apps),
		types: map[string]*mailtype.Type{}, clients: map[string]*client.Client{}, served: map[[2]string]bool{},
	}
}

func (c *confinement) mailType(ctx context.Context, code string) (*mailtype.Type, *refusal, error) {
	seg, err := mailtype.ParseCode(code)
	if err != nil {
		return nil, &refusal{CodeInvalidItem, err.Error()}, nil
	}
	ok, err := c.scope.CanAccessCode(ctx, c.ac, seg.Application)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, &refusal{CodeTypeNotOwned, "the mail type " + code + " belongs to an application this credential cannot send for"}, nil
	}
	t, seen := c.types[code]
	if !seen {
		if t, err = c.s.MailTypes.FindByCode(ctx, code); err != nil {
			return nil, nil, usecase.Internal("REPO", "mail type lookup failed", err)
		}
		c.types[code] = t
	}
	if t == nil {
		return nil, &refusal{CodeTypeNotFound, "no mail type " + code + " is synced: sync the application's mail types before sending"}, nil
	}
	return t, nil, nil
}

func (c *confinement) client(ctx context.Context, code string, t *mailtype.Type) (*client.Client, *refusal, error) {
	code = strings.TrimSpace(code)
	cl, seen := c.clients[code]
	if !seen {
		var err error
		if cl, err = c.s.Clients.FindByIdentifier(ctx, code); err != nil {
			return nil, nil, usecase.Internal("REPO", "client lookup failed", err)
		}
		if cl == nil && strings.HasPrefix(code, "clt_") {
			if cl, err = c.s.Clients.FindByID(ctx, code); err != nil {
				return nil, nil, usecase.Internal("REPO", "client lookup failed", err)
			}
		}
		c.clients[code] = cl
	}
	if cl == nil {
		return nil, &refusal{CodeClientNotFound, "no client " + code}, nil
	}
	if !c.ac.CanAccessClient(string(cl.ID)) {
		return nil, &refusal{CodeClientForbidden, "this credential does not reach the client " + code}, nil
	}
	key := [2]string{t.ApplicationID, string(cl.ID)}
	served, seen := c.served[key]
	if !seen {
		cfg, err := c.s.ClientConfigs.FindByApplicationAndClient(ctx, t.ApplicationID, string(cl.ID))
		if err != nil {
			return nil, nil, usecase.Internal("REPO", "application client lookup failed", err)
		}
		served = cfg != nil && cfg.Enabled
		c.served[key] = served
	}
	if !served {
		return nil, &refusal{CodeClientForbidden, "the application " + t.ApplicationCode + " does not serve the client " + code}, nil
	}
	return cl, nil, nil
}

// applicationLabel is the application of a type the request resolved, for a metric label;
// "unknown" otherwise, so a label never carries what a caller wrote.
func (c *confinement) applicationLabel(code string) string {
	if t := c.types[code]; t != nil {
		return t.ApplicationCode
	}
	return "unknown"
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
