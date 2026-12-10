// Package accesstokenstore is the server-side record behind opaque platform
// bearer access tokens (Phase 2a: fcdev-cli).
//
// Each token is formatted as "fc_at_<43-char-base64url>" (32 random bytes,
// 49 characters total) so it is strictly distinct from both JWTs (which
// contain dots) and browser session handles (43 raw base64url chars, no
// prefix). Only the SHA-256 hash of the full raw token is stored in
// iam_access_tokens, so a database read never yields a usable credential.
package accesstokenstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

const (
	// Prefix distinguishes opaque platform bearer access tokens from session
	// handles (43 raw chars) and JWTs (dotted segments).
	Prefix = "fc_at_"

	bodyBytes = 32
	bodyLen   = 43
	// TokenLen is the exact ASCII length of a valid opaque bearer token.
	TokenLen = len(Prefix) + bodyLen
)

// ErrNotFound reports that no live opaque access token exists for the handle
// (unknown, revoked, or expired).
var ErrNotFound = errors.New("accesstokenstore: no live access token")

// Token is a live opaque access token row.
type Token struct {
	TokenHash     string
	PrincipalID   string
	OAuthClientID string
	TokenFamily   string
	ScopeMask     []string
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// CreateParams describes a new opaque access token to mint.
type CreateParams struct {
	PrincipalID   string
	OAuthClientID string
	TokenFamily   string
	// ScopeMask narrows live permissions when non-empty. Empty/nil stores SQL
	// NULL, meaning the token carries the principal's full live permissions.
	ScopeMask []string
	TTL       time.Duration
}

// Store is the Postgres-backed store for opaque bearer access tokens.
type Store struct {
	pool  *pgxpool.Pool
	q     *dbq.Queries
	cache *authcache.Cache
}

// New wires a Store over pool without an in-process cache.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: dbq.New(pool)}
}

// NewWithCache wires a Store backed by pool and an optional in-process
// authcache.Cache.
func NewWithCache(pool *pgxpool.Pool, cache *authcache.Cache) *Store {
	return &Store{pool: pool, q: dbq.New(pool), cache: cache}
}

