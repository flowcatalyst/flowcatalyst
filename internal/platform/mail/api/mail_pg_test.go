//go:build integration

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	mailtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// fakeProvider records the copies it is given; fail decides an answer per recipient.
type fakeProvider struct {
	mu   sync.Mutex
	sent []provider.Message
	fail func(m provider.Message) error
}

func (p *fakeProvider) Name() string { return "fake" }
func (p *fakeProvider) Send(_ context.Context, m provider.Message) (provider.Sent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		if err := p.fail(m); err != nil {
			return provider.Sent{}, err
		}
	}
	p.sent = append(p.sent, m)
	return provider.Sent{ProviderMessageID: "pm-" + m.DeliveryID}, nil
}

func (p *fakeProvider) RegisterDomain(context.Context, string) ([]provider.DNSRecord, error) {
	return nil, nil
}

func (p *fakeProvider) DomainStatus(context.Context, string) (provider.DomainState, error) {
	return provider.DomainVerified, nil
}

type clientCodes struct{ repo *client.Repository }

func (c clientCodes) ClientCode(ctx context.Context, id string) (string, error) {
	cl, err := c.repo.FindByID(ctx, id)
	if err != nil || cl == nil {
		return "", err
	}
	return cl.Identifier, nil
}

type fixture struct {
	s      *State
	sender *mail.Sender
	fake   *fakeProvider
	pool   *pgxpool.Pool
	app    string
	other  string
	acme   string
	typeID string
}

