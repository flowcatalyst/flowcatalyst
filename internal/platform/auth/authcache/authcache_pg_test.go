//go:build integration

package authcache

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func TestListenInvalidatesAcrossPostgresNotify(t *testing.T) {
	pool := testpg.Pool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := New(time.Minute, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, pool)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case <-c.Listening():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for authcache LISTEN")
	}

	c.SetAuthority(&Authority{PrincipalID: "prn_notify_1", Active: true, Roles: []string{"app:editor"}})
	c.SetAuthority(&Authority{PrincipalID: "prn_notify_2", Active: true, Roles: []string{"app:viewer"}})
	c.SetRole("app:editor", []string{"app:doc:edit"}, true)
	c.SetToken(&TokenRecord{
		TokenHash:   "tok_hash_1",
		PrincipalID: "prn_notify_1",
		TokenFamily: "fam_notify_1",
		CreatedAt:   time.Now().UTC(),
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
	})

	// Transactional NotifyRole must not fire before commit, and must evict after commit.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, NotifyRole(ctx, tx, "app:editor"))
	// Still cached before commit.
	_, ok := c.GetAuthority("prn_notify_1")
	require.True(t, ok)
	require.NoError(t, tx.Commit(ctx))

	require.Eventually(t, func() bool {
		_, ok := c.GetAuthority("prn_notify_1")
		_, _, roleHit := c.GetRole("app:editor")
		return !ok && !roleHit
	}, 3*time.Second, 20*time.Millisecond)

	// Unrelated principal stays warm.
	_, ok = c.GetAuthority("prn_notify_2")
	require.True(t, ok)

	// NotifyFamily evicts the token.
	require.NoError(t, NotifyFamily(ctx, pool, "fam_notify_1"))
	require.Eventually(t, func() bool {
		_, ok := c.GetToken("tok_hash_1")
		return !ok
	}, 3*time.Second, 20*time.Millisecond)
}
