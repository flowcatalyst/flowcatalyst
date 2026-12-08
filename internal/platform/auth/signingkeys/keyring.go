package signingkeys

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

// ReloadEvery is how often a Keyring re-reads the table. The rotator's
// PENDING lead time for every algorithm is a multiple of it, so every replica
// knows a key before any replica signs with it.
const ReloadEvery = 30 * time.Second

// Keyring is the table's keys as a jwtkeys.Set: ACTIVE keys sign, and
// PENDING, ACTIVE and RETIRED keys verify and are published. It is safe for
// concurrent use; Reload swaps in a new view atomically.
type Keyring struct {
	store *Store
	// algs, when set, are the only algorithms loaded: a row of another
	// algorithm neither signs, verifies nor is published.
	algs []string
	view atomic.Pointer[view]
}

type view struct {
	signing map[string]jwtkeys.Key
	all     []jwtkeys.Key
}

// NewKeyring builds an empty Keyring over store; call Reload before use.
func NewKeyring(store *Store) *Keyring { return &Keyring{store: store} }

// WithAlgs limits the keyring to algs; call it before Reload. Rows of any
// other algorithm stay in the table untouched but are not loaded.
func (k *Keyring) WithAlgs(algs []string) *Keyring {
	k.algs = slices.Clone(algs)
	return k
}

// Reload re-reads the table. A key that does not open (a corrupt row, an app
// key that cannot open it) is skipped with an error log rather than taking the
// whole keyring down; an ACTIVE key that does not open leaves that algorithm
// unable to sign, which callers see as jwtkeys.ErrNoSigningKey.
func (k *Keyring) Reload(ctx context.Context) error {
	recs, err := k.store.Live(ctx)
	if err != nil {
		return err
	}
	v := &view{signing: map[string]jwtkeys.Key{}}
	for _, r := range recs {
		if k.algs != nil && !slices.Contains(k.algs, r.Alg) {
			continue
		}
		key, err := k.store.Open(r, r.Status == StatusActive)
		if err != nil && r.Status == StatusActive && r.Alg != jwtkeys.HS256 {
			// Its private half does not open: keep verifying (and publishing)
			// with the public half, so nothing it signed breaks; only signing
			// with this algorithm stops.
			slog.ErrorContext(ctx, "signing keys: ACTIVE key's private key does not open; verifying only, cannot sign", "kid", r.KID, "alg", r.Alg, "err", err)
			key, err = k.store.Open(r, false)
		}
		if err != nil {
			slog.ErrorContext(ctx, "signing keys: key does not open; skipped", "kid", r.KID, "alg", r.Alg, "status", r.Status, "err", err)
			continue
		}
		if r.Status == StatusActive && key.Private != nil {
			v.signing[r.Alg] = key
		}
		v.all = append(v.all, key)
	}
	k.view.Store(v)
	return nil
}

// WaitReady reloads until every alg in need has a signing key, or ctx ends. A
// process that does not rotate (a standalone push gateway) uses it to wait for
// the first API process to fill the keyring.
func (k *Keyring) WaitReady(ctx context.Context, need []string) error {
	for {
		if err := k.Reload(ctx); err != nil {
			slog.WarnContext(ctx, "signing keys: reload failed", "err", err)
		} else if k.hasAll(need) {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("signing keys: keyring has no active key for every algorithm (is an API process running?)")
		case <-time.After(2 * time.Second):
		}
	}
}

func (k *Keyring) hasAll(algs []string) bool {
	for _, a := range algs {
		if _, ok := k.Signing(a); !ok {
			return false
		}
	}
	return true
}

// Run reloads every ReloadEvery until ctx ends.
func (k *Keyring) Run(ctx context.Context) {
	t := time.NewTicker(ReloadEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := k.Reload(ctx); err != nil {
				slog.WarnContext(ctx, "signing keys: reload failed; keeping the last view", "err", err)
			}
		}
	}
}

func (k *Keyring) current() *view {
	if v := k.view.Load(); v != nil {
		return v
	}
	return &view{}
}

func (k *Keyring) Signing(alg string) (jwtkeys.Key, bool) {
	key, ok := k.current().signing[alg]
	return key, ok
}

func (k *Keyring) Verifying(alg, kid string) []jwtkeys.Key {
	return jwtkeys.Filter(k.current().all, alg, kid)
}

func (k *Keyring) Published() []jwtkeys.Key { return jwtkeys.PublishedOf(k.current().all) }
