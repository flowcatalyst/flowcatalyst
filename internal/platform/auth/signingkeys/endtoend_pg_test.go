//go:build integration

package signingkeys

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/mfatoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessiontoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

const iss = "https://fc.example"

func header(t *testing.T, tok string) map[string]any {
	t.Helper()
	seg, _, _ := strings.Cut(tok, ".")
	b, err := base64.RawURLEncoding.DecodeString(seg)
	require.NoError(t, err)
	var h map[string]any
	require.NoError(t, json.Unmarshal(b, &h))
	return h
}

// The platform's wiring over a keyring that adopted a deployment's RSA key:
// what the server builds in database mode (internal/server/wire_signing_keys.go).
func TestPlatformTokensOverTheKeyring(t *testing.T) {
	legacy, err := jwtkeys.Generate(jwtkeys.RS256)
	require.NoError(t, err)
	legacy.KID = jwtkeys.LegacyRSAKeyID(legacy.Public.(*rsa.PublicKey))
	r := newRig(t, map[string]jwtkeys.Key{jwtkeys.RS256: legacy})
	r.tick(t)

	prov, err := provider.NewProvider(provider.Config{
		Issuer: iss, Audience: iss, Keys: r.ring, SessionAlg: jwtkeys.HS256,
		AcceptAlgs: []string{jwtkeys.HS256, jwtkeys.RS256, jwtkeys.EdDSA},
	}, nil, nil)
	require.NoError(t, err)
	cfg := authservice.DefaultConfig()
	cfg.Issuer, cfg.Audience = iss, iss
	svc := authservice.NewWithKeys(cfg, r.ring, jwtkeys.RS256)
	ctx := context.Background()

	// A session cookie is HS256 under the keyring's session key.
	cookie, err := sessiontoken.MintWith(sessiontoken.Claims{Subject: "prn_1"}, r.ring, jwtkeys.HS256, iss, time.Hour)
	require.NoError(t, err)
	h := header(t, cookie)
	assert.Equal(t, "HS256", h["alg"])
	assert.Equal(t, r.signingKID(t, jwtkeys.HS256), h["kid"])
	c, err := prov.ValidateSessionToken(ctx, cookie)
	require.NoError(t, err)
	assert.True(t, sessiontoken.IsSessionToken(c))

	// A cookie minted before the upgrade (RS256, no kid, the configured key) still verifies.
	old, err := sessiontoken.Mint(sessiontoken.Claims{Subject: "prn_1"}, legacy.Private.(*rsa.PrivateKey), iss, time.Hour)
	require.NoError(t, err)
	_, err = prov.ValidateSessionToken(ctx, old)
	require.NoError(t, err)

	// An access token is RS256 under the adopted kid, and is a bearer.
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	at, err := svc.GenerateAccessToken(p)
	require.NoError(t, err)
	assert.Equal(t, legacy.KID, header(t, at)["kid"])
	c, err = prov.ValidateSessionToken(ctx, at)
	require.NoError(t, err)
	assert.True(t, sessiontoken.IsAPIBearer(c))
	_, err = svc.ValidateToken(at)
	require.NoError(t, err)

	// A session cookie is never an OAuth bearer (ValidateToken refuses HS256).
	_, err = svc.ValidateToken(cookie)
	require.Error(t, err)

	// A 2FA pending token (HS256, other secret) is not a session.
	mfa := mfatoken.NewIssuerWithSecrets([]byte("0123456789abcdef0123456789abcdef"), nil, iss)
	pending, err := mfa.Mint("prn_1", mfatoken.PurposePending, time.Minute)
	require.NoError(t, err)
	_, err = prov.ValidateSessionToken(ctx, pending)
	require.Error(t, err)

	// ID tokens in each algorithm, with the keyring's kids; ML-DSA is never a bearer.
	for _, alg := range []string{"", jwtkeys.EdDSA, jwtkeys.MLDSA65} {
		tok, err := svc.GenerateIDTokenWithRoles(p, "clt_rp", nil, nil, time.Time{}, alg)
		require.NoError(t, err, alg)
		want := alg
		if want == "" {
			want = jwtkeys.RS256
		}
		assert.Equal(t, want, header(t, tok)["alg"])
		assert.Equal(t, r.signingKID(t, want), header(t, tok)["kid"])
	}
	assert.Equal(t, []string{"RS256", "EdDSA", "ML-DSA-65"}, svc.IDTokenSigningAlgs())
	assert.Len(t, svc.AllJWKSKeys(), 3)

	// After an immediate RS256 rotation, tokens signed by the old key keep
	// verifying (RETIRED), and new ones carry the new kid.
	_, err = r.rot.RotateNow(ctx, jwtkeys.RS256, true)
	require.NoError(t, err)
	require.NoError(t, r.ring.Reload(ctx))
	_, err = svc.ValidateToken(at)
	require.NoError(t, err, "token from the retired key")
	at2, err := svc.GenerateAccessToken(p)
	require.NoError(t, err)
	assert.NotEqual(t, legacy.KID, header(t, at2)["kid"])
	assert.Len(t, svc.AllJWKSKeys(), 4, "the retired RSA key stays published")
}

// A client set to ML-DSA-65 gets an access token signed by the keyring's ACTIVE
// ML-DSA key, after a rotation as before; the platform's bearer path accepts it.
func TestMLDSAAccessTokenOverTheKeyring(t *testing.T) {
	legacy, err := jwtkeys.Generate(jwtkeys.RS256)
	require.NoError(t, err)
	legacy.KID = jwtkeys.LegacyRSAKeyID(legacy.Public.(*rsa.PublicKey))
	r := newRig(t, map[string]jwtkeys.Key{jwtkeys.RS256: legacy})
	r.tick(t)

	prov, err := provider.NewProvider(provider.Config{
		Issuer: iss, Audience: iss, Keys: r.ring, SessionAlg: jwtkeys.HS256,
		AcceptAlgs: []string{jwtkeys.HS256, jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65},
	}, nil, nil)
	require.NoError(t, err)
	cfg := authservice.DefaultConfig()
	cfg.Issuer, cfg.Audience = iss, iss
	svc := authservice.NewWithKeys(cfg, r.ring, jwtkeys.RS256)
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	ctx := context.Background()

	assert.Equal(t, []string{"RS256", "ML-DSA-65"}, svc.AccessTokenSigningAlgs(), "EdDSA is not offered")

	for range 2 {
		at, err := svc.GenerateAccessTokenWithScopeFor(p, []string{"platform:iam:role:view"}, "clt_x", jwtkeys.MLDSA65)
		require.NoError(t, err)
		h := header(t, at)
		assert.Equal(t, "ML-DSA-65", h["alg"])
		assert.Equal(t, r.signingKID(t, jwtkeys.MLDSA65), h["kid"], "the ACTIVE ML-DSA key")
		_, err = svc.ValidateToken(at)
		require.NoError(t, err)
		c, err := prov.ValidateSessionToken(ctx, at)
		require.NoError(t, err)
		assert.True(t, sessiontoken.IsAPIBearer(c))

		_, err = r.rot.RotateNow(ctx, jwtkeys.MLDSA65, true)
		require.NoError(t, err)
		require.NoError(t, r.ring.Reload(ctx))
	}
}
