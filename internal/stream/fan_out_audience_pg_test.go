//go:build integration

package stream

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// An event addressed to one application (msg_events.audience_application_code,
// docs/client-lifecycle-spec.md section 4.3) is delivered only to that
// application's own subscriptions: not to another application's subscription to
// the same type, not to a console subscription (no application code), and not
// to a wildcard. An event without an audience still reaches all of them.
//
// Mutant: drop the matchesAudience check in buildJobs, or e.audience_application_code
// from the claim's RETURNING; the first assertion fails.
func TestFanOut_AddressedEventReachesOnlyItsApplication(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()

	sub := func(id, appCode, pattern string) {
		var code any
		if appCode != "" {
			code = appCode
		}
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, application_code)
			 VALUES ($1, $1, $1, 'https://sub.fanout.test/hook', 'ACTIVE', 'NEXT_ON_ERROR', 'API', $2)`,
			id, code)
		require.NoError(t, err)
		_, err = pool.Exec(ctx,
			`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, $2)`, id, pattern)
		require.NoError(t, err)
	}
	sub("sub_aud_own", "aud-own", "fanout:aud:client:changed")
	sub("sub_aud_other", "aud-other", "fanout:aud:client:changed")
	sub("sub_aud_wild", "aud-wild", "fanout:aud:*:*")
	sub("sub_aud_console", "", "fanout:aud:client:changed")

	_, err := pool.Exec(ctx,
		`INSERT INTO msg_events (id, type, source, time, message_group, audience_application_code)
		 VALUES ('evt_aud_1', 'fanout:aud:client:changed', 'test://fanout', NOW(), 'g:clt_1', 'aud-own')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_events (id, type, source, time)
		 VALUES ('evt_aud_2', 'fanout:aud:client:changed', 'test://fanout', NOW())`)
	require.NoError(t, err)

	_, err = NewFanOut(pool).step(ctx, 100)
	require.NoError(t, err)

	jobsOf := func(eventID string) map[string]string {
		rows, err := pool.Query(ctx,
			`SELECT subscription_id, COALESCE(message_group, '') FROM msg_dispatch_jobs WHERE event_id = $1`, eventID)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var sub, group string
			require.NoError(t, rows.Scan(&sub, &group))
			out[sub] = group
		}
		require.NoError(t, rows.Err())
		return out
	}

	addressed := jobsOf("evt_aud_1")
	require.Len(t, addressed, 1, "the addressed event reaches its own application's subscription only")
	assert.Contains(t, addressed, "sub_aud_own")
	assert.Contains(t, addressed["sub_aud_own"], "g:clt_1", "the job keeps the event's group, in the subscription's view")

	open := jobsOf("evt_aud_2")
	assert.Len(t, open, 4, "an event without an audience reaches every matching subscription, as before")
}
