package signingkeys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// Policy is how keys rotate.
type Policy struct {
	// Algs are the algorithms the keyring keeps a key for.
	Algs []string
	// RotateEvery is how long a key signs before its successor is prepared,
	// per algorithm; zero never rotates on a schedule.
	RotateEvery map[string]time.Duration
	// PublishLead is how long a successor is published (and accepted) before
	// it signs, per algorithm. For a published algorithm it lets relying
	// parties' cached JWKS pick the key up; for HS256 it only has to cover
	// every replica's reload (ReloadEvery).
	PublishLead map[string]time.Duration
	// RetireGrace is how long a retired key keeps verifying (and stays
	// published): the longest lifetime of any token it may have signed, plus
	// margin for JWKS caches and clock skew.
	RetireGrace time.Duration
}

// DefaultAlgs are the algorithms the platform keeps keys for.
var DefaultAlgs = []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65, jwtkeys.HS256}

// DefaultPolicy rotates published keys every 90 days with a day's notice, the
// session key every 30 days with 5 minutes' notice, and keeps a retired key
// for retireGrace.
func DefaultPolicy(retireGrace time.Duration) Policy {
	return Policy{
		Algs: DefaultAlgs,
		RotateEvery: map[string]time.Duration{
			jwtkeys.RS256: 90 * 24 * time.Hour, jwtkeys.EdDSA: 90 * 24 * time.Hour,
			jwtkeys.MLDSA65: 90 * 24 * time.Hour, jwtkeys.HS256: 30 * 24 * time.Hour,
		},
		PublishLead: map[string]time.Duration{
			jwtkeys.RS256: 24 * time.Hour, jwtkeys.EdDSA: 24 * time.Hour,
			jwtkeys.MLDSA65: 24 * time.Hour, jwtkeys.HS256: 5 * time.Minute,
		},
		RetireGrace: retireGrace,
	}
}

// Without returns p without alg: the rotator neither generates, imports,
// promotes, retires nor expires keys of that algorithm, and leaves any row of
// it as it is.
func (p Policy) Without(alg string) Policy {
	p.Algs = slices.DeleteFunc(slices.Clone(p.Algs), func(a string) bool { return a == alg })
	return p
}

// minLead is the shortest lead a scheduled rotation may use: every replica
// must have reloaded the successor before any replica signs with it.
const minLead = 3 * ReloadEvery

// Event is one change the rotator made, for the audit log.
type Event struct {
	Operation string // KeyGenerated | KeyImported | KeyActivated | KeyRetired | KeyExpired
	KID       string
	Alg       string
	Reason    string
}

// Rotator advances the keyring. Only API processes run it.
type Rotator struct {
	store  *Store
	policy Policy
	// Imports are configured keys to adopt at bootstrap, per algorithm: the
	// first time an algorithm has no ACTIVE key, its import (if any, and if its
	// kid was never stored) becomes the ACTIVE key instead of a generated one.
	// That is how a deployment's existing FLOWCATALYST_JWT_PRIVATE_KEY carries
	// on under the same kid.
	imports map[string]jwtkeys.Key
	// OnEvent, when set, records every change (the audit log).
	OnEvent func(context.Context, Event)
	now     func() time.Time
}

// NewRotator builds a Rotator.
func NewRotator(store *Store, policy Policy, imports map[string]jwtkeys.Key) *Rotator {
	return &Rotator{store: store, policy: policy, imports: imports, now: time.Now}
}

// Bootstrap makes sure every algorithm has an ACTIVE key, waiting for the lock
// (another replica booting at the same moment does the same, and one of them
// wins; the other then finds the keys).
func (r *Rotator) Bootstrap(ctx context.Context) error {
	_, err := r.run(ctx, true)
	return err
}

// Tick runs one rotation step if no other process is running one.
func (r *Rotator) Tick(ctx context.Context) error {
	_, err := r.run(ctx, false)
	return err
}

// Run ticks every interval until ctx ends.
func (r *Rotator) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Tick(ctx); err != nil {
				slog.ErrorContext(ctx, "signing keys: rotation step failed", "err", err)
			}
		}
	}
}

