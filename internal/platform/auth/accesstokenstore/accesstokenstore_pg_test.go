//go:build integration

package accesstokenstore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func newPrincipal(t *testing.T) string {
	t.Helper()
	id := ids.NewPrincipalID()
	_, err := testpg.Pool(t).Exec(context.Background(),
		`INSERT INTO iam_principals (id, type, scope, name, active, email, email_domain, idp_type)
		 VALUES ($1, 'USER', 'ANCHOR', 'AT', TRUE, $2, 'at.example.com', 'INTERNAL')`, id, string(id)+"@at.example.com")
	require.NoError(t, err)
	return string(id)
}

func TestCreateLookupRevokeAndFamilyCascade(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	cache := authcache.New(time.Minute, nil)
	s := NewWithCache(pool, cache)
	pid := newPrincipal(t)

	raw, meta, err := s.Create(ctx, CreateParams{
		PrincipalID:   pid,
		OAuthClientID: "fcdev-cli",
		TokenFamily:   "fam_test_1",
		ScopeMask:     []string{"platform:iam:user:read"},
		TTL:           time.Hour,
	})
	require.NoError(t, err)
	require.True(t, IsOpaqueToken(raw))
	require.Equal(t, Hash(raw), meta.TokenHash)

	// Stored under hash only; raw token is never persisted.
	var storedHash string
	require.NoError(t, pool.QueryRow(ctx, `SELECT token_hash FROM iam_access_tokens WHERE principal_id = $1`, pid).Scan(&storedHash))
	require.Equal(t, Hash(raw), storedHash)
	var rawCount int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM iam_access_tokens t WHERE t::text LIKE '%'||$1||'%'`, raw).Scan(&rawCount))
	require.Zero(t, rawCount)

	got, err := s.Lookup(ctx, raw)
	require.NoError(t, err)
	require.Equal(t, pid, got.PrincipalID)
	require.Equal(t, "fcdev-cli", got.OAuthClientID)
	require.Equal(t, "fam_test_1", got.TokenFamily)
	require.Equal(t, []string{"platform:iam:user:read"}, got.ScopeMask)

	// Hash itself must not validate as a raw token.
	_, err = s.Lookup(ctx, storedHash)
	require.ErrorIs(t, err, ErrNotFound)

	// Revoke evicts both DB and cache synchronously.
	revoked, err := s.Revoke(ctx, raw)
	require.NoError(t, err)
	require.True(t, revoked)
	_, err = s.Lookup(ctx, raw)
	require.ErrorIs(t, err, ErrNotFound)

	// Family cascade revokes all tokens in that family and leaves other families untouched.
	fam1a, _, err := s.Create(ctx, CreateParams{PrincipalID: pid, OAuthClientID: "fcdev-cli", TokenFamily: "fam_a", TTL: time.Hour})
	require.NoError(t, err)
	fam1b, _, err := s.Create(ctx, CreateParams{PrincipalID: pid, OAuthClientID: "fcdev-cli", TokenFamily: "fam_a", TTL: time.Hour})
	require.NoError(t, err)
	fam2, _, err := s.Create(ctx, CreateParams{PrincipalID: pid, OAuthClientID: "fcdev-cli", TokenFamily: "fam_b", TTL: time.Hour})
	require.NoError(t, err)
	// Warm the cache for all three.
	_, err = s.Lookup(ctx, fam1a)
	require.NoError(t, err)
	_, err = s.Lookup(ctx, fam1b)
	require.NoError(t, err)
	_, err = s.Lookup(ctx, fam2)
	require.NoError(t, err)

	n, err := s.RevokeByFamily(ctx, "fam_a")
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	_, err = s.Lookup(ctx, fam1a)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Lookup(ctx, fam1b)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Lookup(ctx, fam2)
	require.NoError(t, err)

	// Expired token is refused on lookup and swept by DeleteExpired.
	expTok, _, err := s.Create(ctx, CreateParams{PrincipalID: pid, TTL: -time.Minute})
	require.NoError(t, err)
	_, err = s.Lookup(ctx, expTok)
	require.ErrorIs(t, err, ErrNotFound)
	swept, err := s.DeleteExpired(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, swept, int64(1))
	_, err = s.Lookup(ctx, fam2)
	require.NoError(t, err)
}
