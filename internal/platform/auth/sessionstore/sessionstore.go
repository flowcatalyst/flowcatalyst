// Package sessionstore is the server-side record behind the browser session
// cookie. The cookie value is an opaque handle (32 random bytes, base64url, no
// padding); the iam_sessions row is keyed by the SHA-256 of the handle, so a
// database read never yields a usable cookie. Sign-out and "sign out
// everywhere" delete rows; the auth purger sweeps expired ones.
package sessionstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// handleBytes is the entropy of a handle; handleLen its encoded length.
const (
	handleBytes = 32
	handleLen   = 43
)

// ErrNotFound: no live session for the handle (unknown, or expired).
var ErrNotFound = errors.New("sessionstore: no live session")

// Session is a live session row.
type Session struct {
	PrincipalID string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	HostCookie  bool
}

// Store is the Postgres-backed session store.
type Store struct {
	q *dbq.Queries
}

// New wires a Store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{q: dbq.New(pool)} }

// IsHandle reports whether s has the shape of a handle: exactly 43 base64url
// characters (so no dots; a JWT can never match). It is the gate that keeps a
// malformed cookie from reaching the database.
func IsHandle(s string) bool {
	if len(s) != handleLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// Hash is the stored form of a handle: base64url (no padding) of SHA-256 over
// its ASCII bytes.
func Hash(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func newHandle() (string, error) {
	b := make([]byte, handleBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("sessionstore: random handle: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Create records a new session for principalID lasting ttl and returns its
// handle (the cookie value). The handle is returned once and never stored.
func (s *Store) Create(ctx context.Context, principalID string, ttl time.Duration, hostCookie bool) (string, error) {
	handle, err := newHandle()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if err := s.q.SessionInsert(ctx, dbq.SessionInsertParams{
		HandleHash:  Hash(handle),
		PrincipalID: ids.PrincipalID(principalID),
		CreatedAt:   now,
		ExpiresAt:   now.Add(ttl),
		HostCookie:  hostCookie,
	}); err != nil {
		return "", fmt.Errorf("sessionstore: insert: %w", err)
	}
	return handle, nil
}

// Lookup returns the live session for handle, or ErrNotFound. The caller has
// already checked IsHandle.
func (s *Store) Lookup(ctx context.Context, handle string) (*Session, error) {
	row, err := s.q.SessionFindLive(ctx, dbq.SessionFindLiveParams{HandleHash: Hash(handle), ExpiresAt: time.Now().UTC()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sessionstore: lookup: %w", err)
	}
	return &Session{PrincipalID: string(row.PrincipalID), CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, HostCookie: row.HostCookie}, nil
}

// End deletes the session for handle (a no-op when there is none).
func (s *Store) End(ctx context.Context, handle string) error {
	_, err := s.q.SessionDelete(ctx, Hash(handle))
	return err
}

// EndAllFor deletes every session of principalID.
func (s *Store) EndAllFor(ctx context.Context, principalID string) (int64, error) {
	return s.q.SessionDeleteByPrincipal(ctx, ids.PrincipalID(principalID))
}

// DeleteExpired removes expired rows and returns how many.
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) {
	return s.q.SessionDeleteExpired(ctx, time.Now().UTC())
}