func (r *Rotator) run(ctx context.Context, wait bool) ([]Event, error) {
	var events []Event
	_, err := r.store.withLock(ctx, wait, func(q *dbq.Queries) error {
		recs, err := r.store.list(ctx, q, false)
		if err != nil {
			return err
		}
		now := r.now().UTC()
		for _, alg := range r.policy.Algs {
			ev, err := r.step(ctx, q, alg, byAlg(recs, alg), now)
			if err != nil {
				return fmt.Errorf("%s: %w", alg, err)
			}
			events = append(events, ev...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.emit(ctx, events)
	return events, nil
}

func (r *Rotator) emit(ctx context.Context, events []Event) {
	for _, e := range events {
		slog.InfoContext(ctx, "signing keys: "+e.Operation, "kid", e.KID, "alg", e.Alg, "reason", e.Reason)
		if r.OnEvent != nil {
			r.OnEvent(ctx, e)
		}
	}
}

func byAlg(recs []Record, alg string) []Record {
	var out []Record
	for _, rec := range recs {
		if rec.Alg == alg {
			out = append(out, rec)
		}
	}
	return out
}

func find(recs []Record, status string) *Record {
	// Newest first: there is at most one ACTIVE, and the newest PENDING wins.
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Status == status {
			return &recs[i]
		}
	}
	return nil
}

// step advances one algorithm's keys. recs are that algorithm's rows, oldest first.
func (r *Rotator) step(ctx context.Context, q *dbq.Queries, alg string, recs []Record, now time.Time) ([]Event, error) {
	var ev []Event
	active, pending := find(recs, StatusActive), find(recs, StatusPending)

	// Bootstrap: nothing signs. Promote a waiting successor, adopt the
	// configured key, or generate one — at once, as no token can be in flight.
	if active == nil {
		if pending != nil {
			if err := q.JWTSigningKeyActivate(ctx, dbq.JWTSigningKeyActivateParams{Kid: pending.KID, ActivatedAt: &now}); err != nil {
				return nil, err
			}
			return append(ev, Event{"KeyActivated", pending.KID, alg, "no active key"}), nil
		}
		if imp, ok := r.imports[alg]; ok && !hasKID(recs, imp.KID) {
			if err := r.store.insert(ctx, q, imp, StatusActive, SourceImported, now); err != nil {
				return nil, err
			}
			return append(ev, Event{"KeyImported", imp.KID, alg, "adopted the configured key"}), nil
		}
		k, err := jwtkeys.Generate(alg)
		if err != nil {
			return nil, err
		}
		if err := r.store.insert(ctx, q, k, StatusActive, SourceGenerated, now); err != nil {
			return nil, err
		}
		return append(ev, Event{"KeyGenerated", k.KID, alg, "no active key"}), nil
	}

	// Scheduled: prepare a successor once the active key is due.
	if every := r.policy.RotateEvery[alg]; every > 0 && pending == nil && since(active.ActivatedAt, active.CreatedAt, now) >= every {
		k, err := jwtkeys.Generate(alg)
		if err != nil {
			return nil, err
		}
		if err := r.store.insert(ctx, q, k, StatusPending, SourceGenerated, now); err != nil {
			return nil, err
		}
		ev = append(ev, Event{"KeyGenerated", k.KID, alg, "scheduled rotation"})
		pending = &Record{KID: k.KID, CreatedAt: now}
	}

	// Promote the successor once it has been published long enough.
	if pending != nil && now.Sub(pending.CreatedAt) >= max(r.policy.PublishLead[alg], minLead) {
		promoted, err := promote(ctx, q, active.KID, pending.KID, now)
		if err != nil {
			return nil, err
		}
		ev = append(ev, promoted(alg, "successor published long enough")...)
	}

	// Expire retired keys past their grace.
	for _, rec := range recs {
		if rec.Status == StatusRetired && rec.RetiredAt != nil && now.Sub(*rec.RetiredAt) >= r.policy.RetireGrace {
			if err := q.JWTSigningKeyExpire(ctx, dbq.JWTSigningKeyExpireParams{Kid: rec.KID, ExpiredAt: &now}); err != nil {
				return nil, err
			}
			ev = append(ev, Event{"KeyExpired", rec.KID, alg, "retire grace passed"})
		}
	}
	return ev, nil
}

// promote retires the active key and activates the successor (in that order:
// one ACTIVE per algorithm is a unique index).
func promote(ctx context.Context, q *dbq.Queries, activeKID, pendingKID string, now time.Time) (func(alg, reason string) []Event, error) {
	if err := q.JWTSigningKeyRetire(ctx, dbq.JWTSigningKeyRetireParams{Kid: activeKID, RetiredAt: &now}); err != nil {
		return nil, err
	}
	if err := q.JWTSigningKeyActivate(ctx, dbq.JWTSigningKeyActivateParams{Kid: pendingKID, ActivatedAt: &now}); err != nil {
		return nil, err
	}
	return func(alg, reason string) []Event {
		return []Event{{"KeyRetired", activeKID, alg, reason}, {"KeyActivated", pendingKID, alg, reason}}
	}, nil
}

func since(activated *time.Time, created, now time.Time) time.Duration {
	if activated != nil {
		return now.Sub(*activated)
	}
	return now.Sub(created)
}

func hasKID(recs []Record, kid string) bool {
	for _, r := range recs {
		if r.KID == kid {
			return true
		}
	}
	return false
}

// ─── manual operations (fc-server signing-keys) ──────────────────────────

// ErrNotFound: no key has that kid.
var ErrNotFound = errors.New("signing key not found")

// ErrAlgNotInPolicy is RotateNow for an algorithm the policy does not keep.
var ErrAlgNotInPolicy = errors.New("signing keys: algorithm is not kept by this policy")

// RotateNow prepares a successor for alg now. With immediate, the successor
// signs at once and the old key is retired (it keeps verifying for the
// retire grace, so nothing in flight breaks); without, the scheduled lead
// applies. A relying party whose cached JWKS predates an immediate rotation
// fails to verify new ID tokens until it refetches (most refetch on an unknown
// kid). Replicas pick the key up within ReloadEvery; until then a replica
// that has not reloaded still signs with the retired key, which verifies.
func (r *Rotator) RotateNow(ctx context.Context, alg string, immediate bool) ([]Event, error) {
	if !slices.Contains(r.policy.Algs, alg) {
		return nil, fmt.Errorf("%w: %s", ErrAlgNotInPolicy, alg)
	}
	var events []Event
	_, err := r.store.withLock(ctx, true, func(q *dbq.Queries) error {
		recs, err := r.store.list(ctx, q, false)
		if err != nil {
			return err
		}
		mine := byAlg(recs, alg)
		active, pending := find(mine, StatusActive), find(mine, StatusPending)
		now := r.now().UTC()
		if pending == nil {
			k, err := jwtkeys.Generate(alg)
			if err != nil {
				return err
			}
			status := StatusPending
			if active == nil {
				status = StatusActive
			}
			if err := r.store.insert(ctx, q, k, status, SourceGenerated, now); err != nil {
				return err
			}
			events = append(events, Event{"KeyGenerated", k.KID, alg, "manual rotation"})
			if active == nil {
				return nil
			}
			pending = &Record{KID: k.KID}
		}
		if immediate && active != nil {
			promoted, err := promote(ctx, q, active.KID, pending.KID, now)
			if err != nil {
				return err
			}
			events = append(events, promoted(alg, "manual immediate rotation")...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.emit(ctx, events)
	return events, nil
}

// Expire ends a PENDING or RETIRED key now: it stops verifying (on each
// replica within ReloadEvery) and its private key is erased. Every token it
// signed stops verifying, which is the point when it is compromised. An
// ACTIVE key cannot be expired: rotate it (immediately) first.
func (r *Rotator) Expire(ctx context.Context, kid string) error {
	var ev Event
	_, err := r.store.withLock(ctx, true, func(q *dbq.Queries) error {
		recs, err := r.store.list(ctx, q, false)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if rec.KID != kid {
				continue
			}
			switch rec.Status {
			case StatusActive:
				return errors.New("an ACTIVE key cannot be expired; rotate it with --immediate first")
			case StatusExpired:
				return nil
			}
			now := r.now().UTC()
			ev = Event{"KeyExpired", kid, rec.Alg, "manual expiry"}
			return q.JWTSigningKeyExpire(ctx, dbq.JWTSigningKeyExpireParams{Kid: kid, ExpiredAt: &now})
		}
		return ErrNotFound
	})
	if err == nil && ev.KID != "" {
		r.emit(ctx, []Event{ev})
	}
	return err
}
