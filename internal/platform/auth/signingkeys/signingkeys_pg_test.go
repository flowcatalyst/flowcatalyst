//go:build integration

package signingkeys

import (
	"context"
	"crypto/rsa"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

var dbSeq atomic.Int64

type rig struct {
	pool  *pgxpool.Pool
	store *Store
	ring  *Keyring
	rot   *Rotator
	clock time.Time
	ev    []Event
}

// newRig gives each test its own migrated database: the keyring's advisory
// lock and its rows are per database.
func newRig(t *testing.T, imports map[string]jwtkeys.Key) *rig {
	t.Helper()
	pool := testpg.ScratchDB(t, fmt.Sprintf("signingkeys_%d_%d", time.Now().UnixNano()%1e6, dbSeq.Add(1)))
	key, err := encryption.GenerateKey()
	require.NoError(t, err)
	enc, err := encryption.New(key)
	require.NoError(t, err)
	store := NewStore(pool, enc)
	r := &rig{pool: pool, store: store, ring: NewKeyring(store), clock: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	r.rot = NewRotator(store, DefaultPolicy(25*time.Hour), imports)
	r.rot.now = func() time.Time { return r.clock }
	r.rot.OnEvent = func(_ context.Context, e Event) { r.ev = append(r.ev, e) }
	return r
}

func (r *rig) tick(t *testing.T) {
	t.Helper()
	require.NoError(t, r.rot.Tick(context.Background()))
	require.NoError(t, r.ring.Reload(context.Background()))
}

func (r *rig) statuses(t *testing.T, alg string) map[string]string {
	t.Helper()
	recs, err := r.store.All(context.Background())
	require.NoError(t, err)
	out := map[string]string{}
	for _, rec := range recs {
		if rec.Alg == alg {
			out[rec.KID] = rec.Status
		}
	}
	return out
}

func (r *rig) signingKID(t *testing.T, alg string) string {
	t.Helper()
	k, ok := r.ring.Signing(alg)
	require.True(t, ok, "no %s signing key", alg)
	return k.KID
}

func TestBootstrapGeneratesEveryAlgorithmOnce(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	require.NoError(t, r.rot.Bootstrap(ctx))
	require.NoError(t, r.ring.Reload(ctx))
	for _, alg := range DefaultAlgs {
		k, ok := r.ring.Signing(alg)
		require.True(t, ok, alg)
		require.NotNil(t, k.Private, alg)
	}
	published := r.ring.Published()
	require.Len(t, published, 3, "RSA, Ed25519 and ML-DSA are published; HMAC never")

	// A second bootstrap (another replica booting) changes nothing.
	before := len(r.ev)
	require.NoError(t, r.rot.Bootstrap(ctx))
	assert.Equal(t, before, len(r.ev))
}

func TestBootstrapAdoptsTheConfiguredKeyOnce(t *testing.T) {
	k, err := jwtkeys.Generate(jwtkeys.RS256)
	require.NoError(t, err)
	k.KID = jwtkeys.LegacyRSAKeyID(k.Public.(*rsa.PublicKey))
	r := newRig(t, map[string]jwtkeys.Key{jwtkeys.RS256: k})
	r.tick(t)
	require.Equal(t, k.KID, r.signingKID(t, jwtkeys.RS256), "the deployment's key carries on under its kid")

	// Rotate it away and past its grace: it is EXPIRED, and a later
	// bootstrap with the same configured key must not bring it back.
	_, err = r.rot.RotateNow(context.Background(), jwtkeys.RS256, true)
	require.NoError(t, err)
	r.clock = r.clock.Add(26 * time.Hour)
	r.tick(t)
	assert.Equal(t, StatusExpired, r.statuses(t, jwtkeys.RS256)[k.KID])
	r.tick(t)
	assert.NotEqual(t, k.KID, r.signingKID(t, jwtkeys.RS256))
}

// The whole scheduled lifecycle of one key, on a fake clock.
func TestScheduledRotationLifecycle(t *testing.T) {
	r := newRig(t, nil)
	r.tick(t)
	first := r.signingKID(t, jwtkeys.RS256)

	// Not due yet.
	r.clock = r.clock.Add(89 * 24 * time.Hour)
	r.tick(t)
	assert.Len(t, r.statuses(t, jwtkeys.RS256), 1)

	// Due: a successor is PENDING — published and verifying, not signing.
	r.clock = r.clock.Add(24 * time.Hour)
	r.tick(t)
	st := r.statuses(t, jwtkeys.RS256)
	require.Len(t, st, 2)
	var next string
	for kid, s := range st {
		if s == StatusPending {
			next = kid
		}
	}
	require.NotEmpty(t, next)
	assert.Equal(t, first, r.signingKID(t, jwtkeys.RS256))
	assert.Len(t, r.ring.Verifying(jwtkeys.RS256, next), 1, "a PENDING key verifies")
	assert.Len(t, jwtkeys.Filter(r.ring.Published(), jwtkeys.RS256, next), 1, "a PENDING key is published")

	// Lead not passed: still pending.
	r.clock = r.clock.Add(23 * time.Hour)
	r.tick(t)
	assert.Equal(t, first, r.signingKID(t, jwtkeys.RS256))

	// Lead passed: promoted; the old key RETIRED, still verifying.
	r.clock = r.clock.Add(2 * time.Hour)
	r.tick(t)
	assert.Equal(t, next, r.signingKID(t, jwtkeys.RS256))
	assert.Equal(t, StatusRetired, r.statuses(t, jwtkeys.RS256)[first])
	assert.Len(t, r.ring.Verifying(jwtkeys.RS256, first), 1)

	// Grace passed: EXPIRED — no longer verifying or published, private key gone.
	r.clock = r.clock.Add(26 * time.Hour)
	r.tick(t)
	assert.Equal(t, StatusExpired, r.statuses(t, jwtkeys.RS256)[first])
	assert.Empty(t, r.ring.Verifying(jwtkeys.RS256, first))
	var ref *string
	require.NoError(t, r.pool.QueryRow(context.Background(), `SELECT private_key_ref FROM jwt_signing_keys WHERE kid = $1`, first).Scan(&ref))
	assert.Nil(t, ref, "an expired key's private key is erased")
}

func TestSessionKeyLeadCoversReplicaReload(t *testing.T) {
	r := newRig(t, nil)
	r.tick(t)
	first := r.signingKID(t, jwtkeys.HS256)
	_, err := r.rot.RotateNow(context.Background(), jwtkeys.HS256, false)
	require.NoError(t, err)
	r.clock = r.clock.Add(time.Minute)
	r.tick(t)
	assert.Equal(t, first, r.signingKID(t, jwtkeys.HS256), "an HS256 successor waits its lead")
	r.clock = r.clock.Add(5 * time.Minute)
	r.tick(t)
	assert.NotEqual(t, first, r.signingKID(t, jwtkeys.HS256))
}

// Two replicas: the one without the lock does nothing; neither blocks.
func TestTickSkipsWhileAnotherProcessHoldsTheLock(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	tx, err := r.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	var got bool
	require.NoError(t, tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1, 0)`, lockClassID).Scan(&got))
	require.True(t, got)

	require.NoError(t, r.rot.Tick(ctx))
	recs, err := r.store.All(ctx)
	require.NoError(t, err)
	assert.Empty(t, recs, "a tick without the lock must not write")

	require.NoError(t, tx.Rollback(ctx))
	require.NoError(t, r.rot.Tick(ctx))
	recs, err = r.store.All(ctx)
	require.NoError(t, err)
	assert.Len(t, recs, len(DefaultAlgs))
}

// Concurrent bootstraps (replicas starting together) end with one ACTIVE key
// per algorithm.
func TestConcurrentBootstrapsAgree(t *testing.T) {
	r := newRig(t, nil)
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- r.rot.Bootstrap(context.Background()) }()
	}
	for range 4 {
		require.NoError(t, <-errs)
	}
	for _, alg := range DefaultAlgs {
		assert.Len(t, r.statuses(t, alg), 1, alg)
	}
}

func TestEmergencyRotateThenExpire(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.tick(t)
	compromised := r.signingKID(t, jwtkeys.EdDSA)

	require.Error(t, r.rot.Expire(ctx, compromised), "an ACTIVE key cannot be expired")
	_, err := r.rot.RotateNow(ctx, jwtkeys.EdDSA, true)
	require.NoError(t, err)
	require.NoError(t, r.ring.Reload(ctx))
	assert.NotEqual(t, compromised, r.signingKID(t, jwtkeys.EdDSA))
	assert.Len(t, r.ring.Verifying(jwtkeys.EdDSA, compromised), 1, "retired, still verifying")

	require.NoError(t, r.rot.Expire(ctx, compromised))
	require.NoError(t, r.ring.Reload(ctx))
	assert.Empty(t, r.ring.Verifying(jwtkeys.EdDSA, compromised))
	assert.ErrorIs(t, r.rot.Expire(ctx, "no-such-kid"), ErrNotFound)

	var ops []string
	for _, e := range r.ev {
		if e.Alg == jwtkeys.EdDSA {
			ops = append(ops, e.Operation)
		}
	}
	assert.Equal(t, []string{"KeyGenerated", "KeyGenerated", "KeyRetired", "KeyActivated", "KeyExpired"}, ops)
}

// A key that no longer opens (the app key changed without the previous one
// configured) is skipped, and its algorithm cannot sign; the rest still work.
func TestKeyThatDoesNotOpenIsSkipped(t *testing.T) {
	r := newRig(t, nil)
	r.tick(t)
	other, _ := encryption.GenerateKey()
	enc, err := encryption.New(other)
	require.NoError(t, err)
	ring := NewKeyring(NewStore(r.pool, enc))
	require.NoError(t, ring.Reload(context.Background()))
	_, ok := ring.Signing(jwtkeys.RS256)
	assert.False(t, ok)
	assert.NotEmpty(t, ring.Published(), "public keys need no app key")
}

// A keyring and rotator narrowed to the three other algorithms (ML-DSA-65
// switched off) neither generate nor load ML-DSA-65, and leave its rows as they are.
func TestNarrowedPolicyLeavesMLDSARowsAlone(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	r.tick(t)
	var kid string
	for k := range r.statuses(t, jwtkeys.MLDSA65) {
		kid = k
	}
	require.NotEmpty(t, kid)

	// Far past the rotation interval: the full policy would prepare a successor.
	narrow := DefaultPolicy(25 * time.Hour).Without(jwtkeys.MLDSA65)
	rot := NewRotator(r.store, narrow, nil)
	rot.now = func() time.Time { return r.clock.Add(400 * 24 * time.Hour) }
	require.NoError(t, rot.Tick(ctx))
	assert.Equal(t, map[string]string{kid: StatusActive}, r.statuses(t, jwtkeys.MLDSA65), "the ML-DSA-65 row is untouched")

	require.NoError(t, r.ring.Reload(ctx))
	ring := NewKeyring(r.store).WithAlgs(narrow.Algs)
	require.NoError(t, ring.Reload(ctx))
	_, ok := ring.Signing(jwtkeys.MLDSA65)
	assert.False(t, ok, "does not sign")
	assert.Empty(t, ring.Verifying(jwtkeys.MLDSA65, kid), "does not verify")
	assert.Len(t, ring.Published(), len(r.ring.Published())-1, "is not published")
	_, ok = ring.Signing(jwtkeys.RS256)
	assert.True(t, ok)

	_, err := rot.RotateNow(ctx, jwtkeys.MLDSA65, true)
	assert.ErrorIs(t, err, ErrAlgNotInPolicy)
	assert.Equal(t, map[string]string{kid: StatusActive}, r.statuses(t, jwtkeys.MLDSA65))
}

// A narrowed policy bootstraps three algorithms and no ML-DSA-65 key.
func TestNarrowedPolicyBootstrapsWithoutMLDSA(t *testing.T) {
	r := newRig(t, nil)
	r.rot = NewRotator(r.store, DefaultPolicy(25*time.Hour).Without(jwtkeys.MLDSA65), nil)
	r.rot.now = func() time.Time { return r.clock }
	r.ring = NewKeyring(r.store).WithAlgs(DefaultPolicy(0).Without(jwtkeys.MLDSA65).Algs)
	r.tick(t)
	assert.Empty(t, r.statuses(t, jwtkeys.MLDSA65))
	assert.NotEmpty(t, r.statuses(t, jwtkeys.RS256))
	assert.NotEmpty(t, r.statuses(t, jwtkeys.EdDSA))
	assert.NotEmpty(t, r.statuses(t, jwtkeys.HS256))
}
