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

// The platform's own events reach an application's subscription only addressed
// to it, the field revocations included (decision D11; docs/client-lifecycle-spec.md
// section 4.5). A subscription with no application code (the console's) and one
// of the platform's own application still receive every platform event that is
// not addressed (a revocation's record). Bindings that predate migration 139, and
// a wildcard over the application segment, are held back by the fan-out itself.
//
// Mutant: drop the platformevents.ApplicationMayReceive check from buildJobs;
// the application's subscriptions then receive the client's suspension.
func TestFanOut_PlatformEventsReachAnApplicationOnlyAsAllowed(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()

	sub := func(id, appCode string, patterns ...string) {
		var code any
		if appCode != "" {
			code = appCode
		}
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, application_code)
			 VALUES ($1, $1, $1, 'https://sub.fanout.test/hook', 'ACTIVE', 'NEXT_ON_ERROR', 'API', $2)`,
			id, code)
		require.NoError(t, err)
		for _, p := range patterns {
			_, err = pool.Exec(ctx,
				`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, $2)`, id, p)
			require.NoError(t, err)
		}
	}
	sub("sub_pev_app", "pev-app", "platform:admin:client:*", "platform:iam:field-worker:suspended",
		"platform:lifecycle:client:changed")
	sub("sub_pev_wild", "pev-app", "*:*:*:*")
	sub("sub_pev_oth", "pev-other", "platform:iam:field-worker:suspended")
	sub("sub_pev_console", "", "platform:admin:client:*", "platform:iam:field-worker:suspended")
	sub("sub_pev_platform", "platform", "platform:admin:client:*", "platform:iam:field-worker:suspended")

	event := func(id, typ, audience string) {
		var aud any
		if audience != "" {
			aud = audience
		}
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_events (id, type, source, time, audience_application_code)
			 VALUES ($1, $2, 'platform:admin', NOW(), $3)`, id, typ, aud)
		require.NoError(t, err)
	}
	event("evt_pev_susp", "platform:admin:client:suspended", "")
	// A field revocation (decision D11): the record, unaddressed, and one copy
	// addressed to each application the worker is granted (here pev-app only).
	event("evt_pev_revk", "platform:iam:field-worker:suspended", "")
	event("evt_pev_rvka", "platform:iam:field-worker:suspended", "pev-app")
	event("evt_pev_chng", "platform:lifecycle:client:changed", "pev-app")

	_, err := NewFanOut(pool).step(ctx, 1000)
	require.NoError(t, err)

	reached := func(eventID string) []string {
		rows, err := pool.Query(ctx,
			`SELECT subscription_id FROM msg_dispatch_jobs WHERE event_id = $1 ORDER BY subscription_id`, eventID)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}

	assert.Equal(t, []string{"sub_pev_console", "sub_pev_platform"}, reached("evt_pev_susp"),
		"a client's suspension reaches the console's and the platform's subscriptions, no application's")
	assert.Equal(t, []string{"sub_pev_console", "sub_pev_platform"}, reached("evt_pev_revk"),
		"a field revocation's record reaches the console's and the platform's subscriptions, no application's")
	assert.Equal(t, []string{"sub_pev_app", "sub_pev_wild"}, reached("evt_pev_rvka"),
		"the copy addressed to the application reaches its subscriptions only: not another application's "+
			"that binds the type, not the console's")
	assert.Equal(t, []string{"sub_pev_app", "sub_pev_wild"}, reached("evt_pev_chng"),
		"the announcement addressed to the application reaches its subscriptions")
}