// IsOpaqueToken reports whether s has the exact shape of an opaque platform
// access token: "fc_at_" followed by 43 unpadded base64url characters. It can
// never match a 43-char session cookie handle or a dotted JWT.
func IsOpaqueToken(s string) bool {
	if len(s) != TokenLen || !strings.HasPrefix(s, Prefix) {
		return false
	}
	body := s[len(Prefix):]
	for i := range len(body) {
		c := body[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// Hash is the stored key for raw: unpadded base64url of SHA-256 over raw's
// ASCII bytes (including the "fc_at_" prefix).
func Hash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func newRawToken() (string, error) {
	b := make([]byte, bodyBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("accesstokenstore: random token: %w", err)
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// Create inserts a new opaque access token and returns the raw token string
// (once, never persisted) along with its stored metadata.
func (s *Store) Create(ctx context.Context, p CreateParams) (string, *Token, error) {
	if p.PrincipalID == "" {
		return "", nil, errors.New("accesstokenstore: principal_id is required")
	}
	raw, err := newRawToken()
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	exp := now.Add(p.TTL)
	hash := Hash(raw)

	var clientPtr *string
	if p.OAuthClientID != "" {
		v := p.OAuthClientID
		clientPtr = &v
	}
	var familyPtr *string
	if p.TokenFamily != "" {
		v := p.TokenFamily
		familyPtr = &v
	}
	var mask []string
	if len(p.ScopeMask) > 0 {
		mask = slices.Clone(p.ScopeMask)
	}

	if err := s.q.AccessTokenInsert(ctx, dbq.AccessTokenInsertParams{
		TokenHash:     hash,
		PrincipalID:   ids.PrincipalID(p.PrincipalID),
		OauthClientID: clientPtr,
		TokenFamily:   familyPtr,
		ScopeMask:     mask,
		CreatedAt:     now,
		ExpiresAt:     exp,
	}); err != nil {
		return "", nil, fmt.Errorf("accesstokenstore: insert: %w", err)
	}
	tok := &Token{
		TokenHash:     hash,
		PrincipalID:   p.PrincipalID,
		OAuthClientID: p.OAuthClientID,
		TokenFamily:   p.TokenFamily,
		ScopeMask:     mask,
		CreatedAt:     now,
		ExpiresAt:     exp,
	}
	return raw, tok, nil
}

// Lookup returns the live token for raw, or ErrNotFound. Callers should gate
// with IsOpaqueToken first so malformed bearers never reach the database.
func (s *Store) Lookup(ctx context.Context, raw string) (*Token, error) {
	if !IsOpaqueToken(raw) {
		return nil, ErrNotFound
	}
	hash := Hash(raw)
	if rec, ok := s.cache.GetToken(hash); ok {
		return &Token{
			TokenHash:     rec.TokenHash,
			PrincipalID:   rec.PrincipalID,
			OAuthClientID: rec.OAuthClientID,
			TokenFamily:   rec.TokenFamily,
			ScopeMask:     rec.ScopeMask,
			CreatedAt:     rec.CreatedAt,
			ExpiresAt:     rec.ExpiresAt,
		}, nil
	}

	row, err := s.q.AccessTokenFindLive(ctx, dbq.AccessTokenFindLiveParams{
		TokenHash: hash,
		ExpiresAt: time.Now().UTC(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("accesstokenstore: lookup: %w", err)
	}
	tok := &Token{
		TokenHash:     row.TokenHash,
		PrincipalID:   string(row.PrincipalID),
		OAuthClientID: derefString(row.OauthClientID),
		TokenFamily:   derefString(row.TokenFamily),
		ScopeMask:     slices.Clone(row.ScopeMask),
		CreatedAt:     row.CreatedAt,
		ExpiresAt:     row.ExpiresAt,
	}
	s.cache.SetToken(&authcache.TokenRecord{
		TokenHash:     tok.TokenHash,
		PrincipalID:   tok.PrincipalID,
		OAuthClientID: tok.OAuthClientID,
		TokenFamily:   tok.TokenFamily,
		ScopeMask:     tok.ScopeMask,
		CreatedAt:     tok.CreatedAt,
		ExpiresAt:     tok.ExpiresAt,
	})
	return tok, nil
}

// Revoke deletes a single opaque access token (idempotent) and invalidates all
// replicas' caches.
func (s *Store) Revoke(ctx context.Context, raw string) (bool, error) {
	if !IsOpaqueToken(raw) {
		return false, nil
	}
	hash := Hash(raw)
	n, err := s.q.AccessTokenDelete(ctx, hash)
	if err != nil {
		return false, fmt.Errorf("accesstokenstore: revoke: %w", err)
	}
	s.cache.EvictTokenHash(hash)
	if n > 0 {
		if nerr := authcache.NotifyTokenHash(ctx, s.pool, hash); nerr != nil {
			slog.Warn("accesstokenstore: notify token revoke failed", "err", nerr)
		}
	}
	return n > 0, nil
}

// RevokeByFamily deletes every opaque access token associated with tokenFamily
// (called on refresh-token revocation / logout / reuse detection) and
// invalidates all replicas' caches.
func (s *Store) RevokeByFamily(ctx context.Context, tokenFamily string) (int64, error) {
	if tokenFamily == "" {
		return 0, nil
	}
	fam := tokenFamily
	n, err := s.q.AccessTokenDeleteByFamily(ctx, &fam)
	if err != nil {
		return 0, fmt.Errorf("accesstokenstore: revoke family: %w", err)
	}
	s.cache.EvictFamily(tokenFamily)
	if n > 0 {
		if nerr := authcache.NotifyFamily(ctx, s.pool, tokenFamily); nerr != nil {
			slog.Warn("accesstokenstore: notify family revoke failed", "err", nerr)
		}
	}
	return n, nil
}

// RevokeByPrincipal deletes every opaque access token belonging to principalID
// and invalidates all replicas' caches.
func (s *Store) RevokeByPrincipal(ctx context.Context, principalID string) (int64, error) {
	if principalID == "" {
		return 0, nil
	}
	n, err := s.q.AccessTokenDeleteByPrincipal(ctx, ids.PrincipalID(principalID))
	if err != nil {
		return 0, fmt.Errorf("accesstokenstore: revoke principal: %w", err)
	}
	s.cache.EvictPrincipal(principalID)
	if n > 0 {
		if nerr := authcache.NotifyPrincipal(ctx, s.pool, principalID); nerr != nil {
			slog.Warn("accesstokenstore: notify principal revoke failed", "err", nerr)
		}
	}
	return n, nil
}

// DeleteExpired removes expired opaque access token rows and returns how many.
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) {
	return s.q.AccessTokenDeleteExpired(ctx, time.Now().UTC())
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
