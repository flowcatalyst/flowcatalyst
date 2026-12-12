package clientlifecycle

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// OffboardingStatus is where an offboarding stands
// (docs/client-lifecycle-spec.md section 5.1).
type OffboardingStatus string

const (
	// OffboardingStatusOpen: announced; the operator may still cancel it.
	OffboardingStatusOpen OffboardingStatus = "OPEN"
	// OffboardingStatusClaimed: the application answered "yes, purge"; the
	// operator's cancel is refused from here.
	OffboardingStatusClaimed OffboardingStatus = "CLAIMED"
	// OffboardingStatusCancelled: the operator cancelled it before a claim.
	OffboardingStatusCancelled OffboardingStatus = "CANCELLED"
	// OffboardingStatusReported: the application reported its purge; the platform
	// removed what it holds for the pair (section 7).
	OffboardingStatusReported OffboardingStatus = "REPORTED"
)

// Report is what an application reports of its purge (section 6). Instants
// only; KeyDestroyedAt is absent when the application held no data key.
type Report struct {
	PurgeStartedAt time.Time
	KeyDestroyedAt *time.Time
	PurgedAt       time.Time
	NoCopyAfter    time.Time
}

// Offboarding is an operator's decision that one application must have
// destroyed one client's data by a date (section 5), with the application's
// claim and report (section 6).
type Offboarding struct {
	ID            string
	ClientID      string
	ApplicationID string
	Status        OffboardingStatus
	OffboardDate  time.Time
	AnnouncedAt   time.Time
	AnnouncedBy   *string
	CancelledAt   *time.Time
	CancelledBy   *string
	ClaimedAt     *time.Time
	ReportedAt    *time.Time
	Report        *Report
	// EntitlementRemovedAt is when the report's transaction removed the
	// entitlement row and the application's per-client values (section 7).
	EntitlementRemovedAt *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// IDStr implements usecase.HasID.
func (o Offboarding) IDStr() string { return o.ID }

// NewOffboarding is an announced offboarding of one application for one client.
func NewOffboarding(clientID, applicationID string, offboardDate, now time.Time, announcedBy string) *Offboarding {
	return &Offboarding{
		ID:            tsid.Generate(tsid.ClientOffboarding),
		ClientID:      clientID,
		ApplicationID: applicationID,
		Status:        OffboardingStatusOpen,
		OffboardDate:  offboardDate.UTC(),
		AnnouncedAt:   now,
		AnnouncedBy:   nonEmpty(announcedBy),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}

// Open reports whether the offboarding still binds the pair (OPEN or CLAIMED).
func (o *Offboarding) Open() bool {
	return o.Status == OffboardingStatusOpen || o.Status == OffboardingStatusClaimed
}

// Cancel moves OPEN to CANCELLED: 409 OFFBOARDING_CLAIMED once claimed, 409
// OFFBOARDING_CLOSED once cancelled or reported (section 5.2).
func (o *Offboarding) Cancel(now time.Time, by string) error {
	switch o.Status {
	case OffboardingStatusOpen:
	case OffboardingStatusClaimed:
		return usecase.Conflict("OFFBOARDING_CLAIMED",
			"the application has claimed offboarding "+o.ID+"; it can no longer be cancelled")
	case OffboardingStatusCancelled, OffboardingStatusReported:
		return usecase.Conflict("OFFBOARDING_CLOSED", "offboarding "+o.ID+" is "+string(o.Status))
	default:
		return usecase.Internal("OFFBOARDING_STATUS", "offboarding "+o.ID+" has an unknown status "+string(o.Status), nil)
	}
	o.Status = OffboardingStatusCancelled
	o.CancelledAt = &now
	o.CancelledBy = nonEmpty(by)
	o.UpdatedAt = now
	return nil
}

// Claim moves OPEN to CLAIMED and reports whether it changed anything: a
// claim of one already claimed (or reported) changes nothing. The caller
// answers CANCELLED for a cancelled one without calling it.
func (o *Offboarding) Claim(now time.Time) bool {
	if o.Status != OffboardingStatusOpen {
		return false
	}
	o.Status = OffboardingStatusClaimed
	o.ClaimedAt = &now
	o.UpdatedAt = now
	return true
}

// Reported moves CLAIMED to REPORTED with the application's report, and
// marks the entitlement removed: the repository removes it in the same write
// (section 7). 409 OFFBOARDING_NOT_CLAIMED before a claim; 409
// OFFBOARDING_CLOSED once cancelled. The caller answers a repeat in REPORTED
// with the first reportedAt without calling it.
func (o *Offboarding) Reported(now time.Time, r Report) error {
	switch o.Status {
	case OffboardingStatusClaimed:
	case OffboardingStatusOpen:
		return usecase.Conflict("OFFBOARDING_NOT_CLAIMED",
			"offboarding "+o.ID+" has not been claimed; claim it before reporting")
	case OffboardingStatusCancelled, OffboardingStatusReported:
		return usecase.Conflict("OFFBOARDING_CLOSED", "offboarding "+o.ID+" is "+string(o.Status))
	default:
		return usecase.Internal("OFFBOARDING_STATUS", "offboarding "+o.ID+" has an unknown status "+string(o.Status), nil)
	}
	r.PurgeStartedAt = r.PurgeStartedAt.UTC()
	r.PurgedAt = r.PurgedAt.UTC()
	r.NoCopyAfter = r.NoCopyAfter.UTC()
	if r.KeyDestroyedAt != nil {
		k := r.KeyDestroyedAt.UTC()
		r.KeyDestroyedAt = &k
	}
	o.Status = OffboardingStatusReported
	o.ReportedAt = &now
	o.Report = &r
	o.EntitlementRemovedAt = &now
	o.UpdatedAt = now
	return nil
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// OffboardingRepository stores offboardings.
type OffboardingRepository struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// NewOffboardingRepository wires the repository.
func NewOffboardingRepository(pool *pgxpool.Pool) *OffboardingRepository {
	return &OffboardingRepository{pool: pool, q: dbq.New(pool)}
}

var _ usecasepgx.Persist[Offboarding] = (*OffboardingRepository)(nil)

// Persist writes the offboarding. For one just reported (its entitlement
// marked removed and its status REPORTED) it also removes, in the same
// transaction and under the client's field-policy lock, what the platform
// holds for the pair: the entitlement row with the application's override of
// the client's field policy, and the application's per-client platform-config
// values and secrets (section 7). A second open offboarding of a pair is 409
// OFFBOARDING_OPEN (the partial unique index).
func (r *OffboardingRepository) Persist(ctx context.Context, o *Offboarding, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	p := dbq.ClientOffboardingUpsertParams{
		ID: o.ID, ClientID: o.ClientID, ApplicationID: o.ApplicationID, Status: string(o.Status),
		OffboardDate: o.OffboardDate, AnnouncedAt: o.AnnouncedAt, AnnouncedBy: o.AnnouncedBy,
		CancelledAt: o.CancelledAt, CancelledBy: o.CancelledBy, ClaimedAt: o.ClaimedAt, ReportedAt: o.ReportedAt,
		EntitlementRemovedAt: o.EntitlementRemovedAt, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
	}
	if o.Report != nil {
		p.PurgeStartedAt = &o.Report.PurgeStartedAt
		p.KeyDestroyedAt = o.Report.KeyDestroyedAt
		p.PurgedAt = &o.Report.PurgedAt
		p.NoCopyAfter = &o.Report.NoCopyAfter
	}
	if err := q.ClientOffboardingUpsert(ctx, p); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_tnt_client_offboardings_open" {
			return offboardingOpen(o.ApplicationID)
		}
		return err
	}
	if o.Status != OffboardingStatusReported || o.EntitlementRemovedAt == nil || !o.EntitlementRemovedAt.Equal(o.UpdatedAt) {
		return nil
	}
	return removeEntitlement(ctx, q, o.ClientID, o.ApplicationID)
}

// removeEntitlement removes the pair's entitlement row, the application's
// override of the client's field policy, and its per-client platform-config
// values (section 7), under the client's field-policy lock (fieldidentity's
// lock order, rule 1). Feature-flag overrides join this once the platform
// has a flag store.
func removeEntitlement(ctx context.Context, q *dbq.Queries, clientID, applicationID string) error {
	if err := q.FieldPolicyLock(ctx, clientID); err != nil {
		return err
	}
	if err := q.FieldPolicyOverrideDeleteForApplicationAndClient(ctx, dbq.FieldPolicyOverrideDeleteForApplicationAndClientParams{
		ApplicationID: applicationID, ClientID: clientID,
	}); err != nil {
		return err
	}
	if err := q.FieldSharedWorkerAppDeleteForApplicationAndClient(ctx, dbq.FieldSharedWorkerAppDeleteForApplicationAndClientParams{
		ApplicationID: applicationID, ClientID: clientID,
	}); err != nil {
		return err
	}
	cid := ids.ClientID(clientID) //idconv:ok the id read from the offboarding row
	if _, err := q.ClientOffboardingRemoveEntitlement(ctx, dbq.ClientOffboardingRemoveEntitlementParams{
		ApplicationID: ids.ApplicationID(applicationID), ClientID: cid, //idconv:ok the id read from the offboarding row
	}); err != nil {
		return err
	}
	_, err := q.ClientOffboardingRemovePlatformConfigs(ctx, dbq.ClientOffboardingRemovePlatformConfigsParams{
		ClientID: &cid, ApplicationID: applicationID,
	})
	return err
}

// Delete is not an act: an offboarding is kept for ever.
func (r *OffboardingRepository) Delete(context.Context, *Offboarding, *usecasepgx.DbTx) error {
	return usecase.Internal("OFFBOARDING_NOT_DELETABLE", "an offboarding is never deleted", nil)
}

// FindForUpdate loads an offboarding in tx with its row locked (nil when
// there is none).
func (r *OffboardingRepository) FindForUpdate(ctx context.Context, tx pgx.Tx, id string) (*Offboarding, error) {
	rows, err := r.q.WithTx(tx).ClientOffboardingFindForUpdate(ctx, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return offboardingOf(rows[0]), nil
}

// ClientOf is the client of an offboarding, read in tx without a lock ("" when
// there is none): the report takes the client's lock before the row's.
func (r *OffboardingRepository) ClientOf(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	rows, err := r.q.WithTx(tx).ClientOffboardingClientOf(ctx, id)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0], nil
}

// LockClient takes the client's field-policy lock in tx: an announcement, a
// disabling, a client's deletion and a report of the client run one after
// the other, so a refusal read under it stays true until commit.
func (r *OffboardingRepository) LockClient(ctx context.Context, tx pgx.Tx, clientID string) error {
	return r.q.WithTx(tx).FieldPolicyLock(ctx, clientID)
}

// EnabledApplications is the ids of the applications enabled for the client,
// read in tx (under LockClient).
func (r *OffboardingRepository) EnabledApplications(ctx context.Context, tx pgx.Tx, clientID string) ([]string, error) {
	rows, err := r.q.WithTx(tx).ClientOffboardingEnabledApplications(ctx, ids.ClientID(clientID)) //idconv:ok the client id is the route's, checked to exist
	if err != nil {
		return nil, err
	}
	return ids.Strings(rows), nil
}

// OpenForPair reports whether the pair has an offboarding open or claimed,
// read in tx.
func (r *OffboardingRepository) OpenForPair(ctx context.Context, tx pgx.Tx, clientID, applicationID string) (bool, error) {
	return r.q.WithTx(tx).ClientOffboardingOpenForPair(ctx, dbq.ClientOffboardingOpenForPairParams{
		ClientID: clientID, ApplicationID: applicationID,
	})
}

// Listed is an offboarding with its application's code and name, for the
// operator's list (empty when the application no longer exists).
type Listed struct {
	Offboarding
	ApplicationCode string
	ApplicationName string
}

// ListByClient is every offboarding of the client, newest first.
func (r *OffboardingRepository) ListByClient(ctx context.Context, clientID string) ([]Listed, error) {
	rows, err := r.q.ClientOffboardingListByClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	out := make([]Listed, 0, len(rows))
	for _, row := range rows {
		o := offboardingOf(dbq.TntClientOffboarding{
			ID: row.ID, ClientID: row.ClientID, ApplicationID: row.ApplicationID, Status: row.Status,
			OffboardDate: row.OffboardDate, AnnouncedAt: row.AnnouncedAt, AnnouncedBy: row.AnnouncedBy,
			CancelledAt: row.CancelledAt, CancelledBy: row.CancelledBy, ClaimedAt: row.ClaimedAt,
			ReportedAt: row.ReportedAt, PurgeStartedAt: row.PurgeStartedAt, KeyDestroyedAt: row.KeyDestroyedAt,
			PurgedAt: row.PurgedAt, NoCopyAfter: row.NoCopyAfter, EntitlementRemovedAt: row.EntitlementRemovedAt,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
		l := Listed{Offboarding: *o}
		if row.ApplicationCode != nil {
			l.ApplicationCode = *row.ApplicationCode
		}
		if row.ApplicationName != nil {
			l.ApplicationName = *row.ApplicationName
		}
		out = append(out, l)
	}
	return out, nil
}

func offboardingOf(row dbq.TntClientOffboarding) *Offboarding {
	o := &Offboarding{
		ID: row.ID, ClientID: row.ClientID, ApplicationID: row.ApplicationID,
		Status: OffboardingStatus(row.Status), OffboardDate: row.OffboardDate.UTC(), AnnouncedAt: row.AnnouncedAt.UTC(),
		AnnouncedBy: row.AnnouncedBy, CancelledAt: utcPtr(row.CancelledAt), CancelledBy: row.CancelledBy,
		ClaimedAt: utcPtr(row.ClaimedAt), ReportedAt: utcPtr(row.ReportedAt),
		EntitlementRemovedAt: utcPtr(row.EntitlementRemovedAt),
		CreatedAt:            row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
	}
	if row.PurgeStartedAt != nil && row.PurgedAt != nil && row.NoCopyAfter != nil {
		o.Report = &Report{
			PurgeStartedAt: row.PurgeStartedAt.UTC(), KeyDestroyedAt: utcPtr(row.KeyDestroyedAt),
			PurgedAt: row.PurgedAt.UTC(), NoCopyAfter: row.NoCopyAfter.UTC(),
		}
	}
	return o
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func offboardingOpen(applicationID string) error {
	return usecase.Conflict("OFFBOARDING_OPEN",
		"application "+applicationID+" already has an open offboarding of this client")
}

// OffboardingOpenError is the refusal of a disabling while the pair has an
// offboarding open or claimed (section 7): 409 OFFBOARDING_OPEN.
func OffboardingOpenError(applicationID string) error { return offboardingOpen(applicationID) }
