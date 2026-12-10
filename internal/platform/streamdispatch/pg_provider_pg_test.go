//go:build integration

package streamdispatch

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// The STREAM fan-out matches the subscriptions the durable fan-out does
// (owner's ruling 2026-12-10): ACTIVE and PAUSED, and one on a PAUSED
// connection; not a DISABLED one, nor one on a DISABLED connection. The
// held set (scheduler.HoldCache) then says which of them materialize.
func TestLoadMatchingSubscriptions_Statuses(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO msg_connections (id, code, name, service_account_id, status) VALUES
		('conn_sd_st_pau', 'sd-st-conn-paused', 'P', 'sa_sdst00000001', 'PAUSED'),
		('conn_sd_st_dis', 'sd-st-conn-disabled', 'D', 'sa_sdst00000001', 'DISABLED')`)
	for _, s := range []struct{ id, status, conn string }{
		{"sub_sd_st_act", "ACTIVE", ""},
		{"sub_sd_st_pau", "PAUSED", ""},
		{"sub_sd_st_dis", "DISABLED", ""},
		{"sub_sd_st_cpa", "ACTIVE", "conn_sd_st_pau"},
		{"sub_sd_st_cdi", "ACTIVE", "conn_sd_st_dis"},
	} {
		var conn *string
		if s.conn != "" {
			conn = &s.conn
		}
		exec(`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, connection_id)
			 VALUES ($1, $1, $1, 'https://sub.stream.test/hook', $2, 'IMMEDIATE', 'UI', $3)`, s.id, s.status, conn)
	}

	subs, err := loadMatchingSubscriptions(ctx, pool)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, s := range subs {
		got[s.ID] = true
	}
	for id, want := range map[string]bool{
		"sub_sd_st_act": true, "sub_sd_st_pau": true, "sub_sd_st_cpa": true,
		"sub_sd_st_dis": false, "sub_sd_st_cdi": false,
	} {
		assert.Equal(t, want, got[id], id)
	}
}
