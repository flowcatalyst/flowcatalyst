package usage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// StatementStatus is where a statement stands.
type StatementStatus string

// The statuses. OPEN: computed when read, it still changes. CLOSING: its period is closed and the
// close job has not written this client's statement yet (it reads as it will be written). CLOSED:
// written, it never changes.
const (
	StatementOpen    StatementStatus = "OPEN"
	StatementClosing StatementStatus = "CLOSING"
	StatementClosed  StatementStatus = "CLOSED"
)

// Line is a statement's line: one meter's month counter and adjustments for the client.
type Line struct {
	MeterID, ApplicationID, ApplicationCode, Subdomain string
	MeterCode, MeterName, Unit                         string
	Quantity, Entries, LateQuantity, LateEntries       int64
	AdjustmentQuantity, Adjustments                    int64
}

// Statement is what one client used in one calendar month (UTC).
type Statement struct {
	// ID is empty unless the statement is CLOSED.
	ID       string
	ClientID string
	Period   time.Time
	Status   StatementStatus
	ClosedAt *time.Time
	Lines    []Line
}

// StatementRow is a closed statement as the list shows it.
type StatementRow struct {
	ID, ClientID, ClientIdentifier, ClientName string
	Period, ClosedAt                           time.Time
	Lines                                      int64
}

// Statements reads statements and adjustments, and writes what the close job writes.
type Statements struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// NewStatements wires the store.
func NewStatements(pool *pgxpool.Pool) *Statements {
	return &Statements{pool: pool, q: dbq.New(pool)}
}

// Read returns a client's statement of period (a month start) at now: the closed one when it is
// written, else the lines computed from the counters and adjustments. Nil when the period has not
// started, or is closed and the client had nothing in it.
func (s *Statements) Read(ctx context.Context, clientID string, period, now time.Time) (*Statement, error) {
	period = MonthStart(period)
	if period.After(MonthStart(now)) {
		return nil, nil
	}
	st, err := s.q.UsageStatementFind(ctx, dbq.UsageStatementFindParams{ClientID: clientID, Period: period})
	switch {
	case err == nil:
		rows, err := s.q.UsageStatementLines(ctx, st.ID)
		if err != nil {
			return nil, fmt.Errorf("usage_statement_lines: %w", err)
		}
		lines := make([]Line, 0, len(rows))
		for _, r := range rows {
			lines = append(lines, Line{
				MeterID: r.MeterID, ApplicationID: r.ApplicationID, ApplicationCode: r.ApplicationCode, Subdomain: r.Subdomain,
				MeterCode: r.MeterCode, MeterName: r.MeterName, Unit: r.Unit, Quantity: r.Quantity, Entries: r.Entries,
				LateQuantity: r.LateQuantity, LateEntries: r.LateEntries, AdjustmentQuantity: r.AdjustmentQuantity, Adjustments: r.Adjustments,
			})
		}
		closedAt := st.ClosedAt
		return &Statement{ID: st.ID, ClientID: clientID, Period: period, Status: StatementClosed, ClosedAt: &closedAt, Lines: lines}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("usage_statements: %w", err)
	}
	lines, err := s.compute(ctx, clientID, period)
	if err != nil {
		return nil, err
	}
	status := StatementOpen
	if _, err := s.q.UsagePeriodFind(ctx, period); err == nil {
		status = StatementClosing
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("usage_periods: %w", err)
	}
	if status == StatementClosing && len(lines) == 0 {
		return nil, nil
	}
	return &Statement{ClientID: clientID, Period: period, Status: status, Lines: lines}, nil
}

func (s *Statements) compute(ctx context.Context, clientID string, period time.Time) ([]Line, error) {
	rows, err := s.q.UsageStatementCompute(ctx, dbq.UsageStatementComputeParams{ClientID: clientID, Period: period})
	if err != nil {
		return nil, fmt.Errorf("usage statement compute: %w", err)
	}
	lines := make([]Line, 0, len(rows))
	for _, r := range rows {
		lines = append(lines, Line{
			MeterID: r.MeterID, ApplicationID: r.ApplicationID, ApplicationCode: r.ApplicationCode, Subdomain: r.Subdomain,
			MeterCode: r.MeterCode, MeterName: r.MeterName, Unit: r.Unit, Quantity: r.Quantity, Entries: r.Entries,
			LateQuantity: r.LateQuantity, LateEntries: r.LateEntries, AdjustmentQuantity: r.AdjustmentQuantity, Adjustments: r.Adjustments,
		})
	}
	return lines, nil
}

