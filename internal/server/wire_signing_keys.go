package server

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/mfatoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/signingkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Where the JWT signing keys live (FC_JWT_KEY_STORE).
const (
	// KeyStoreDatabase: the jwt_signing_keys keyring, rotated by the platform.
	// The default whenever FLOWCATALYST_APP_KEY is set (it seals the keys).
	KeyStoreDatabase = "database"
	// KeyStoreConfig: the keys in configuration (FLOWCATALYST_JWT_PRIVATE_KEY
	// and friends), never rotated by the platform — the behaviour before the
	// keyring, and the fallback without an app key.
	KeyStoreConfig = "config"
)

// signingKeyRotationTick is how often an API process runs a rotation step.
const signingKeyRotationTick = time.Minute

// keyStoreMode resolves FC_JWT_KEY_STORE.
func keyStoreMode(appKeySet bool) (string, error) {
	switch m := os.Getenv("FC_JWT_KEY_STORE"); m {
	case "":
		if appKeySet {
			return KeyStoreDatabase, nil
		}
		slog.Warn("FLOWCATALYST_APP_KEY is not set: JWT signing keys come from configuration and are never rotated (set the app key to use the rotating keyring)")
		return KeyStoreConfig, nil
	case KeyStoreDatabase:
		if !appKeySet {
			return "", errors.New("FC_JWT_KEY_STORE=database needs FLOWCATALYST_APP_KEY, which seals the keys")
		}
		return m, nil
	case KeyStoreConfig:
		return m, nil
	default:
		return "", fmt.Errorf("FC_JWT_KEY_STORE=%q: want %q or %q", m, KeyStoreDatabase, KeyStoreConfig)
	}
}

// newAuthCore builds the auth provider (claims projection, session tokens) and
// the token service (/oauth/token, field tokens) over one key Set, and returns
// the background work that keeps a keyring current (nil for configuration
// keys). rotate is true for API processes: they bootstrap the keyring and run
// the rotator; another process (a standalone push gateway) only reads it.
func newAuthCore(cfg EnvCfg, pool *pgxpool.Pool, principals *principal.Repository, roles *role.Repository, rotate bool) (*provider.Provider, *authservice.AuthService, func(context.Context), error) {
	enc, err := encryption.FromEnv()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encryption init: %w", err)
	}
	mode, err := keyStoreMode(enc != nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := authservice.CheckAccessTokenAlg(cfg.JWTAccessTokenAlg); err != nil {
		return nil, nil, nil, fmt.Errorf("FC_JWT_ACCESS_TOKEN_ALG: %w", err)
	}
	if cfg.JWTAccessTokenAlg == jwtkeys.MLDSA65 && !cfg.JWTMLDSAEnabled {
		return nil, nil, nil, errors.New("FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65 needs FC_JWT_MLDSA_ENABLED=true")
	}
	svcCfg := authservice.Config{
		Issuer:   cfg.JWTIssuer,
		Audience: cfg.JWTIssuer,
		// Token responses derive expires_in from this, so raising it moves
		// both the minted exp and the advertised lifetime together.
		AccessTokenExpirySecs:  int64(cfg.AccessTokenTTLSecs),
		SessionTokenExpirySecs: int64(cfg.SessionTTLSecs),
		RefreshTokenExpirySecs: int64(cfg.RefreshTokenTTLSecs),
		IDTokenExpirySecs:      300,
		AccessTokenAlg:         cfg.JWTAccessTokenAlg,
	}
	if mode == KeyStoreConfig || pool == nil {
		return newConfigAuthCore(cfg, svcCfg, pool, principals, roles)
	}

	store := signingkeys.NewStore(pool, enc)
	policy := signingkeys.DefaultPolicy(retireGrace(cfg))
	ring := signingkeys.NewKeyring(store)
	if !cfg.JWTMLDSAEnabled {
		// ML-DSA-65 is off: no key of it is generated, loaded, published or
		// advertised. Rows already in the table are left as they are.
		policy = policy.Without(jwtkeys.MLDSA65)
		ring = ring.WithAlgs(policy.Algs)
	}
	var rotator *signingkeys.Rotator
	bootCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if rotate {
		rotator = signingkeys.NewRotator(store, policy, configuredImports(cfg))
		rotator.OnEvent = auditSigningKeyEvent(audit.NewRepository(pool))
		if err := rotator.Bootstrap(bootCtx); err != nil {
			return nil, nil, nil, fmt.Errorf("signing keys: bootstrap: %w", err)
		}
		if err := ring.Reload(bootCtx); err != nil {
			return nil, nil, nil, fmt.Errorf("signing keys: load: %w", err)
		}
	} else if err := ring.WaitReady(bootCtx, []string{jwtkeys.RS256, jwtkeys.HS256}); err != nil {
		return nil, nil, nil, err
	}

	acceptAlgs := []string{jwtkeys.HS256, jwtkeys.RS256, jwtkeys.EdDSA}
	if cfg.JWTMLDSAEnabled {
		acceptAlgs = append(acceptAlgs, jwtkeys.MLDSA65)
	}
	authCache := newAuthCache(cfg, pool)
	authProvider, err := provider.NewProvider(provider.Config{
		Issuer: cfg.JWTIssuer,
		// Must match authservice's access-token `aud` so bearers it mints
		// validate, while OIDC ID tokens (aud = an RP's client_id) are
		// rejected by the middleware.
		Audience:   cfg.JWTIssuer,
		Keys:       ring,
		SessionAlg: jwtkeys.HS256,
		// HS256: session cookies of the release before opaque handles. RS256:
		// bearers, and session cookies minted before the keyring. EdDSA: bearers once access tokens switch.
		// ML-DSA-65: bearers of an OAuth client set to it
		// (access_token_signed_response_alg).
		AcceptAlgs:   acceptAlgs,
		Sessions:     sessionStore(pool),
		AccessTokens: accessTokenStore(pool, authCache),
		AuthCache:    authCache,
		HostCookie:   platformmw.SessionCookiesSecure,
	}, principals, roles)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("auth provider init: %w", err)
	}
	authSvc := authservice.NewWithKeys(svcCfg, ring, jwtkeys.RS256)
	slog.Info("JWT signing keys: rotating keyring", "rotates_here", rotate)

	background := func(ctx context.Context) {
		go ring.Run(ctx)
		if rotator != nil {
			go rotator.Run(ctx, signingKeyRotationTick)
		}
		if authCache.Enabled() && pool != nil {
			go authCache.Run(ctx, pool)
		}
	}
	return authProvider, authSvc, background, nil
}

