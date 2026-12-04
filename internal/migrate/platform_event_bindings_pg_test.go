//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 139 (docs/client-lifecycle-spec.md section 4.5): an application's
// bindings to the platform's own events that are not allowed are moved to the
// archive under the reason an operator reads; the allowed codes, the
// application's own events, a console subscription and a subscription of the
// platform's own application keep theirs. Running it again moves nothing more,
// and Down puts the bindings back.
func TestMigration139_MovesAnApplicationsPlatformBindingsToTheArchive(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig139")

	sub := func(id, appCode, source string, patterns ...string) {
		var code any
		if appCode != "" {
			code = appCode
		}
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, application_code)
			 VALUES ($1, $1, $1, 'https://mig139.test/hook', 'ACTIVE', 'NEXT_ON_ERROR', $2, $3)`, id, source, code)
		require.NoError(t, err)
		for _, p := range patterns {
			_, err = pool.Exec(ctx,
				`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, $2)`, id, p)
			require.NoError(t, err)
		}
	}
	sub("sub_m139_app", "orders", "API",
		"platform:admin:client:*", "platform:admin:user:created", "platform:lifecycle:client:changed",
		"platform:iam:field-worker:suspended", "orders:sales:order:created")
	sub("sub_m139_fn", "orders", "FUNCTION", "platform:iam:*:*")
	sub("sub_m139_console", "", "UI", "platform:admin:client:*")
	sub("sub_m139_platform", "platform", "API", "platform:admin:client:*")

	bindings := func(id string) []string {
		rows, err := pool.Query(ctx,
			`SELECT event_type_code FROM msg_subscription_event_types WHERE subscription_id = $1 ORDER BY event_type_code`, id)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var c string
			require.NoError(t, rows.Scan(&c))
			out = append(out, c)
		}
		require.NoError(t, rows.Err())
		return out
	}
	archived := func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_subscription_event_types_archive
			WHERE archived_reason = '139_platform_event_type_not_subscribable'
			  AND subscription_id IN ('sub_m139_app', 'sub_m139_fn', 'sub_m139_console', 'sub_m139_platform')`).Scan(&n))
		return n
	}

	up := upSection(t, "139_platform_event_bindings.sql")
	for range 2 {
		_, err := pool.Exec(ctx, up)
		require.NoError(t, err)
	}

	assert.Equal(t, []string{
		"orders:sales:order:created", "platform:iam:field-worker:suspended",
		"platform:lifecycle:client:changed",
	}, bindings("sub_m139_app"), "the allowed codes and its own events stay")
	assert.Empty(t, bindings("sub_m139_fn"), "a function's wildcard over the platform's events goes")
	assert.Equal(t, []string{"platform:admin:client:*"}, bindings("sub_m139_console"), "a console subscription is not touched")
	assert.Equal(t, []string{"platform:admin:client:*"}, bindings("sub_m139_platform"), "nor the platform's own")
	assert.Equal(t, 3, archived(), "the three removed bindings are the report, once")

	_, err := pool.Exec(ctx, downSection(t, "139_platform_event_bindings.sql"))
	require.NoError(t, err)
	assert.Len(t, bindings("sub_m139_app"), 5, "Down puts them back")
	assert.Equal(t, []string{"platform:iam:*:*"}, bindings("sub_m139_fn"))
	assert.Zero(t, archived())
}