// List lists closed statements (at most 1000), newest first, filtered by client and period when
// given.
func (s *Statements) List(ctx context.Context, clientID *string, period *time.Time) ([]StatementRow, error) {
	rows, err := s.q.UsageStatementList(ctx, dbq.UsageStatementListParams{ClientID: clientID, Period: period})
	if err != nil {
		return nil, fmt.Errorf("usage_statements list: %w", err)
	}
	out := make([]StatementRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, StatementRow{
			ID: r.ID, ClientID: r.ClientID, ClientIdentifier: r.ClientIdentifier, ClientName: r.ClientName,
			Period: r.Period, ClosedAt: r.ClosedAt, Lines: r.Lines,
		})
	}
	return out, nil
}

// ── the close job's writes ──────────────────────────────────────────────

// ClosedStatement is the aggregate the close operation writes: the statement row, and its lines
// copied from the counters and adjustments in the same transaction.
type ClosedStatement struct {
	ID       string
	ClientID string
	Period   time.Time
	ClosedAt time.Time
	// Lines is the number of lines, known from the computation before the write.
	Lines int
}

// IDStr satisfies usecase.HasID.
func (c ClosedStatement) IDStr() string { return c.ID }

// NewClosedStatement starts the statement of a client and period.
func NewClosedStatement(clientID string, period, now time.Time) *ClosedStatement {
	return &ClosedStatement{ID: tsid.Generate(tsid.UsageStatement), ClientID: clientID, Period: MonthStart(period), ClosedAt: now.UTC()}
}

// Compute reads the lines a client's statement of period would have now.
func (s *Statements) Compute(ctx context.Context, clientID string, period time.Time) ([]Line, error) {
	return s.compute(ctx, clientID, MonthStart(period))
}

// Persist implements usecasepgx.Persist[ClosedStatement]: the row (unique per client and
// period: a second close of the same one fails and changes nothing) and its lines.
func (s *Statements) Persist(ctx context.Context, c *ClosedStatement, tx *usecasepgx.DbTx) error {
	q := s.q.WithTx(tx.Inner())
	if err := q.UsageStatementInsert(ctx, dbq.UsageStatementInsertParams{ID: c.ID, ClientID: c.ClientID, Period: c.Period, ClosedAt: c.ClosedAt}); err != nil {
		return fmt.Errorf("usage_statements insert: %w", err)
	}
	if _, err := q.UsageStatementLinesCopy(ctx, dbq.UsageStatementLinesCopyParams{StatementID: c.ID, ClientID: c.ClientID, Period: c.Period}); err != nil {
		return fmt.Errorf("usage_statement_lines copy: %w", err)
	}
	return nil
}

// Delete implements usecasepgx.Persist[ClosedStatement]: a closed statement never changes.
func (s *Statements) Delete(context.Context, *ClosedStatement, *usecasepgx.DbTx) error {
	return errors.New("usage_statements: a closed statement is never deleted")
}

// MarkClosed records period as closed, holding the close lock exclusively: every ingest that
// could still count into it has committed, and every later one reads it closed.
func (s *Statements) MarkClosed(ctx context.Context, period, now time.Time) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.UsageCloseLockExclusive(ctx); err != nil {
			return err
		}
		return q.UsagePeriodMarkClosed(ctx, dbq.UsagePeriodMarkClosedParams{Period: MonthStart(period), ClosedAt: now.UTC()})
	})
}

// IsClosed reports whether period has been closed.
func (s *Statements) IsClosed(ctx context.Context, period time.Time) (bool, error) {
	_, err := s.q.UsagePeriodFind(ctx, MonthStart(period))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	}
	return false, fmt.Errorf("usage_periods: %w", err)
}

// Incomplete lists the closed periods whose statements are not all written.
func (s *Statements) Incomplete(ctx context.Context) ([]time.Time, error) {
	return s.q.UsagePeriodsIncomplete(ctx)
}

// ClientsToClose lists the clients with usage or an adjustment in period and no statement.
func (s *Statements) ClientsToClose(ctx context.Context, period time.Time) ([]string, error) {
	return s.q.UsageClientsToClose(ctx, MonthStart(period))
}