const (
	typeCode  = "mailtest:billing:invoice:issued"
	otherType = "mailother:billing:invoice:issued"
)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	pool := testpg.Pool(t)
	uow := usecasepgx.New(pool, platformsink.New())
	f := &fixture{pool: pool, fake: &fakeProvider{}}
	platform := testpg.EnsureApplication(t, "platform")
	f.app = testpg.EnsureApplication(t, "mailtest")
	f.other = testpg.EnsureApplication(t, "mailother")
	f.acme = "clt_mailacme0001"
	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier) VALUES ($1, 'mailacme', 'mailacme') ON CONFLICT DO NOTHING`, f.acme)
	require.NoError(t, err)
	testpg.EnableApplicationForClient(t, f.app, f.acme)
	for _, q := range []string{
		`DELETE FROM mail_deliveries`, `DELETE FROM mail_messages`, `DELETE FROM mail_ingest_keys`,
		`DELETE FROM mail_suppressions`, `DELETE FROM mail_pauses`, `DELETE FROM mail_limits`,
		`DELETE FROM mail_app_settings`, `DELETE FROM mail_senders`, `DELETE FROM mail_domains`,
		`DELETE FROM usage_counters WHERE client_id = 'clt_mailacme0001'`,
		`DELETE FROM usage_entries WHERE client_id = 'clt_mailacme0001'`,
		`DELETE FROM msg_events WHERE type LIKE 'platform:mail:%'`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	types := mailtype.NewRepository(pool)
	for app, code := range map[string]string{f.app: typeCode, f.other: otherType} {
		appCode, _, _ := strings.Cut(code, ":")
		_, err := usecaseop.Run(ctx, uow, mailtypeops.SyncMailTypes(types), mailtypeops.SyncMailTypesCommand{
			ApplicationID: app, ApplicationCode: appCode, PlatformApplicationID: platform,
			MailTypes: []mailtypeops.SyncMailTypeInput{{Code: code, Name: "Invoice", RepeatWindowSeconds: 3600}},
		}, testpg.TestEC())
		require.NoError(t, err)
	}
	ty, err := types.FindByCode(ctx, typeCode)
	require.NoError(t, err)
	f.typeID = ty.ID
	// the platform's verified domain: the default sender is mailtest@mail.example.com
	_, err = pool.Exec(ctx, `INSERT INTO mail_domains (id, domain, ownership_token, ownership_verified_at, status, provider_status, created_at, updated_at)
		VALUES ($1, 'mail.example.com', 'tok', now(), 'VERIFIED', '{"fake":"VERIFIED"}', now(), now())`, tsid.Generate(tsid.MailDomain))
	require.NoError(t, err)

	cfg := mail.Config{PlatformDomain: "mail.example.com", BodyRetentionDays: -1}.WithDefaults()
	repo := mail.NewRepository(pool)
	f.s = &State{
		Pool: pool, Apps: application.NewRepository(pool), ClientConfigs: application.NewClientConfigRepo(pool),
		Clients: client.NewRepository(pool), MailTypes: types, UoW: uow, Config: cfg, Repo: repo,
		Checker: mailops.DomainChecker{Providers: []provider.Provider{f.fake}},
		Now:     testpg.NanoClock,
	}
	f.sender = &mail.Sender{
		Pool: pool, Providers: []provider.Provider{f.fake}, Ledger: usage.NewLedger(pool, 3), Events: platformsink.New(),
		Clients: clientCodes{client.NewRepository(pool)}, Config: cfg,
		PlatformApplicationID: func(context.Context) (string, error) { return platform, nil },
		Now:                   testpg.NanoClock,
	}
	f.s.Callbacks = f.sender
	return f
}

func service(perms ...string) context.Context {
	return auth.WithContext(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_mailsvc", Scope: auth.ScopeAnchor, Applications: nil,
		Permissions: perms, PrincipalType: auth.PrincipalTypeService,
	})
}

func (f *fixture) svc() context.Context {
	return auth.WithContext(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_mailsvc", Scope: auth.ScopeAnchor, Applications: []string{f.app},
		Permissions: []string{PermIngest}, PrincipalType: auth.PrincipalTypeService,
	})
}

func opCtx() context.Context {
	return auth.WithContext(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_mailop", Scope: auth.ScopeAnchor, AllApplications: true,
		Permissions: []string{"platform:admin:mail:view", "platform:admin:mail:manage"}, PrincipalType: auth.PrincipalTypeUser,
	})
}

func item(id, to, subject string) MailItem {
	return MailItem{
		ID: id, Type: typeCode, To: []MailAddress{{Address: to, Name: "Zoe"}}, Subject: subject,
		Text: "Your invoice", HTML: "<p>Your invoice</p>", CorrelationID: "corr-" + id, ClientCode: "mailacme",
		Reference: "invoice:" + id,
	}
}

func (f *fixture) ingest(t *testing.T, items ...MailItem) []MailResult {
	t.Helper()
	out, err := f.s.ingest(f.svc(), &apicommon.In[MailBatchRequest]{Body: MailBatchRequest{Items: items}})
	require.NoError(t, err)
	return out.Body.Results
}

func (f *fixture) pass(t *testing.T) {
	t.Helper()
	require.NoError(t, f.sender.Pass(context.Background()))
}

type delivery struct {
	Status, Recipient string
	Reason, LastError *string
}

func (f *fixture) deliveries(t *testing.T, messageID string) []delivery {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT status, recipient, reason, last_error FROM mail_deliveries WHERE message_id = $1 ORDER BY role DESC, recipient`, messageID)
	require.NoError(t, err)
	defer rows.Close()
	var out []delivery
	for rows.Next() {
		var d delivery
		require.NoError(t, rows.Scan(&d.Status, &d.Recipient, &d.Reason, &d.LastError))
		out = append(out, d)
	}
	return out
}

type event struct {
	Type     string
	ClientID *string
	Audience *string
	Data     map[string]any
}