// newConfigAuthCore is newAuthCore over the configured keys: the RSA key (an
// ephemeral one in development when none is configured), the optional ML-DSA
// key and their previous public keys. Session cookies are RS256.
func newConfigAuthCore(cfg EnvCfg, svcCfg authservice.Config, pool *pgxpool.Pool, principals *principal.Repository, roles *role.Repository) (*provider.Provider, *authservice.AuthService, func(context.Context), error) {
	signingKey := LoadSigningKeyOrEphemeral(cfg.JWTSigningKeyPath)
	svcCfg.RSAPrivateKeyPEM = string(signingKey)
	svcCfg.RSAPublicKeyPreviousPEM = cfg.JWTPreviousPublicKey
	acceptAlgs := []string{jwtkeys.RS256}
	if cfg.JWTMLDSAEnabled {
		svcCfg.MLDSAPrivateKeyPEM = LoadMLDSAKey(cfg.JWTMLDSAKeyPath)
		svcCfg.MLDSAPublicKeyPreviousPEM = cfg.JWTMLDSAPreviousPublicKey
		acceptAlgs = append(acceptAlgs, jwtkeys.MLDSA65)
	} else if LoadMLDSAKey(cfg.JWTMLDSAKeyPath) != "" || cfg.JWTMLDSAPreviousPublicKey != "" {
		slog.Warn("a configured ML-DSA-65 key is ignored because FC_JWT_MLDSA_ENABLED is not true")
	}
	keys, err := authservice.StaticKeys(svcCfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("authservice init: %w", err)
	}
	authCache := newAuthCache(cfg, pool)
	authProvider, err := provider.NewProvider(provider.Config{
		Issuer:       cfg.JWTIssuer,
		Audience:     cfg.JWTIssuer,
		Keys:         keys,
		SessionAlg:   jwtkeys.RS256,
		AcceptAlgs:   acceptAlgs,
		Sessions:     sessionStore(pool),
		AccessTokens: accessTokenStore(pool, authCache),
		AuthCache:    authCache,
		HostCookie:   platformmw.SessionCookiesSecure,
	}, principals, roles)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("auth provider init: %w", err)
	}
	svc := authservice.NewWithKeys(svcCfg, keys, jwtkeys.RS256)
	// Configuration keys never change, so a default algorithm with no key is
	// known now: refuse to start rather than fail every token request.
	if !svc.CanSignAccessTokens() {
		return nil, nil, nil, fmt.Errorf("FC_JWT_ACCESS_TOKEN_ALG=%s: no signing key of that algorithm is configured (FC_JWT_KEY_STORE=%s holds an RSA key and, when FC_JWT_MLDSA_ENABLED is true and one is configured, an ML-DSA key; the rotating keyring holds every enabled algorithm)", cfg.JWTAccessTokenAlg, KeyStoreConfig)
	}
	var background func(context.Context)
	if authCache.Enabled() && pool != nil {
		background = func(ctx context.Context) {
			go authCache.Run(ctx, pool)
		}
	}
	return authProvider, svc, background, nil
}

// sessionStore is the server-side session record over pool (nil without a pool).
func sessionStore(pool *pgxpool.Pool) *sessionstore.Store {
	if pool == nil {
		return nil
	}
	return sessionstore.New(pool)
}

func newAuthCache(cfg EnvCfg, pool *pgxpool.Pool) *authcache.Cache {
	if pool == nil || cfg.AuthCacheTTLSecs <= 0 {
		return nil
	}
	return authcache.New(time.Duration(cfg.AuthCacheTTLSecs)*time.Second, slog.Default())
}

