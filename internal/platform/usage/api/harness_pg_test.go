//go:build integration

package api

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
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
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	f := &fixture{now: time.Now().UTC().Truncate(time.Millisecond)}
	f.alpha = testpg.EnsureApplication(t, "usagealpha")
	f.beta = testpg.EnsureApplication(t, "usagebeta")
	for _, c := range [][2]string{{"clt_usageacme01", "usageacme"}, {"clt_usageglobex", "usageglobex"}, {"clt_usageinitec", "usageinitech"}} {
		_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier) VALUES ($1, $2, $2) ON CONFLICT DO NOTHING`, c[0], c[1])
		require.NoError(t, err)
	}
	f.acme, f.globex, f.initech = "clt_usageacme01", "clt_usageglobex", "clt_usageinitec"
	testpg.EnableApplicationForClient(t, f.alpha, f.acme)
	testpg.EnableApplicationForClient(t, f.beta, f.acme)
	testpg.EnableApplicationForClient(t, f.beta, f.globex)
	testpg.EnableApplicationForClient(t, f.alpha, f.initech)
	_, err := pool.Exec(ctx, `UPDATE app_client_configs SET enabled = FALSE WHERE application_id = $1 AND client_id = $2`, f.alpha, f.initech)
	require.NoError(t, err)
	for _, q := range []string{
		`DELETE FROM usage_entries WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
		`DELETE FROM usage_counters WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
		`DELETE FROM usage_quotas WHERE client_id IN ('clt_usageacme01', 'clt_usageglobex', 'clt_usageinitec')`,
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
		Quotas: usage.NewQuotaRepository(pool),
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