func (f *fixture) events(t *testing.T, eventType string) []event {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT e.type, e.client_id, e.audience_application_code, COALESCE(e.data::text, p.data::text)
		FROM msg_events e LEFT JOIN msg_payloads p ON p.id = e.payload_id AND p.created_at = e.created_at
		WHERE e.type = $1 ORDER BY e.created_at`, eventType)
	require.NoError(t, err)
	defer rows.Close()
	var out []event
	for rows.Next() {
		var e event
		var raw []byte
		require.NoError(t, rows.Scan(&e.Type, &e.ClientID, &e.Audience, &raw))
		require.NoError(t, json.Unmarshal(raw, &e.Data))
		out = append(out, e)
	}
	return out
}

// An accepted message is one delivery per recipient; each passes the controls, is counted on its
// type's platform meter and sent, and its outcome is an event addressed to the application for the
// mail's client, with the framework's member names. A second item with the id or the key is a
// duplicate that answers the first message's id.
func TestMail_IngestSendAndOutcomes(t *testing.T) {
	f := newFixture(t)
	it := item("0MSG0000000001", "zoe@example.com", "Invoice 1")
	it.Cc = []MailAddress{{Address: "Ann@Example.com"}}
	it.IdempotencyKey = "invoice-1"
	res := f.ingest(t, it)
	require.Equal(t, []MailResult{{ID: it.ID, Status: "SUCCESS", Code: CodeAccepted}}, res)

	again := it
	again.ID = "0MSG0000000002"
	res = f.ingest(t, it, again)
	assert.Equal(t, MailResult{ID: it.ID, Status: "SUCCESS", Code: CodeDuplicate}, res[0], "the same id")
	assert.Equal(t, MailResult{ID: it.ID, Status: "SUCCESS", Code: CodeDuplicate}, res[1], "the same key answers the first id")

	f.pass(t)
	ds := f.deliveries(t, it.ID)
	require.Len(t, ds, 2)
	for _, d := range ds {
		assert.Equal(t, "SENT", d.Status)
	}
	require.Len(t, f.fake.sent, 2)
	m := f.fake.sent[0]
	assert.Equal(t, "mailtest@mail.example.com", m.From.Address)
	assert.Equal(t, []provider.Address{{Address: "zoe@example.com", Name: "Zoe"}}, m.To)
	assert.Equal(t, []provider.Address{{Address: "Ann@Example.com"}}, m.Cc)
	assert.Contains(t, m.MessageIDHeader, "@mail.example.com>")

	evs := f.events(t, mail.DeliverySentType)
	require.Len(t, evs, 2)
	for _, e := range evs {
		require.NotNil(t, e.ClientID)
		assert.Equal(t, f.acme, *e.ClientID)
		require.NotNil(t, e.Audience)
		assert.Equal(t, "mailtest", *e.Audience)
		assert.Equal(t, it.ID, e.Data["messageId"])
		assert.Equal(t, typeCode, e.Data["type"])
		assert.Equal(t, "invoice:"+it.ID, e.Data["reference"])
		assert.Equal(t, "mailacme", e.Data["clientCode"])
	}
	var counted int64
	require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT COALESCE(sum(c.quantity),0) FROM usage_counters c
		JOIN mail_types t ON t.meter_id = c.meter_id WHERE c.client_id = $1 AND c.window_kind = 'DAY' AND t.id = $2`, f.acme, f.typeID).Scan(&counted))
	assert.Equal(t, int64(2), counted, "each delivery counted once on the type's platform meter")

	// a delivered callback, then a permanent bounce: suppressed for the client
	r, err := f.sender.ApplyCallback(context.Background(), provider.Callback{Provider: "fake", ProviderMessageID: "pm-x", Kind: provider.CallbackDelivered})
	require.NoError(t, err)
	assert.Equal(t, mail.CallbackUnknown, r)
	var zoeID string
	require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT id FROM mail_deliveries WHERE recipient = 'zoe@example.com'`).Scan(&zoeID))
	r, err = f.sender.ApplyCallback(context.Background(), provider.Callback{Provider: "fake", DeliveryID: zoeID, Kind: provider.CallbackDelivered})
	require.NoError(t, err)
	assert.Equal(t, mail.CallbackApplied, r)
	r, err = f.sender.ApplyCallback(context.Background(), provider.Callback{Provider: "fake", DeliveryID: zoeID, Kind: provider.CallbackDelivered})
	require.NoError(t, err)
	assert.Equal(t, mail.CallbackIgnored, r, "a callback delivered twice writes one outcome")
	r, err = f.sender.ApplyCallback(context.Background(), provider.Callback{Provider: "fake", ProviderMessageID: "pm-" + zoeID, Recipient: "ZOE@example.com", Kind: provider.CallbackBounced, Permanent: true})
	require.NoError(t, err)
	assert.Equal(t, mail.CallbackApplied, r)
	assert.Len(t, f.events(t, mail.DeliveryDeliveredType), 1)
	bounced := f.events(t, mail.DeliveryBouncedType)
	require.Len(t, bounced, 1)
	assert.Equal(t, true, bounced[0].Data["permanent"])

	// the next mail to the bounced address is suppressed; the same content again is a repeat
	f.ingest(t, item("0MSG0000000003", "zoe@example.com", "Invoice 3"))
	f.ingest(t, item("0MSG0000000004", "ann@example.com", "Invoice 4"))
	f.pass(t)
	assert.Equal(t, "SUPPRESSED", *f.deliveries(t, "0MSG0000000003")[0].Reason)
	dropped := f.events(t, mail.DeliveryDroppedType)
	require.Len(t, dropped, 1)
	assert.Equal(t, "SUPPRESSED", dropped[0].Data["reason"])
	assert.Equal(t, "SENT", f.deliveries(t, "0MSG0000000004")[0].Status, "a different recipient is not a repeat")

	rep := item("0MSG0000000005", "ann@example.com", "Invoice 4")
	f.ingest(t, rep)
	f.pass(t)
	assert.Equal(t, "REPEAT", *f.deliveries(t, rep.ID)[0].Reason)
}

func TestMail_IngestRefusals(t *testing.T) {
	f := newFixture(t)
	bad := item("0MSG0000000010", "not an address", "x")
	noType := item("0MSG0000000011", "zoe@example.com", "x")
	noType.Type = "mailtest:billing:invoice:missing"
	other := item("0MSG0000000012", "zoe@example.com", "x")
	other.Type = otherType
	noClient := item("0MSG0000000013", "zoe@example.com", "x")
	noClient.ClientCode = "nosuchclient"
	noSender := item("0MSG0000000014", "zoe@example.com", "x")
	noSender.Sender = "billing"
	res := f.ingest(t, bad, noType, other, noClient, noSender)
	want := []struct{ status, code string }{
		{"BAD_REQUEST", CodeInvalidItem},
		{"BAD_REQUEST", CodeTypeNotFound},
		{"FORBIDDEN", CodeTypeNotOwned},
		{"BAD_REQUEST", CodeClientNotFound},
		{"BAD_REQUEST", CodeSenderNotFound},
	}
	for i, w := range want {
		assert.Equal(t, w.status, res[i].Status, "item %d", i)
		assert.Equal(t, w.code, res[i].Code, "item %d", i)
		assert.True(t, strings.HasPrefix(res[i].Error, w.code), "item %d", i)
	}
	var n int
	require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT count(*) FROM mail_messages`).Scan(&n))
	assert.Zero(t, n)

	_, err := f.s.ingest(service("platform:messaging:batch:usage-write"), &apicommon.In[MailBatchRequest]{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))

	// paused at ingest: 429 with Retry-After, nothing written
	_, err = usecaseop.Run(opCtx(), f.s.UoW, mailops.UpdateSettings(f.s.Repo), mailops.UpdateSettingsCommand{ApplicationID: f.app, ApplicationCode: "mailtest", IngestPaused: true}, testpg.TestEC())
	require.NoError(t, err)
	_, err = f.s.ingest(f.svc(), &apicommon.In[MailBatchRequest]{Body: MailBatchRequest{Items: []MailItem{item("0MSG0000000015", "zoe@example.com", "x")}}})
	var rl *rateLimited
	require.ErrorAs(t, err, &rl)
	assert.Equal(t, "MAIL_INGEST_PAUSED", rl.Code)
	assert.Equal(t, "5", rl.GetHeaders().Get("Retry-After"))
}

