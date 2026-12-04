package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The operator's records (docs/mail-spec.md sections 5 and 7), each an aggregate with a repository
// that persists it in the use case's transaction.

// Limit is a row of mail_limits.
type Limit struct{ dbq.MailLimit }

// IDStr implements usecase.HasID.
func (l Limit) IDStr() string { return l.ID }

// Pause is a row of mail_pauses.
type Pause struct{ dbq.MailPause }

// IDStr implements usecase.HasID.
func (p Pause) IDStr() string { return p.ID }

// Suppression is a row of mail_suppressions.
type Suppression struct{ dbq.MailSuppression }

// IDStr implements usecase.HasID.
func (s Suppression) IDStr() string { return s.ID }

// Domain is a row of mail_domains.
type Domain struct{ dbq.MailDomain }

// IDStr implements usecase.HasID.
func (d Domain) IDStr() string { return d.ID }

// Records decodes the DNS records to publish.
func (d Domain) Records() []provider.DNSRecord {
	var out []provider.DNSRecord
	_ = json.Unmarshal(d.DnsRecords, &out)
	return out
}

// SenderRecord is a row of mail_senders.
type SenderRecord struct{ dbq.MailSender }

// IDStr implements usecase.HasID.
func (s SenderRecord) IDStr() string { return s.ID }

// AppSettings is an application's row of mail_app_settings.
type AppSettings struct{ dbq.MailAppSetting }

// IDStr implements usecase.HasID.
func (a AppSettings) IDStr() string { return a.ApplicationID }

// Repository reads the operator's records; its typed views persist them.
type Repository struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// NewRepository wires the repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, q: dbq.New(pool)}
}

// Pool is the repository's pool (the console's reads).
func (r *Repository) Pool() *pgxpool.Pool { return r.pool }

// Queries is the generated query set on the pool.
func (r *Repository) Queries() *dbq.Queries { return r.q }

func one[T any](row T, err error) (*T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// FindLimit is a limit by id, nil when absent.
func (r *Repository) FindLimit(ctx context.Context, id string) (*Limit, error) {
	row, err := one(r.q.MailLimitFind(ctx, id))
	if row == nil {
		return nil, err
	}
	return &Limit{*row}, nil
}

// FindLimitByScope is the limit of a level and its keys, nil when absent.
func (r *Repository) FindLimitByScope(ctx context.Context, p dbq.MailLimitFindByScopeParams) (*Limit, error) {
	row, err := one(r.q.MailLimitFindByScope(ctx, p))
	if row == nil {
		return nil, err
	}
	return &Limit{*row}, nil
}

// FindPause is a pause by id, nil when absent.
func (r *Repository) FindPause(ctx context.Context, id string) (*Pause, error) {
	row, err := one(r.q.MailPauseFind(ctx, id))
	if row == nil {
		return nil, err
	}
	return &Pause{*row}, nil
}

// FindPauseByScope is the pause of a scope, nil when absent.
func (r *Repository) FindPauseByScope(ctx context.Context, appID string, clientID, typeID *string) (*Pause, error) {
	row, err := one(r.q.MailPauseFindByScope(ctx, dbq.MailPauseFindByScopeParams{ApplicationID: appID, ClientID: clientID, TypeID: typeID}))
	if row == nil {
		return nil, err
	}
	return &Pause{*row}, nil
}

// FindSuppression is an entry by id, nil when absent.
func (r *Repository) FindSuppression(ctx context.Context, id string) (*Suppression, error) {
	row, err := one(r.q.MailSuppressionFind(ctx, id))
	if row == nil {
		return nil, err
	}
	return &Suppression{*row}, nil
}

// FindDomain is a domain by id, nil when absent.
func (r *Repository) FindDomain(ctx context.Context, id string) (*Domain, error) {
	row, err := one(r.q.MailDomainFind(ctx, id))
	if row == nil {
		return nil, err
	}
	return &Domain{*row}, nil
}

// FindDomainByName is a domain by name (lower case), nil when absent.
func (r *Repository) FindDomainByName(ctx context.Context, name string) (*Domain, error) {
	row, err := one(r.q.MailDomainFindByName(ctx, name))
	if row == nil {
		return nil, err
	}
	return &Domain{*row}, nil
}

// DomainSenders is the number of senders on a domain.
func (r *Repository) DomainSenders(ctx context.Context, id string) (int64, error) {
	return r.q.MailDomainSenders(ctx, id)
}

// FindSender is a sender by id, nil when absent.
func (r *Repository) FindSender(ctx context.Context, id string) (*SenderRecord, error) {
	row, err := one(r.q.MailSenderFind(ctx, id))
	if row == nil {
		return nil, err
	}
	return &SenderRecord{*row}, nil
}

// FindSenderByScope is the sender of an application, a client (nil: the platform's) and a code.
func (r *Repository) FindSenderByScope(ctx context.Context, appID string, clientID *string, code string) (*SenderRecord, error) {
	row, err := one(r.q.MailSenderFindByScope(ctx, dbq.MailSenderFindByScopeParams{ApplicationID: appID, ClientID: clientID, Code: code}))
	if row == nil {
		return nil, err
	}
	return &SenderRecord{*row}, nil
}

// FindSettings is an application's settings; the defaults (no row) when it has none.
func (r *Repository) FindSettings(ctx context.Context, appID string) (*AppSettings, error) {
	row, err := one(r.q.MailAppSettingsFind(ctx, appID))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return &AppSettings{dbq.MailAppSetting{ApplicationID: appID}}, nil
	}
	return &AppSettings{*row}, nil
}

