// Package operations holds the client lifecycle's use cases: an operator's
// announcement and cancel of a client's offboarding, and an application's claim
// and report (docs/client-lifecycle-spec.md sections 5 to 7).
package operations

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// DefaultMinNotice is the minimum notice of an offboarding when the
// deployment sets none (FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS; decision D5):
// the same as the application's own floor.
const DefaultMinNotice = 30 * 24 * time.Hour

// Deps are the use cases' dependencies.
type Deps struct {
	Clients      *client.Repository
	Apps         *application.Repository
	Offboardings *clientlifecycle.OffboardingRepository
	// MinNotice is the nearest an offboard date may be; 0 is DefaultMinNotice.
	MinNotice time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// now is the clock at the microsecond, the precision the database keeps an
// instant at: an answer given from memory (the first claim's claimedAt, the
// first report's reportedAt) is then the instant a repeat and a later read
// answer from the row.
func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func (d Deps) minNotice() time.Duration {
	if d.MinNotice > 0 {
		return d.MinNotice
	}
	return DefaultMinNotice
}

// ── announce ─────────────────────────────────────────────────────────────

// AnnounceCommand announces a client's offboarding: one per application named,
// or one per application enabled for the client (decision D7).
type AnnounceCommand struct {
	ClientID        string    `json:"clientId"`
	OffboardDate    time.Time `json:"offboardDate"`
	ApplicationIDs  []string  `json:"applicationIds"`
	AllApplications bool      `json:"allApplications"`
}

// Announce announces the offboardings in one transaction, under the client's
// field-policy lock so that a disabling or a deletion of the client runs
// wholly before or after it. Operator only (auth.CanOffboardClients).
func Announce(d Deps) usecaseop.TxOperation[AnnounceCommand, []*clientlifecycle.Offboarding] {
	return usecaseop.TxOperation[AnnounceCommand, []*clientlifecycle.Offboarding]{
		Name: "AnnounceClientOffboarding",
		Validate: func(_ context.Context, cmd AnnounceCommand) error {
			if strings.TrimSpace(cmd.ClientID) == "" {
				return usecase.Validation("CLIENT_ID_REQUIRED", "clientId is required")
			}
			if cmd.OffboardDate.IsZero() {
				return usecase.Validation("OFFBOARD_DATE_REQUIRED", "offboardDate is required")
			}
			if cmd.AllApplications == (len(cmd.ApplicationIDs) > 0) {
				return usecase.Validation("APPLICATIONS_REQUIRED",
					"name the applications (applicationIds) or set allApplications, not both")
			}
			for _, id := range cmd.ApplicationIDs {
				if strings.TrimSpace(id) == "" {
					return usecase.Validation("APPLICATION_ID_REQUIRED", "an application id is empty")
				}
			}
			if cmd.OffboardDate.Before(d.now().Add(d.minNotice())) {
				return usecase.Validation("OFFBOARD_DATE_TOO_NEAR",
					"the offboard date must be at least "+days(d.minNotice())+" days ahead")
			}
			return nil
		},
		Authorize: func(ctx context.Context, _ AnnounceCommand) error {
			return auth.CanOffboardClients(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd AnnounceCommand, ec usecase.ExecutionContext) ([]*clientlifecycle.Offboarding, error) {
			var apps []string
			if err := s.WithTx(ctx, func(tx pgx.Tx) error {
				if err := d.Offboardings.LockClient(ctx, tx, cmd.ClientID); err != nil {
					return err
				}
				var err error
				apps, err = announcedApplications(ctx, tx, d, cmd)
				return err
			}); err != nil {
				return nil, asUsecase(err, "announce offboarding failed")
			}

			now := d.now()
			set := &announcement{ClientID: cmd.ClientID}
			event := clientlifecycle.OffboardingAnnounced{
				Metadata: usecase.NewEventMetadata(ec, clientlifecycle.OffboardingAnnouncedType,
					clientlifecycle.OffboardingSource, "platform.client."+cmd.ClientID),
				ClientID: cmd.ClientID,
			}
			for _, appID := range apps {
				o := clientlifecycle.NewOffboarding(cmd.ClientID, appID, cmd.OffboardDate, now, ec.PrincipalID)
				set.Items = append(set.Items, o)
				event.Offboardings = append(event.Offboardings, clientlifecycle.AnnouncedOffboarding{
					OffboardingID: o.ID, ApplicationID: appID, OffboardDate: o.OffboardDate,
				})
			}
			if r := usecasepgx.CommitScoped(ctx, s, set, announcementRepo{d.Offboardings}, event, cmd); !usecase.IsSuccess(r) {
				_, e := usecase.Into(r)
				return nil, e
			}
			return set.Items, nil
		},
	}
}

// announcedApplications checks the client and the applications, read in tx
// under the client's lock: the client exists; "all" is every application
// enabled for it (400 NO_APPLICATIONS when none); a named one must be enabled
// (409 APPLICATION_NOT_ENABLED); none may have one open (409
// OFFBOARDING_OPEN).
func announcedApplications(ctx context.Context, tx pgx.Tx, d Deps, cmd AnnounceCommand) ([]string, error) {
	c, err := d.Clients.FindByID(ctx, cmd.ClientID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, httperror.NotFound("Client", cmd.ClientID)
	}
	enabled, err := d.Offboardings.EnabledApplications(ctx, tx, cmd.ClientID)
	if err != nil {
		return nil, err
	}
	apps := enabled
	if !cmd.AllApplications {
		apps = nil
		for _, id := range cmd.ApplicationIDs {
			if slices.Contains(apps, id) {
				continue
			}
			if !slices.Contains(enabled, id) {
				return nil, usecase.Conflict("APPLICATION_NOT_ENABLED",
					"application "+id+" is not enabled for client "+cmd.ClientID)
			}
			apps = append(apps, id)
		}
	} else if len(apps) == 0 {
		return nil, usecase.Validation("NO_APPLICATIONS", "no application is enabled for client "+cmd.ClientID)
	}
	for _, id := range apps {
		open, err := d.Offboardings.OpenForPair(ctx, tx, cmd.ClientID, id)
		if err != nil {
			return nil, err
		}
		if open {
			return nil, clientlifecycle.OffboardingOpenError(id)
		}
	}
	return apps, nil
}

// announcement is the offboardings of one announcement, written together with
// the one event and audit row: the audit subject is the client.
type announcement struct {
	ClientID string
	Items    []*clientlifecycle.Offboarding
}

func (a announcement) IDStr() string { return a.ClientID }

type announcementRepo struct {
	r *clientlifecycle.OffboardingRepository
}

func (a announcementRepo) Persist(ctx context.Context, set *announcement, tx *usecasepgx.DbTx) error {
	for _, o := range set.Items {
		if err := a.r.Persist(ctx, o, tx); err != nil {
			return err
		}
	}
	return nil
}

func (a announcementRepo) Delete(context.Context, *announcement, *usecasepgx.DbTx) error {
	return usecase.Internal("OFFBOARDING_NOT_DELETABLE", "an offboarding is never deleted", nil)
}

// ── cancel ───────────────────────────────────────────────────────────────

// CancelCommand cancels one offboarding of a client.
type CancelCommand struct {
	ClientID      string `json:"clientId"`
	OffboardingID string `json:"offboardingId"`
}

// Cancel moves an offboarding from OPEN to CANCELLED. Operator only.
func Cancel(d Deps) usecaseop.TxOperation[CancelCommand, *clientlifecycle.Offboarding] {
	return usecaseop.TxOperation[CancelCommand, *clientlifecycle.Offboarding]{
		Name: "CancelClientOffboarding",
		Authorize: func(ctx context.Context, _ CancelCommand) error {
			return auth.CanOffboardClients(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd CancelCommand, ec usecase.ExecutionContext) (*clientlifecycle.Offboarding, error) {
			o, err := lockOffboarding(ctx, s, d, cmd.OffboardingID)
			if err != nil {
				return nil, err
			}
			if o == nil || o.ClientID != cmd.ClientID {
				return nil, offboardingNotFound(cmd.OffboardingID)
			}
			if err := o.Cancel(d.now(), ec.PrincipalID); err != nil {
				return nil, err
			}
			if r := usecasepgx.CommitScoped(ctx, s, o, d.Offboardings, clientlifecycle.NewOffboardingCancelled(ec, o), cmd); !usecase.IsSuccess(r) {
				_, e := usecase.Into(r)
				return nil, e
			}
			return o, nil
		},
	}
}

// ── claim ────────────────────────────────────────────────────────────────

// Claim answers (section 6).
const (
	ClaimAccepted  = "ACCEPTED"
	ClaimCancelled = "CANCELLED"
	ClaimUnknown   = "UNKNOWN"
)

// ClaimCommand is an application's claim of an offboarding.
type ClaimCommand struct {
	ApplicationCode string `json:"applicationCode"`
	OffboardingID   string `json:"offboardingId"`
}

// ClaimResult is the claim's answer; ClaimedAt is set with ACCEPTED.
type ClaimResult struct {
	Result    string
	ClaimedAt *time.Time
}

// Claim is the application's answer "yes, purge": OPEN to CLAIMED, after which
// the operator's cancel is refused. A second claim answers ACCEPTED with the
// first claimedAt; a cancelled one CANCELLED; another application's, or none,
// UNKNOWN, never 403 (decision D10).
func Claim(d Deps) usecaseop.TxOperation[ClaimCommand, ClaimResult] {
	return usecaseop.TxOperation[ClaimCommand, ClaimResult]{
		Name: "ClaimClientOffboarding",
		Authorize: func(ctx context.Context, cmd ClaimCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanClaimClientOffboardings(ac); err != nil {
				return err
			}
			_, err := reachApplication(ctx, d, ac, cmd.ApplicationCode)
			return err
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd ClaimCommand, ec usecase.ExecutionContext) (ClaimResult, error) {
			app, err := reachApplication(ctx, d, auth.FromContext(ctx), cmd.ApplicationCode)
			if err != nil {
				return ClaimResult{}, err
			}
			o, err := lockOffboarding(ctx, s, d, cmd.OffboardingID)
			if err != nil {
				return ClaimResult{}, err
			}
			if !belongsTo(ctx, o, string(app.ID)) {
				return ClaimResult{Result: ClaimUnknown}, nil
			}
			if o.Status == clientlifecycle.OffboardingStatusCancelled {
				return ClaimResult{Result: ClaimCancelled}, nil
			}
			if !o.Claim(d.now()) {
				return ClaimResult{Result: ClaimAccepted, ClaimedAt: o.ClaimedAt}, nil
			}
			if r := usecasepgx.CommitScoped(ctx, s, o, d.Offboardings, clientlifecycle.NewOffboardingClaimed(ec, o), cmd); !usecase.IsSuccess(r) {
				_, e := usecase.Into(r)
				return ClaimResult{}, e
			}
			return ClaimResult{Result: ClaimAccepted, ClaimedAt: o.ClaimedAt}, nil
		},
	}
}

// ── report ───────────────────────────────────────────────────────────────

// ReportCommand is an application's report of its purge.
type ReportCommand struct {
	ApplicationCode string     `json:"applicationCode"`
	OffboardingID   string     `json:"offboardingId"`
	PurgeStartedAt  time.Time  `json:"purgeStartedAt"`
	KeyDestroyedAt  *time.Time `json:"keyDestroyedAt,omitempty"`
	PurgedAt        time.Time  `json:"purgedAt"`
	NoCopyAfter     time.Time  `json:"noCopyAfter"`
}

// Report records the application's report, CLAIMED to REPORTED, and in the
// same transaction removes what the platform holds for the pair (section 7).
// A repeat answers the first reportedAt; before a claim it is 409
// OFFBOARDING_NOT_CLAIMED; another application's offboarding, or none, is
// 404 OFFBOARDING_NOT_FOUND.
func Report(d Deps) usecaseop.TxOperation[ReportCommand, time.Time] {
	return usecaseop.TxOperation[ReportCommand, time.Time]{
		Name: "ReportClientOffboarding",
		Validate: func(_ context.Context, cmd ReportCommand) error {
			if cmd.PurgeStartedAt.IsZero() || cmd.PurgedAt.IsZero() || cmd.NoCopyAfter.IsZero() {
				return usecase.Validation("REPORT_INSTANT_REQUIRED",
					"purgeStartedAt, purgedAt and noCopyAfter are required")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd ReportCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanReportClientOffboardings(ac); err != nil {
				return err
			}
			_, err := reachApplication(ctx, d, ac, cmd.ApplicationCode)
			return err
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd ReportCommand, ec usecase.ExecutionContext) (time.Time, error) {
			app, err := reachApplication(ctx, d, auth.FromContext(ctx), cmd.ApplicationCode)
			if err != nil {
				return time.Time{}, err
			}
			// The client's lock before the row's: an announcement holds the lock
			// while it inserts, so the other order could deadlock with it.
			var o *clientlifecycle.Offboarding
			if err := s.WithTx(ctx, func(tx pgx.Tx) error {
				clientID, err := d.Offboardings.ClientOf(ctx, tx, cmd.OffboardingID)
				if err != nil || clientID == "" {
					return err
				}
				if err := d.Offboardings.LockClient(ctx, tx, clientID); err != nil {
					return err
				}
				o, err = d.Offboardings.FindForUpdate(ctx, tx, cmd.OffboardingID)
				return err
			}); err != nil {
				return time.Time{}, usecase.Internal("REPO", "read offboarding failed", err)
			}
			if !belongsTo(ctx, o, string(app.ID)) {
				return time.Time{}, offboardingNotFound(cmd.OffboardingID)
			}
			if o.Status == clientlifecycle.OffboardingStatusReported && o.ReportedAt != nil {
				return *o.ReportedAt, nil
			}
			if err := o.Reported(d.now(), clientlifecycle.Report{
				PurgeStartedAt: cmd.PurgeStartedAt, KeyDestroyedAt: cmd.KeyDestroyedAt,
				PurgedAt: cmd.PurgedAt, NoCopyAfter: cmd.NoCopyAfter,
			}); err != nil {
				return time.Time{}, err
			}
			if r := usecasepgx.CommitScoped(ctx, s, o, d.Offboardings, clientlifecycle.NewOffboardingReported(ec, o), cmd); !usecase.IsSuccess(r) {
				_, e := usecase.Into(r)
				return time.Time{}, e
			}
			return *o.ReportedAt, nil
		},
	}
}

// ── shared ───────────────────────────────────────────────────────────────

// reachApplication resolves the application by code and confines the caller to
// the applications it reaches: an application's service account acts for its
// own application only (403 otherwise; 404 for no such application).
func reachApplication(ctx context.Context, d Deps, ac *auth.AuthContext, code string) (*application.Application, error) {
	app, err := d.Apps.FindByCode(ctx, code)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_code failed", err)
	}
	if app == nil {
		return nil, httperror.NotFound("Application", code)
	}
	if !ac.CanAccessApplication(string(app.ID)) {
		return nil, httperror.Forbidden("Not authorised for application '" + app.Code + "'")
	}
	return app, nil
}

// belongsTo reports whether o is the application's and of a client the caller
// may act for; anything else reads as absent, so the answer does not tell one
// application about another's offboardings.
func belongsTo(ctx context.Context, o *clientlifecycle.Offboarding, applicationID string) bool {
	return o != nil && o.ApplicationID == applicationID && auth.FromContext(ctx).CanAccessClient(o.ClientID)
}

func lockOffboarding(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, d Deps, id string) (*clientlifecycle.Offboarding, error) {
	var o *clientlifecycle.Offboarding
	if err := s.WithTx(ctx, func(tx pgx.Tx) error {
		var err error
		o, err = d.Offboardings.FindForUpdate(ctx, tx, id)
		return err
	}); err != nil {
		return nil, usecase.Internal("REPO", "read offboarding failed", err)
	}
	return o, nil
}

func offboardingNotFound(id string) error {
	return usecase.NotFound("OFFBOARDING_NOT_FOUND", "offboarding "+id+" not found")
}

// asUsecase passes a usecase error through and wraps anything else.
func asUsecase(err error, message string) error {
	if ue := usecase.AsError(err); ue != nil {
		return ue
	}
	return usecase.Internal("REPO", message, err)
}

func days(d time.Duration) string { return strconv.Itoa(int(d / (24 * time.Hour))) }
