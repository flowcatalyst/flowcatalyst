// Package signingkeys is the platform's JWT signing keyring: the keys behind
// every token the platform signs, kept in Postgres (jwt_signing_keys,
// migration 132) and rotated by the platform itself (docs/jwt-signing-keys.md).
//
// Keyring is a jwtkeys.Set that every replica loads from the table and reloads
// periodically. Rotator advances each algorithm's keys through PENDING →
// ACTIVE → RETIRED → EXPIRED; only API processes run it, and each run holds a
// transaction-level advisory lock, so replicas never rotate at once.
package signingkeys

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// Status values (jwt_signing_keys.status).
const (
	StatusPending = "PENDING"
	StatusActive  = "ACTIVE"
	StatusRetired = "RETIRED"
	StatusExpired = "EXPIRED"
)

// Source values (jwt_signing_keys.source).
const (
	SourceGenerated = "GENERATED"
	SourceImported  = "IMPORTED"
)

// Record is one row: a key's metadata (and, once opened, the key).
type Record struct {
	KID         string
	Alg         string
	Status      string
	Source      string
	CreatedAt   time.Time
	ActivatedAt *time.Time
	RetiredAt   *time.Time
	ExpiredAt   *time.Time

	publicPEM  *string
	privateRef *string
}

// Store reads and writes jwt_signing_keys, sealing private keys with the app key.
type Store struct {
	pool *pgxpool.Pool
	enc  *encryption.Service
}

// NewStore builds a Store. enc seals and opens the private keys.
func NewStore(pool *pgxpool.Pool, enc *encryption.Service) *Store {
	return &Store{pool: pool, enc: enc}
}

// PrivateKeyAAD is what a key's sealed private key is bound to: its kid.
func PrivateKeyAAD(kid string) []byte { return []byte("jwt_signing_keys:" + kid) }

func aad(kid string) []byte { return PrivateKeyAAD(kid) }

func fromRow(r dbq.JwtSigningKey) Record {
	return Record{
		KID: r.Kid, Alg: r.Alg, Status: r.Status, Source: r.Source,
		CreatedAt: r.CreatedAt, ActivatedAt: r.ActivatedAt, RetiredAt: r.RetiredAt, ExpiredAt: r.ExpiredAt,
		publicPEM: r.PublicKey, privateRef: r.PrivateKeyRef,
	}
}

// Live lists the keys that are not EXPIRED.
func (s *Store) Live(ctx context.Context) ([]Record, error) {
	return s.list(ctx, dbq.New(s.pool), true)
}

// All lists every key, EXPIRED included.
func (s *Store) All(ctx context.Context) ([]Record, error) {
	return s.list(ctx, dbq.New(s.pool), false)
}

func (s *Store) list(ctx context.Context, q *dbq.Queries, live bool) ([]Record, error) {
	var rows []dbq.JwtSigningKey
	var err error
	if live {
		rows, err = q.JWTSigningKeysLive(ctx)
	} else {
		rows, err = q.JWTSigningKeysAll(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Record, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// Open returns the record's key: with its private half when withPrivate (and
// the record still holds one), else verify-only. An HS256 key is always opened
// in full: its one secret both signs and verifies.
func (s *Store) Open(r Record, withPrivate bool) (jwtkeys.Key, error) {
	if (withPrivate || r.Alg == jwtkeys.HS256) && r.privateRef != nil {
		plain, err := s.openPrivate(r)
		if err != nil {
			return jwtkeys.Key{}, err
		}
		return jwtkeys.ParsePrivate(r.Alg, r.KID, plain)
	}
	if r.publicPEM == nil {
		return jwtkeys.Key{}, fmt.Errorf("signing key %s has no public key", r.KID)
	}
	return jwtkeys.ParsePublic(r.Alg, r.KID, []byte(*r.publicPEM))
}

func (s *Store) openPrivate(r Record) ([]byte, error) {
	if s.enc == nil {
		return nil, errors.New("signing keys: no encryption key (FLOWCATALYST_APP_KEY) to open private keys")
	}
	b64, _, err := s.enc.DecryptBound(*r.privateRef, aad(r.KID))
	if err != nil {
		return nil, fmt.Errorf("open signing key %s: %w", r.KID, err)
	}
	return base64.StdEncoding.DecodeString(b64)
}

// insert seals and stores a key.
func (s *Store) insert(ctx context.Context, q *dbq.Queries, k jwtkeys.Key, status, source string, now time.Time) error {
	if s.enc == nil {
		return errors.New("signing keys: no encryption key (FLOWCATALYST_APP_KEY) to seal private keys")
	}
	priv, err := jwtkeys.MarshalPrivate(k)
	if err != nil {
		return err
	}
	ref, err := s.enc.EncryptBound(base64.StdEncoding.EncodeToString(priv), aad(k.KID))
	if err != nil {
		return err
	}
	pubPEM, err := jwtkeys.MarshalPublic(k)
	if err != nil {
		return err
	}
	var pub *string
	if pubPEM != nil {
		p := string(pubPEM)
		pub = &p
	}
	var activated *time.Time
	if status == StatusActive {
		activated = &now
	}
	return q.JWTSigningKeyInsert(ctx, dbq.JWTSigningKeyInsertParams{
		Kid: k.KID, Alg: k.Alg, Status: status, Source: source,
		PublicKey: pub, PrivateKeyRef: &ref, CreatedAt: now, ActivatedAt: activated,
	})
}

// lockClassID is the classid of the keyring's advisory lock ("fcJK").
const lockClassID int32 = 0x66634a4b

// withLock runs fn in a transaction holding the keyring's advisory lock. With
// wait false it returns (false, nil) when another process holds it.
func (s *Store) withLock(ctx context.Context, wait bool, fn func(q *dbq.Queries) error) (bool, error) {
	ran := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if wait {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '30s'`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, lockClassID); err != nil {
				return err
			}
		} else {
			var got bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1, 0)`, lockClassID).Scan(&got); err != nil {
				return err
			}
			if !got {
				return nil
			}
		}
		ran = true
		return fn(dbq.New(tx))
	})
	return ran, err
}
