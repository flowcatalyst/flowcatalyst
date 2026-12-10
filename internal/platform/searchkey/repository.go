package searchkey

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed repository of msg_searchable_keys.
type Repository struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, q: dbq.New(pool)}
}

func fromRow(r dbq.MsgSearchableKey) *SearchableKey {
	return &SearchableKey{ApplicationCode: r.ApplicationCode, Key: r.Key, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, Source: r.Source}
}

// Find loads one declared key (nil when it is not declared).
func (r *Repository) Find(ctx context.Context, applicationCode, key string) (*SearchableKey, error) {
	row, err := r.q.SearchableKeyFind(ctx, dbq.SearchableKeyFindParams{ApplicationCode: applicationCode, Key: key})
	res, err := repocommon.One(row, err, "searchable_key repo")
	if res == nil || err != nil {
		return nil, err
	}
	return fromRow(*res), nil
}

// CountByApplication is how many keys the application has declared.
func (r *Repository) CountByApplication(ctx context.Context, applicationCode string) (int, error) {
	n, err := r.q.SearchableKeyCountByApplication(ctx, applicationCode)
	if err != nil {
		return 0, fmt.Errorf("searchable_key repo: %w", err)
	}
	return int(n), nil
}

// ListByApplication lists the keys one application has declared, by key.
func (r *Repository) ListByApplication(ctx context.Context, applicationCode string) ([]SearchableKey, error) {
	rows, err := r.q.SearchableKeyListByApplication(ctx, applicationCode)
	if err != nil {
		return nil, fmt.Errorf("searchable_key repo: %w", err)
	}
	out := make([]SearchableKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, *fromRow(row))
	}
	return out, nil
}

// ListAll lists every declared key, by application then key.
func (r *Repository) ListAll(ctx context.Context) ([]SearchableKey, error) {
	rows, err := r.q.SearchableKeyListAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("searchable_key repo: %w", err)
	}
	out := make([]SearchableKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, *fromRow(row))
	}
	return out, nil
}

// notify sends the change notification on the writing transaction, so it is
// delivered only if the write commits.
func notify(ctx context.Context, tx *usecasepgx.DbTx) error {
	if _, err := tx.Inner().Exec(ctx, `SELECT pg_notify($1, '')`, NotifyChannel); err != nil {
		return fmt.Errorf("searchable_key notify: %w", err)
	}
	return nil
}

// Persist implements usecasepgx.Persist[SearchableKey]: inserts the key and
// notifies, in the committing transaction. The per-application limit is
// checked again here under a transaction-scoped advisory lock, so two
// concurrent declarations cannot both take the last slot.
func (r *Repository) Persist(ctx context.Context, k *SearchableKey, tx *usecasepgx.DbTx) error {
	if _, err := tx.Inner().Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('msg_searchable_keys:' || $1))`, k.ApplicationCode); err != nil {
		return fmt.Errorf("searchable_key lock: %w", err)
	}
	q := r.q.WithTx(tx.Inner())
	n, err := q.SearchableKeyCountByApplication(ctx, k.ApplicationCode)
	if err != nil {
		return fmt.Errorf("searchable_key count: %w", err)
	}
	if n >= MaxKeysPerApplication {
		return TooManyKeys()
	}
	return r.insert(ctx, q, k, tx)
}

func (r *Repository) insert(ctx context.Context, q *dbq.Queries, k *SearchableKey, tx *usecasepgx.DbTx) error {
	source := k.Source
	if source == "" {
		source = SourceUI
	}
	if err := q.SearchableKeyInsert(ctx, dbq.SearchableKeyInsertParams{
		ApplicationCode: k.ApplicationCode, Key: k.Key, CreatedAt: k.CreatedAt, CreatedBy: k.CreatedBy, Source: source,
	}); err != nil {
		return fmt.Errorf("searchable_key insert: %w", err)
	}
	return notify(ctx, tx)
}

// SyncRepository is the repository of one SyncSearchableKeys commit. usecasepgx
// writes a sync's saves before its deletes, so the plain Persist's per-write
// limit check would count keys the same sync is about to remove; this one
// takes the application's advisory lock and counts only the rows that will
// survive this commit (keys outside DeleteKeys), so two concurrent syncs
// planning to remove the same keys cannot double-count those removals and
// push an application past MaxKeysPerApplication. Postgres delivers identical
// notifications of one transaction once, so a sync that changes several keys
// still notifies the caches once.
type SyncRepository struct {
	*Repository
	// DeleteKeys are the keys this same commit deletes.
	DeleteKeys []string
}

// ForSync returns the repository of a sync commit that deletes deleteKeys.
func (r *Repository) ForSync(deleteKeys []string) *SyncRepository {
	return &SyncRepository{Repository: r, DeleteKeys: deleteKeys}
}

// Persist inserts the key and notifies, in the committing transaction, refusing
// it when the application would end past MaxKeysPerApplication.
func (r *SyncRepository) Persist(ctx context.Context, k *SearchableKey, tx *usecasepgx.DbTx) error {
	if _, err := tx.Inner().Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('msg_searchable_keys:' || $1))`, k.ApplicationCode); err != nil {
		return fmt.Errorf("searchable_key lock: %w", err)
	}
	q := r.q.WithTx(tx.Inner())
	var n int64
	var err error
	if len(r.DeleteKeys) == 0 {
		n, err = q.SearchableKeyCountByApplication(ctx, k.ApplicationCode)
	} else {
		err = tx.Inner().QueryRow(ctx,
			`SELECT count(*) FROM msg_searchable_keys
			  WHERE application_code = $1 AND key <> ALL($2::text[])`,
			k.ApplicationCode, r.DeleteKeys).Scan(&n)
	}
	if err != nil {
		return fmt.Errorf("searchable_key count: %w", err)
	}
	if n >= MaxKeysPerApplication {
		return TooManyKeys()
	}
	return r.insert(ctx, q, k, tx)
}

// Delete implements usecasepgx.Delete[SearchableKey]: removes the key and
// notifies, in the committing transaction.
func (r *Repository) Delete(ctx context.Context, k *SearchableKey, tx *usecasepgx.DbTx) error {
	if _, err := tx.Inner().Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('msg_searchable_keys:' || $1))`, k.ApplicationCode); err != nil {
		return fmt.Errorf("searchable_key lock: %w", err)
	}
	if err := r.q.WithTx(tx.Inner()).SearchableKeyDelete(ctx, dbq.SearchableKeyDeleteParams{
		ApplicationCode: k.ApplicationCode, Key: k.Key,
	}); err != nil {
		return fmt.Errorf("searchable_key delete: %w", err)
	}
	return notify(ctx, tx)
}

// TooManyKeys is the refusal of a declaration past MaxKeysPerApplication.
func TooManyKeys() error {
	return usecase.BusinessRule("TOO_MANY_KEYS",
		fmt.Sprintf("an application may declare at most %d searchable keys", MaxKeysPerApplication))
}
