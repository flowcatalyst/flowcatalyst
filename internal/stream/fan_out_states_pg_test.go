//go:build integration

package stream

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Which subscriptions' events make jobs (owner's ruling 2026-12-10): ACTIVE
// and PAUSED ones do (the scheduler holds the PAUSED one's), and so does one
// on a PAUSED connection; a DISABLED one does not, nor one on a DISABLED
// connection. The replay worker loads one subscription by the same rule.
func TestFanOut_StatusesDecideWhichSubscriptionsMakeJobs(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO msg_connections (id, code, name, service_account_id, status) VALUES
		('conn_fo_st_pau', 'fo-st-conn-paused', 'P', 'sa_fost00000001', 'PAUSED'),
		('conn_fo_st_dis', 'fo-st-conn-disabled', 'D', 'sa_fost00000001', 'DISABLED')`)
	for _, s := range []struct{ id, status, conn string }{
		{"sub_fo_st_act", "ACTIVE", ""},
		{"sub_fo_st_pau", "PAUSED", ""},
		{"sub_fo_st_dis", "DISABLED", ""},
		{"sub_fo_st_cpa", "ACTIVE", "conn_fo_st_pau"},
		{"sub_fo_st_cdi", "ACTIVE", "conn_fo_st_dis"},
	} {
		var conn *string
		if s.conn != "" {
			conn = &s.conn
		}
		exec(`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, connection_id)
			 VALUES ($1, $1, $1, 'https://sub.fanout.test/hook', $2, 'IMMEDIATE', 'UI', $3)`, s.id, s.status, conn)
		exec(`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, 'fanout:states:evt')`, s.id)
	}
	insertUnfannedEvent(t, pool, "evt_fo_st_01", "fanout:states:evt")

	_, err := NewFanOut(pool).step(ctx, 10)
	require.NoError(t, err)

	rows, err := pool.Query(ctx, `SELECT subscription_id FROM msg_dispatch_jobs WHERE event_id = 'evt_fo_st_01'`)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		got = append(got, id)
	}
	require.NoError(t, rows.Err())
	assert.ElementsMatch(t, []string{"sub_fo_st_act", "sub_fo_st_pau", "sub_fo_st_cpa"}, got)

	for id, makes := range map[string]bool{
		"sub_fo_st_act": true, "sub_fo_st_pau": true, "sub_fo_st_cpa": true,
		"sub_fo_st_dis": false, "sub_fo_st_cdi": false,
	} {
		sub, err := loadMatchingSubscription(ctx, pool, id)
		require.NoError(t, err)
		assert.Equal(t, makes, sub != nil, id)
	}
}