func accessTokenStore(pool *pgxpool.Pool, cache *authcache.Cache) *accesstokenstore.Store {
	if pool == nil {
		return nil
	}
	return accesstokenstore.NewWithCache(pool, cache)
}

// retireGrace is how long a retired key keeps verifying: the longest token
// lifetime, plus an hour for JWKS caches and clock skew.
func retireGrace(cfg EnvCfg) time.Duration {
	longest := max(time.Duration(cfg.SessionTTLSecs), time.Duration(cfg.AccessTokenTTLSecs),
		time.Duration(authservice.FieldAccessTokenTTLSecs()), 300) * time.Second
	return longest + time.Hour
}

// configuredImports are the configured keys the keyring adopts the first time
// it has no key of their algorithm, so a deployment's current RSA (and ML-DSA)
// key carries on under its kid and nothing outstanding stops verifying.
func configuredImports(cfg EnvCfg) map[string]jwtkeys.Key {
	out := map[string]jwtkeys.Key{}
	if SigningKeyConfigured(cfg.JWTSigningKeyPath) {
		k, err := jwtkeys.ParsePrivate(jwtkeys.RS256, "", LoadSigningKeyOrEphemeral(cfg.JWTSigningKeyPath))
		if err != nil {
			slog.Error("signing keys: configured RSA key does not parse; not importing it", "err", err)
		} else {
			k.KID = jwtkeys.LegacyRSAKeyID(k.Public.(*rsa.PublicKey))
			out[jwtkeys.RS256] = k
		}
	}
	if pemStr := LoadMLDSAKey(cfg.JWTMLDSAKeyPath); pemStr != "" {
		k, err := jwtkeys.ParsePrivate(jwtkeys.MLDSA65, "", []byte(pemStr))
		if err == nil {
			k.KID, err = jwtkeys.Thumbprint(k.Public)
		}
		if err != nil {
			slog.Error("signing keys: configured ML-DSA key does not parse; not importing it", "err", err)
		} else {
			out[jwtkeys.MLDSA65] = k
		}
	}
	return out
}

// SigningKeyAuditor is auditSigningKeyEvent over pool, for `fc-server signing-keys`.
func SigningKeyAuditor(pool *pgxpool.Pool) func(context.Context, signingkeys.Event) {
	return auditSigningKeyEvent(audit.NewRepository(pool))
}

// auditSigningKeyEvent records each keyring change in the audit log as a
// system action (no principal).
func auditSigningKeyEvent(repo *audit.Repository) func(context.Context, signingkeys.Event) {
	return func(ctx context.Context, e signingkeys.Event) {
		op, _ := json.Marshal(map[string]string{"kid": e.KID, "alg": e.Alg, "reason": e.Reason})
		if err := repo.Insert(ctx, &audit.Log{
			ID:            tsid.GenerateUntyped(),
			EntityType:    "JwtSigningKey",
			EntityID:      e.KID,
			Operation:     e.Operation,
			OperationJSON: op,
			PerformedAt:   time.Now().UTC(),
		}); err != nil {
			slog.WarnContext(ctx, "signing keys: audit write failed", "operation", e.Operation, "kid", e.KID, "err", err)
		}
	}
}

// newMFATokenIssuer derives the 2FA pending/enrol token secret from the app
// key (previous app keys verify), stable across replicas and signing-key
// rotations. It also accepts the pre-keyring secret derived from the
// configured RSA key, for a token in flight across the upgrade. Without an app
// key it falls back to the configured RSA key alone.
func newMFATokenIssuer(cfg EnvCfg, issuer string) (*mfatoken.Issuer, error) {
	var legacy [][]byte
	if SigningKeyConfigured(cfg.JWTSigningKeyPath) {
		if k, err := jwtkeys.ParsePrivate(jwtkeys.RS256, "", LoadSigningKeyOrEphemeral(cfg.JWTSigningKeyPath)); err == nil {
			legacy = append(legacy, mfatoken.LegacySecret(k.Private.(*rsa.PrivateKey)))
		}
	}
	current, previous := encryption.AppKeysFromEnv()
	if current == "" {
		if len(legacy) == 0 {
			// Development without an app key or a configured RSA key: a
			// per-process secret (pending 2FA tokens do not survive a restart).
			k, err := jwtkeys.Generate(jwtkeys.HS256)
			if err != nil {
				return nil, err
			}
			return mfatoken.NewIssuerWithSecrets(k.Private.([]byte), nil, issuer), nil
		}
		return mfatoken.NewIssuerWithSecrets(legacy[0], nil, issuer), nil
	}
	cur, prev, err := encryption.DeriveKeys(current, previous, mfatoken.HKDFInfo)
	if err != nil {
		return nil, fmt.Errorf("2FA token secret: %w", err)
	}
	return mfatoken.NewIssuerWithSecrets(cur, append(prev, legacy...), issuer), nil
}