// MarkComplete records that every statement of period is written.
func (s *Statements) MarkComplete(ctx context.Context, period time.Time) error {
	return s.q.UsagePeriodMarkComplete(ctx, MonthStart(period))
}

// ── adjustments ──────────────────────────────────────────────────────────

// MaxAdjustment bounds an adjustment's quantity either way.
const MaxAdjustment int64 = 1_000_000_000_000

// Adjustment is an operator's correction of a client's usage on a meter: a new record, never an
// edit. It lands on Period's statement (an open one) and changes statements only, never counters.
type Adjustment struct {
	ID            string
	ClientID      string
	MeterID       string
	ApplicationID string
	Quantity      int64
	Reason        string
	Period        time.Time
	ForPeriod     *time.Time
	CreatedAt     time.Time
	CreatedBy     string
}

// IDStr satisfies usecase.HasID.
func (a Adjustment) IDStr() string { return a.ID }

// NewAdjustmentID generates an adjustment id.
func NewAdjustmentID() string { return tsid.Generate(tsid.UsageAdjustment) }

// AdjustmentRow is an adjustment as the list shows it.
type AdjustmentRow struct {
	Adjustment
	MeterCode, MeterUnit, ClientIdentifier string
}

// Adjustments is the Postgres-backed adjustment repository.
type Adjustments struct{ q *dbq.Queries }

// NewAdjustments wires the repository.
func NewAdjustments(pool *pgxpool.Pool) *Adjustments { return &Adjustments{q: dbq.New(pool)} }

// CodePeriodClosed refuses an adjustment whose period closed between the decision and the write.
const CodePeriodClosed = "PERIOD_CLOSED"

// Persist implements usecasepgx.Persist[Adjustment]. It holds the close lock shared, and refuses
// (409 PERIOD_CLOSED) when the period it lands on closed meanwhile: a closed statement never
// changes.
func (r *Adjustments) Persist(ctx context.Context, a *Adjustment, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	if err := q.UsageCloseLockShared(ctx); err != nil {
		return fmt.Errorf("usage close lock: %w", err)
	}
	closed, err := q.UsageClosedThrough(ctx)
	if err != nil {
		return fmt.Errorf("usage closed periods: %w", err)
	}
	if !a.Period.After(closed) {
		return usecase.Conflict(CodePeriodClosed, "the period "+Period(a.Period)+" closed meanwhile; record the adjustment again")
	}
	err = q.UsageAdjustmentInsert(ctx, dbq.UsageAdjustmentInsertParams{
		ID: a.ID, ClientID: a.ClientID, MeterID: a.MeterID, ApplicationID: a.ApplicationID, Quantity: a.Quantity,
		Reason: a.Reason, Period: a.Period, ForPeriod: a.ForPeriod, CreatedAt: a.CreatedAt, CreatedBy: a.CreatedBy,
	})
	if err != nil {
		return fmt.Errorf("usage_adjustments insert: %w", err)
	}
	return nil
}

// Delete implements usecasepgx.Persist[Adjustment]: an adjustment is never deleted; a correction
// of it is another adjustment.
func (r *Adjustments) Delete(context.Context, *Adjustment, *usecasepgx.DbTx) error {
	return errors.New("usage_adjustments: an adjustment is never deleted")
}

// List lists adjustments (at most 1000), newest first, filtered by client and period when given.
func (r *Adjustments) List(ctx context.Context, clientID *string, period *time.Time) ([]AdjustmentRow, error) {
	rows, err := r.q.UsageAdjustmentList(ctx, dbq.UsageAdjustmentListParams{ClientID: clientID, Period: period})
	if err != nil {
		return nil, fmt.Errorf("usage_adjustments list: %w", err)
	}
	out := make([]AdjustmentRow, 0, len(rows))
	for _, x := range rows {
		out = append(out, AdjustmentRow{
			ID: x.ID, ClientID: x.ClientID, MeterID: x.MeterID, ApplicationID: x.ApplicationID, Quantity: x.Quantity,
			Reason: x.Reason, Period: x.Period, ForPeriod: x.ForPeriod, CreatedAt: x.CreatedAt, CreatedBy: x.CreatedBy,
			MeterCode: x.MeterCode, MeterUnit: x.MeterUnit, ClientIdentifier: x.ClientIdentifier,
		})
	}
	return out, nil
}
