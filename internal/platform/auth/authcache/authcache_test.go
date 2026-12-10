package authcache

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCacheAuthorityRoleAndTokenLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c := New(30*time.Second, nil)
	c.now = func() time.Time { return now }

	// Authority store + clone isolation
	authIn := &Authority{
		PrincipalID: "prn_1",
		Active:      true,
		Scope:       "ANCHOR",
		Roles:       []string{"platform:admin", "app:reader"},
		Permissions: []string{"platform:a:b:c"},
	}
	c.SetAuthority(authIn)
	authIn.Roles[0] = "mutated"

	got, ok := c.GetAuthority("prn_1")
	require.True(t, ok)
	assert.Equal(t, []string{"platform:admin", "app:reader"}, got.Roles)

	// Role store (positive + negative)
	c.SetRole("platform:admin", []string{"platform:a:b:c"}, true)
	c.SetRole("deleted:role", nil, false)

	perms, found, hit := c.GetRole("platform:admin")
	assert.True(t, hit)
	assert.True(t, found)
	assert.Equal(t, []string{"platform:a:b:c"}, perms)

	perms, found, hit = c.GetRole("deleted:role")
	assert.True(t, hit)
	assert.False(t, found)
	assert.Nil(t, perms)

	// Token store (clamped to token expiry)
	c.SetToken(&TokenRecord{
		TokenHash:   "h1",
		PrincipalID: "prn_1",
		TokenFamily: "fam_1",
		ScopeMask:   []string{"platform:a:b:c"},
		CreatedAt:   now,
		ExpiresAt:   now.Add(10 * time.Second),
	})
	tok, ok := c.GetToken("h1")
	require.True(t, ok)
	assert.Equal(t, "prn_1", tok.PrincipalID)

	// At +10s, token is expired even though cache TTL is 30s.
	now = now.Add(10 * time.Second)
	_, ok = c.GetToken("h1")
	assert.False(t, ok)
	// Authority and role are still warm at +10s.
	_, ok = c.GetAuthority("prn_1")
	assert.True(t, ok)
	_, _, hit = c.GetRole("platform:admin")
	assert.True(t, hit)

	// At +30s, authority and role expire too.
	now = now.Add(20 * time.Second)
	_, ok = c.GetAuthority("prn_1")
	assert.False(t, ok)
	_, _, hit = c.GetRole("platform:admin")
	assert.False(t, hit)
}

func TestApplyNotificationSelectiveEviction(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c := New(30*time.Second, nil)
	c.now = func() time.Time { return now }

	seed := func() {
		c.SetAuthority(&Authority{PrincipalID: "prn_a", Active: true, Roles: []string{"role:one"}})
		c.SetAuthority(&Authority{PrincipalID: "prn_b", Active: true, Roles: []string{"role:two"}})
		c.SetRole("role:one", []string{"p:1"}, true)
		c.SetRole("role:two", []string{"p:2"}, true)
		c.SetToken(&TokenRecord{TokenHash: "ta1", PrincipalID: "prn_a", TokenFamily: "fam_a", CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
		c.SetToken(&TokenRecord{TokenHash: "tb1", PrincipalID: "prn_b", TokenFamily: "fam_b", CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
	}

	// Role eviction drops role:one and prn_a (which holds role:one), but keeps role:two and prn_b.
	seed()
	c.ApplyNotification("r:role:one")
	_, _, hit := c.GetRole("role:one")
	assert.False(t, hit)
	_, _, hit = c.GetRole("role:two")
	assert.True(t, hit)
	_, ok := c.GetAuthority("prn_a")
	assert.False(t, ok)
	_, ok = c.GetAuthority("prn_b")
	assert.True(t, ok)

	// Principal eviction drops prn_a AND prn_a's opaque tokens, keeping prn_b.
	seed()
	c.ApplyNotification("p:prn_a")
	_, ok = c.GetAuthority("prn_a")
	assert.False(t, ok)
	_, ok = c.GetToken("ta1")
	assert.False(t, ok)
	_, ok = c.GetAuthority("prn_b")
	assert.True(t, ok)
	_, ok = c.GetToken("tb1")
	assert.True(t, ok)

	// Family eviction drops only that family's tokens.
	seed()
	c.ApplyNotification("f:fam_a")
	_, ok = c.GetToken("ta1")
	assert.False(t, ok)
	_, ok = c.GetToken("tb1")
	assert.True(t, ok)

	// Token hash eviction drops only that token.
	seed()
	c.ApplyNotification("t:ta1")
	_, ok = c.GetToken("ta1")
	assert.False(t, ok)
	_, ok = c.GetToken("tb1")
	assert.True(t, ok)

	// Wildcard clears everything.
	seed()
	c.ApplyNotification("*")
	_, ok = c.GetAuthority("prn_b")
	assert.False(t, ok)
	_, ok = c.GetToken("tb1")
	assert.False(t, ok)
	_, _, hit = c.GetRole("role:two")
	assert.False(t, hit)
}

func TestDisabledCacheIsNoOp(t *testing.T) {
	c := New(0, nil)
	assert.False(t, c.Enabled())
	c.SetAuthority(&Authority{PrincipalID: "prn_1", Active: true})
	_, ok := c.GetAuthority("prn_1")
	assert.False(t, ok)

	var nilCache *Cache
	assert.False(t, nilCache.Enabled())
	_, ok = nilCache.GetAuthority("prn_1")
	assert.False(t, ok)
}
