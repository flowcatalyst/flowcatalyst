//go:build integration

package dispatchjobdescriptor_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// countingSubs and countingDescs count the reads the labeller makes.
type countingSubs struct {
	inner *subscription.Repository
	calls atomic.Int32
}

func (c *countingSubs) NamesByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	c.calls.Add(1)
	return c.inner.NamesByIDs(ctx, ids)
}

type countingDescs struct {
	inner *dispatchjobdescriptor.Repository
	calls atomic.Int32
}

func (c *countingDescs) NamesByCodes(ctx context.Context, codes []string) (map[string]string, error) {
	c.calls.Add(1)
	return c.inner.NamesByCodes(ctx, codes)
}

// TestLabeler_Precedence pins how a dispatch job is named at read time, with
// real subscription and catalogue rows: a subscription-raised job shows its
// subscription's name (over any stored descriptor, and never the catalogue's
// name for its code); any other job the catalogue's name for its code (over a
// stored descriptor); otherwise the stored descriptor; otherwise nothing (the
// caller shows the code). One subscription read and one catalogue read serve
// the whole page.
func TestLabeler_Precedence(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	app := "lbl" + sfx

	subID := "sub_lbl" + sfx[:8]
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source)
		 VALUES ($1, $2, 'Notify Value of orders', 'https://sub.label.test/hook', 'ACTIVE', 'IMMEDIATE', 'UI')`,
		subID, "lbl-"+sfx)
	require.NoError(t, err)

	catalogued := app + ":billing:invoice:export"
	now := time.Now().UTC()
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_dispatch_job_descriptors (id, code, application_code, name, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Export invoice', $4, $4)`,
		tsid.Generate(tsid.DispatchJobDescriptor), catalogued, app, now)
	require.NoError(t, err)

	subs := &countingSubs{inner: subscription.NewRepository(pool)}
	descs := &countingDescs{inner: dispatchjobdescriptor.NewRepository(pool)}
	l := dispatchjobdescriptor.Labeler{Subscriptions: subs, Descriptors: descs}

	gone := "sub_gone" + sfx
	refs := []dispatchjobdescriptor.JobRef{
		// 1. subscription name wins over the stored descriptor...
		{SubscriptionID: &subID, Code: "orders:sales:order:placed", Descriptor: new("stale stored name")},
		// ...and over a catalogued name for the same code.
		{SubscriptionID: &subID, Code: catalogued},
		// A subscription that no longer exists: the stored descriptor (older
		// jobs carry the subscription's name there).
		{SubscriptionID: &gone, Code: catalogued, Descriptor: new("Old subscription name")},
		// A subscription that no longer exists and nothing stored: unnamed,
		// the catalogue is not consulted for subscription jobs.
		{SubscriptionID: &gone, Code: catalogued},
		// 2. a direct job: the catalogue's name for its code, over stored.
		{Code: catalogued, Descriptor: new("sender's own words")},
		{Code: catalogued},
		// 3. a direct job with an uncatalogued code: the stored descriptor.
		{Code: app + ":billing:invoice:void", Descriptor: new("Void invoice")},
		// 4. nothing known: "" (the caller falls back to the code).
		{Code: app + ":billing:invoice:void"},
		// An empty subscription id counts as none.
		{SubscriptionID: new(""), Code: catalogued},
	}
	got := l.Names(ctx, refs)
	assert.Equal(t, []string{
		"Notify Value of orders",
		"Notify Value of orders",
		"Old subscription name",
		"",
		"Export invoice",
		"Export invoice",
		"Void invoice",
		"",
		"Export invoice",
	}, got)
	assert.Equal(t, int32(1), subs.calls.Load(), "one batched subscription read for the page")
	assert.Equal(t, int32(1), descs.calls.Load(), "one batched catalogue read for the page")

	// Name is the one-job form.
	assert.Equal(t, "Export invoice", l.Name(ctx, dispatchjobdescriptor.JobRef{Code: catalogued}))

	// A page with no direct jobs never reads the catalogue (and vice versa).
	subs.calls.Store(0)
	descs.calls.Store(0)
	_ = l.Names(ctx, []dispatchjobdescriptor.JobRef{{SubscriptionID: &subID, Code: catalogued}})
	assert.Equal(t, int32(1), subs.calls.Load())
	assert.Equal(t, int32(0), descs.calls.Load())
	_ = l.Names(ctx, []dispatchjobdescriptor.JobRef{{Code: catalogued}})
	assert.Equal(t, int32(1), subs.calls.Load())
	assert.Equal(t, int32(1), descs.calls.Load())

	// The zero Labeler reads nothing: the stored descriptor or "".
	assert.Equal(t, []string{"stored", ""}, dispatchjobdescriptor.Labeler{}.Names(ctx, []dispatchjobdescriptor.JobRef{
		{SubscriptionID: &subID, Code: catalogued, Descriptor: new("stored")}, {Code: catalogued},
	}))
}

func TestRepository_NamesByCodes(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjobdescriptor.NewRepository(pool)
	app := "nbc" + strings.ToLower(tsid.GenerateUntyped())[5:]
	now := time.Now().UTC()
	for _, c := range [][2]string{{app + ":a:b:one", "One"}, {app + ":a:b:two", "Two"}} {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_job_descriptors (id, code, application_code, name, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $5)`, tsid.Generate(tsid.DispatchJobDescriptor), c[0], app, c[1], now)
		require.NoError(t, err)
	}
	got, err := repo.NamesByCodes(ctx, []string{app + ":a:b:one", app + ":a:b:two", app + ":a:b:none"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{app + ":a:b:one": "One", app + ":a:b:two": "Two"}, got)

	empty, err := repo.NamesByCodes(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	// The code is unique.
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_dispatch_job_descriptors (id, code, application_code, name, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Dup', $4, $4)`, tsid.Generate(tsid.DispatchJobDescriptor), app+":a:b:one", app, now)
	require.Error(t, err, "a second descriptor for one code is refused by the table")
}
