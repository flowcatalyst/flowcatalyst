//go:build integration

package api

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// fixture: two applications (usagealpha with two meters, usagebeta with one), three clients:
// usageacme served by both, usageglobex served by beta only, usageinitech served by alpha but
// disabled.
type fixture struct {
	s          *State
	alpha      string
	beta       string
	acme       string
	globex     string
	initech    string
	shipped    *meter.Meter
	bytes      *meter.Meter
	betaMeter  *meter.Meter
	now        time.Time
	clientRepo *client.Repository
	pool       *pgxpool.Pool
}

func ensureApplication(t *testing.T, pool *pgxpool.Pool, code string) string {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO app_applications (id, code, name) VALUES ($1, $2, $2) ON CONFLICT (code) DO NOTHING`,
		tsid.Generate(tsid.Application), code)
	require.NoError(t, err)
	var id string
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM app_applications WHERE code = $1`, code).Scan(&id))
	return id
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureOn(t, testpg.Pool(t))
}

// newFixtureOn builds the fixture on pool (the shared test database, or a scratch one for a test
// that closes periods).
func newFixtureOn(t *testing.T, pool *pgxpool.Pool) *fixture {
	t.Helper()
	ctx := context.Background()
	uow := usecasepgx.New(pool, platformsink.New())
	f := &fixture{now: time.Now().UTC().Truncate(time.Millisecond), pool: pool}
	f.alpha = ensureApplication(t, pool, "usagealpha")
	f.beta = ensureApplication(t, pool, "usagebeta")
	for _, c := range [][2]string{{"clt_usageacme01", "usageacme"}, {"clt_usageglobex", "usageglobex"}, {"clt_usageinitec", "usageinitech"}} {
		_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier) VALUES ($1, $2, $2) ON CONFLICT DO NOTHING`, c[0], c[1])
		require.NoError(t, err)
	}
	f.acme, f.globex, f.initech = "clt_usageacme01", "clt_usageglobex", "clt_usageinitec"
	for _, ac := range [][2]string{{f.alpha, f.acme}, {f.beta, f.acme}, {f.beta, f.globex}, {f.alpha, f.initech}} {
		_, err := pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES ($1, $2, $3, TRUE)
			ON CONFLICT (application_id, client_id) DO UPDATE SET enabled = TRUE`, "acc_"+tsid.GenerateUntyped()[:13], ac[0], ac[1])
		require.NoError(t, err)
	}
	_, err := pool.Exec(ctx, `UPDATE app_client_configs SET enabled = FALSE WHERE application_id = $1 AND client_id = $2`, f.alpha, f.initech)
	require.NoError(t, err)
	for _, q := range []string{
		`DELETE FROM usage_entries WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
		`DELETE FROM usage_counters WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
		`DELETE FROM usage_quotas WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
		`DELETE FROM usage_adjustments WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	meters := meter.NewRepository(pool)
	for app, list := range map[string][]meterops.SyncMeterInput{
		"usagealpha": {
			{Code: "usagealpha:fulfilment:shipment:dispatched", Name: "Shipments", Unit: "count"},
			{Code: "usagealpha:storage:object:bytes-written", Name: "Bytes", Unit: "bytes"},
		},
		"usagebeta": {{Code: "usagebeta:docs:document:rendered", Name: "Documents", Unit: "pages"}},
	} {
		id := f.alpha
		if app == "usagebeta" {
			id = f.beta
		}
		_, err := usecaseop.Run(ctx, uow, meterops.SyncMeters(meters), meterops.SyncMetersCommand{ApplicationID: id, ApplicationCode: app, Meters: list}, testpg.TestEC())
		require.NoError(t, err)
	}
	f.shipped, _ = meters.FindByCode(ctx, "usagealpha:fulfilment:shipment:dispatched")
	f.bytes, _ = meters.FindByCode(ctx, "usagealpha:storage:object:bytes-written")
	f.betaMeter, _ = meters.FindByCode(ctx, "usagebeta:docs:document:rendered")
	f.clientRepo = client.NewRepository(pool)
	f.s = &State{
		Apps: application.NewRepository(pool), ClientConfigs: application.NewClientConfigRepo(pool),
		Clients: f.clientRepo, Meters: meters, Ledger: usage.NewLedger(pool, 3), UoW: uow,
		Quotas: usage.NewQuotaRepository(pool), Statements: usage.NewStatements(pool), Adjustments: usage.NewAdjustments(pool),
		Config: usage.Config{GraceDays: 3}.WithDefaults(), Now: func() time.Time { return f.now },
	}
	return f
}

// serviceAccount is an application's service account: anchor scope (it reaches every client),
// bound to the applications given, with perms.
func serviceAccount(apps []string, perms ...string) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID: "prn_usagesvc", Scope: auth.ScopeAnchor, Applications: apps,
		Permissions: perms, PrincipalType: auth.PrincipalTypeService,
	}
}

func ctxOf(ac *auth.AuthContext) context.Context { return auth.WithContext(context.Background(), ac) }

// operator is a person with anchor scope and perms.
func operator(perms ...string) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID: "prn_usageop", Scope: auth.ScopeAnchor, AllApplications: true,
		Permissions: perms, PrincipalType: auth.PrincipalTypeUser,
	}
}