// Limits, pauses, expiry and provider failures.
func TestMail_Controls(t *testing.T) {
	f := newFixture(t)
	ctx := opCtx()
	one := int64(1)
	_, err := f.s.setLimit(ctx, &apicommon.In[SetMailLimitRequest]{Body: SetMailLimitRequest{Level: "TYPE", ClientID: "mailacme", TypeCode: typeCode, PerHour: &one, Action: "DROP"}})
	require.NoError(t, err, "%+v", err)
	f.ingest(t, item("0MSG0000000020", "a@example.com", "A"), item("0MSG0000000021", "b@example.com", "B"))
	f.pass(t)
	assert.Equal(t, "SENT", f.deliveries(t, "0MSG0000000020")[0].Status)
	assert.Equal(t, "LIMITED", *f.deliveries(t, "0MSG0000000021")[0].Reason)

	// HOLD: held until the hour ends
	_, err = f.s.setLimit(ctx, &apicommon.In[SetMailLimitRequest]{Body: SetMailLimitRequest{Level: "TYPE", ClientID: "mailacme", TypeCode: typeCode, PerHour: &one, Action: "HOLD"}})
	require.NoError(t, err)
	f.ingest(t, item("0MSG0000000022", "c@example.com", "C"))
	f.pass(t)
	d := f.deliveries(t, "0MSG0000000022")[0]
	assert.Equal(t, "HELD", d.Status)
	assert.Equal(t, "LIMITED", *d.LastError)
	lims, err := f.s.listLimits(ctx, &listLimitsInput{ClientID: "mailacme"})
	require.NoError(t, err)
	require.Len(t, lims.Body.Limits, 1, "the second set replaced the first")
	_, err = f.s.removeLimit(ctx, &idInput{ID: lims.Body.Limits[0].ID})
	require.NoError(t, err)

	// a type paused for the client: held; the application receives type:paused; a resume releases
	out, err := f.s.pause(ctx, &apicommon.In[PauseMailRequest]{Body: PauseMailRequest{TypeCode: typeCode, ClientID: "mailacme"}})
	require.NoError(t, err)
	f.ingest(t, item("0MSG0000000023", "d@example.com", "D"))
	f.pass(t)
	assert.Equal(t, "HELD", f.deliveries(t, "0MSG0000000023")[0].Status)
	paused := f.events(t, mail.TypePausedType)
	require.Len(t, paused, 1)
	assert.Equal(t, "mailtest", *paused[0].Audience)
	assert.Equal(t, map[string]any{"type": typeCode, "clientCode": "mailacme"}, paused[0].Data)
	_, err = f.s.resume(ctx, &idInput{ID: out.Body.ID})
	require.NoError(t, err)
	f.pass(t)
	assert.Equal(t, "SENT", f.deliveries(t, "0MSG0000000023")[0].Status)
	assert.Equal(t, "SENT", f.deliveries(t, "0MSG0000000022")[0].Status, "the limit removed: the held delivery is due again in its time")
	assert.Len(t, f.events(t, mail.TypeResumedType), 1)

	// expired
	exp := item("0MSG0000000024", "e@example.com", "E")
	exp.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	f.ingest(t, exp)
	f.pass(t)
	assert.Equal(t, "EXPIRED", *f.deliveries(t, exp.ID)[0].Reason)

	// a transient failure waits with a backoff; a refusal bounces and suppresses
	f.fake.fail = func(m provider.Message) error {
		if m.Recipient == "f@example.com" {
			return &provider.SendError{Kind: provider.Transient, Code: "FAKE_DOWN"}
		}
		return &provider.SendError{Kind: provider.Refused, Code: "FAKE_REFUSED"}
	}
	f.ingest(t, item("0MSG0000000025", "f@example.com", "F"), item("0MSG0000000026", "g@example.com", "G"))
	f.pass(t)
	d = f.deliveries(t, "0MSG0000000025")[0]
	assert.Equal(t, "PENDING", d.Status)
	assert.Equal(t, "SEND_FAILED FAKE_DOWN", *d.LastError)
	assert.Equal(t, "BOUNCED", f.deliveries(t, "0MSG0000000026")[0].Status)
	sup, err := f.s.listSuppressions(ctx, &listSuppressionsInput{Address: "G@example.com"})
	require.NoError(t, err)
	require.Len(t, sup.Body.Suppressions, 1)
	_, err = f.s.removeSuppression(ctx, &idInput{ID: sup.Body.Suppressions[0].ID})
	require.NoError(t, err)

	// the operator's reads and writes need the permission and a person
	_, err = f.s.listLimits(service(), &listLimitsInput{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	_, err = f.s.pause(service("platform:admin:mail:manage"), &apicommon.In[PauseMailRequest]{Body: PauseMailRequest{ApplicationCode: "mailtest"}})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
}

// The sandbox: a non-production environment delivers only to the allowed addresses; another copy
// goes to the catch-all and the delivery is dropped SANDBOXED.
func TestMail_Sandbox(t *testing.T) {
	f := newFixture(t)
	f.sender.Config.NonProduction = true
	f.sender.Config.SandboxAllow = []string{"@allowed.example.com"}
	f.sender.Config.SandboxCatchall = "catchall@example.com"
	f.ingest(t, item("0MSG0000000030", "x@allowed.example.com", "X"), item("0MSG0000000031", "y@example.com", "Y"))
	f.pass(t)
	assert.Equal(t, "SENT", f.deliveries(t, "0MSG0000000030")[0].Status)
	assert.Equal(t, "SANDBOXED", *f.deliveries(t, "0MSG0000000031")[0].Reason)
	require.Len(t, f.fake.sent, 2)
	recipients := []string{f.fake.sent[0].Recipient, f.fake.sent[1].Recipient}
	assert.ElementsMatch(t, []string{"x@allowed.example.com", "catchall@example.com"}, recipients)
}
