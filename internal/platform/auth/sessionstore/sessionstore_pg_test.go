//go:build integration

package sessionstore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func newPrincipal(t *testing.T) string {
	t.Helper()
	id := ids.NewPrincipalID()
	_, err := testpg.Pool(t).Exec(context.Background(),
		`INSERT INTO iam_principals (id, type, scope, name, active, email, email_domain, idp_type)
		 VALUES ($1, 'USER', 'ANCHOR', 'S', TRUE, $2, 'ss.example.com', 'INTERNAL')`, id, string(id)+"@ss.example.com")
	require.NoError(t, err)
	return string(id)
}

func TestCreateLookupEnd(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	s := New(pool)
	pid := newPrincipal(t)

	handle, err := s.Create(ctx, pid, time.Hour, true)
	require.NoError(t, err)
	require.True(t, IsHandle(handle))

	// stored under the hash; the handle is in no column
	var hash string
	require.NoError(t, pool.QueryRow(ctx, `SELECT handle_hash FROM iam_sessions WHERE principal_id = $1`, pid).Scan(&hash))
	require.Equal(t, Hash(handle), hash)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM iam_sessions s WHERE s::text LIKE '%'||$1||'%'`, handle).Scan(&n))
	require.Zero(t, n)

	got, err := s.Lookup(ctx, handle)
	require.NoError(t, err)
	require.Equal(t, pid, got.PrincipalID)
	require.True(t, got.HostCookie)
	require.WithinDuration(t, time.Now(), got.CreatedAt, time.Minute)
	require.WithinDuration(t, got.CreatedAt.Add(time.Hour), got.ExpiresAt, time.Second)

	// storing the handle itself would make this lookup succeed; it must not
	_, err = s.Lookup(ctx, hash)
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, s.End(ctx, handle))
	_, err = s.Lookup(ctx, handle)
	require.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, s.End(ctx, handle), "ending an unknown handle is a no-op")
}

func TestLookupRefusesExpired(t *testing.T) {
	ctx := context.Background()
	s := New(testpg.Pool(t))
	handle, err := s.Create(ctx, newPrincipal(t), -time.Second, false)
	require.NoError(t, err)
	_, err = s.Lookup(ctx, handle)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestEndAllForAndDeleteExpired(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	s := New(pool)
	a, b := newPrincipal(t), newPrincipal(t)

	live, err := s.Create(ctx, a, time.Hour, false)
	require.NoError(t, err)
	_, err = s.Create(ctx, a, -time.Minute, false)
	require.NoError(t, err)
	other, err := s.Create(ctx, b, time.Hour, false)
	require.NoError(t, err)

	// DeleteExpired removes only the expired row
	_, err = s.DeleteExpired(ctx)
	require.NoError(t, err)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM iam_sessions WHERE principal_id = $1`, a).Scan(&n))
	require.Equal(t, 1, n)
	_, err = s.Lookup(ctx, live)
	require.NoError(t, err)
	_, err = s.Lookup(ctx, other)
	require.NoError(t, err)

	removed, err := s.EndAllFor(ctx, a)
	require.NoError(t, err)
	require.EqualValues(t, 1, removed)
	_, err = s.Lookup(ctx, live)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Lookup(ctx, other)
	require.NoError(t, err, "another principal's session is unaffected")
}

// Principals are hard-deleted (PrincipalDelete), and their sessions go with them.
func TestPrincipalDeleteCascades(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	s := New(pool)
	pid := newPrincipal(t)
	handle, err := s.Create(ctx, pid, time.Hour, false)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `DELETE FROM iam_principals WHERE id = $1`, pid)
	require.NoError(t, err)
	_, err = s.Lookup(ctx, handle)
	require.ErrorIs(t, err, ErrNotFound)
}