// Limits persists limits.
type Limits struct{}

// Persist upserts the limit.
func (Limits) Persist(ctx context.Context, l *Limit, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailLimitUpsert(ctx, dbq.MailLimitUpsertParams(l.MailLimit))
}

// Delete removes the limit.
func (Limits) Delete(ctx context.Context, l *Limit, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailLimitDelete(ctx, l.ID)
}

// Pauses persists pauses. Removing one makes the held deliveries it covered due at once.
type Pauses struct{ Now func() time.Time }

// Persist inserts the pause (a pause is never changed).
func (Pauses) Persist(ctx context.Context, p *Pause, tx *usecasepgx.DbTx) error {
	_, err := dbq.New(tx.Inner()).MailPauseInsert(ctx, dbq.MailPauseInsertParams(p.MailPause))
	return err
}

// Delete removes the pause and releases what it held.
func (ps Pauses) Delete(ctx context.Context, p *Pause, tx *usecasepgx.DbTx) error {
	q := dbq.New(tx.Inner())
	if err := q.MailPauseDelete(ctx, p.ID); err != nil {
		return err
	}
	now := time.Now().UTC()
	if ps.Now != nil {
		now = ps.Now().UTC()
	}
	_, err := q.MailDeliveriesRelease(ctx, dbq.MailDeliveriesReleaseParams{Now: now, ApplicationID: p.ApplicationID, ClientID: p.ClientID, TypeID: p.TypeID})
	return err
}

// Suppressions persists the suppression list's removals (entries are added by outcomes).
type Suppressions struct{}

// Persist is refused: an operator only removes entries.
func (Suppressions) Persist(context.Context, *Suppression, *usecasepgx.DbTx) error {
	return errors.New("mail: a suppression entry is added only by a bounce or a complaint")
}

// Delete removes the entry.
func (Suppressions) Delete(ctx context.Context, s *Suppression, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailSuppressionDelete(ctx, s.ID)
}

// Domains persists domains.
type Domains struct{}

// Persist upserts the domain.
func (Domains) Persist(ctx context.Context, d *Domain, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailDomainUpsert(ctx, dbq.MailDomainUpsertParams(d.MailDomain))
}

// Delete removes the domain.
func (Domains) Delete(ctx context.Context, d *Domain, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailDomainDelete(ctx, d.ID)
}

// Senders persists senders.
type Senders struct{}

// Persist upserts the sender.
func (Senders) Persist(ctx context.Context, s *SenderRecord, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailSenderUpsert(ctx, dbq.MailSenderUpsertParams(s.MailSender))
}

// Delete removes the sender.
func (Senders) Delete(ctx context.Context, s *SenderRecord, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailSenderDelete(ctx, s.ID)
}

// Settings persists an application's settings.
type Settings struct{}

// Persist upserts the settings.
func (Settings) Persist(ctx context.Context, a *AppSettings, tx *usecasepgx.DbTx) error {
	return dbq.New(tx.Inner()).MailAppSettingsUpsert(ctx, dbq.MailAppSettingsUpsertParams(a.MailAppSetting))
}

// Delete is refused: settings return to the defaults by setting them.
func (Settings) Delete(context.Context, *AppSettings, *usecasepgx.DbTx) error {
	return fmt.Errorf("mail: settings are not deleted")
}
