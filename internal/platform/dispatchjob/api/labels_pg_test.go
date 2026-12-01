//go:build integration

package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// TestReads_NameJobsAtReadTime pins the hydration of the list, by-event and
// get responses' descriptor: the raising subscription's name, else the
// descriptor catalogue's name for the code, else the descriptor stored on the
// job; with none of these the descriptor is absent (the code is beside it).
func TestReads_NameJobsAtReadTime(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	app := "hyd" + sfx
	subID := "sub_hyd" + sfx[:8]
	eventID := "evh" + sfx[:8] + "01"
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source)
		 VALUES ($1, $2, 'Notify Value of orders', 'https://sub.hydrate.test/hook', 'ACTIVE', 'IMMEDIATE', 'UI')`,
		subID, "hyd-"+sfx)
	require.NoError(t, err)
	catalogued := app + ":billing:invoice:export"
	now := time.Now().UTC()
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_dispatch_job_descriptors (id, code, application_code, name, created_at, updated_at)
		 VALUES ($1, $2, $3, 'Export invoice', $4, $4)`,
		tsid.Generate(tsid.DispatchJobDescriptor), catalogued, app, now)
	require.NoError(t, err)

	base := now.Add(-time.Minute)
	seed := func(n int, code string, sub, descriptor *string) string {
		id := "djhy" + sfx[:8] + string(rune('0'+n))
		at := base.Add(time.Duration(n) * time.Second)
		_, err := pool.Exec(ctx, `INSERT INTO msg_dispatch_jobs (id, code, target_url, status, subscription_id, event_id, descriptor, attempt_count, created_at, updated_at)
			VALUES ($1, $2, 'http://example.invalid/hook', 'COMPLETED', $3, $4, $5, 1, $6, $6)`, id, code, sub, eventID, descriptor, at)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO msg_dispatch_jobs_read
			(id, code, target_url, subscription_id, event_id, descriptor, application, kind, protocol, mode, status, max_retries, attempt_count, created_at, updated_at)
			VALUES ($1, $2, 'http://example.invalid/hook', $3, $4, $5, $6, 'EVENT', 'HTTP_WEBHOOK', 'IMMEDIATE', 'COMPLETED', 3, 1, $7, $7)`,
			id, code, sub, eventID, descriptor, app, at)
		require.NoError(t, err)
		return id
	}
	stored := "Stored words"
	bySub := seed(1, app+":sales:order:placed", &subID, &stored)
	byCatalogue := seed(2, catalogued, nil, &stored)
	byStored := seed(3, app+":billing:invoice:void", nil, &stored)
	unnamed := seed(4, app+":billing:invoice:void", nil, nil)
	want := map[string]*string{
		bySub:       new("Notify Value of orders"),
		byCatalogue: new("Export invoice"),
		byStored:    new("Stored words"),
		unnamed:     nil,
	}

	s := &State{
		Repo: dispatchjob.NewRepository(pool), Apps: application.NewRepository(pool),
		Labels: dispatchjobdescriptor.Labeler{
			Subscriptions: subscription.NewRepository(pool), Descriptors: dispatchjobdescriptor.NewRepository(pool),
		},
	}
	actx := testpg.WithAuth(ctx, &auth.AuthContext{
		PrincipalID: "prn_hydrate", Scope: auth.ScopeAnchor, AllApplications: true,
		Permissions: []string{viewPerm},
	})

	t.Run("list", func(t *testing.T) {
		out, err := s.list(actx, &listInput{Applications: app})
		require.NoError(t, err)
		got := map[string]*string{}
		for _, j := range out.Body {
			got[j.ID] = j.Descriptor
		}
		assert.Equal(t, want, got)
	})
	t.Run("by event", func(t *testing.T) {
		out, err := s.byEvent(actx, &byEventInput{EventID: eventID})
		require.NoError(t, err)
		got := map[string]*string{}
		for _, j := range out.Body {
			got[j.ID] = j.Descriptor
		}
		assert.Equal(t, want, got)
	})
	t.Run("get", func(t *testing.T) {
		for id, name := range want {
			out, err := s.getByID(actx, &apicommon.IDInput{ID: id})
			require.NoError(t, err)
			assert.Equal(t, name, out.Body.Descriptor, id)
		}
	})
}
