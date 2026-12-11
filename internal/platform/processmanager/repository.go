package processmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Repository manages persistence for Process Scenarios, Managers, Versions,
// Bindings, Instances, Transitions, Seen Events, and active Correlations.
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository constructs a Postgres-backed processmanager repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Pool exposes the underlying pgxpool for transactional coordination.
func (r *Repository) Pool() *pgxpool.Pool { return r.pool }

// AdvisoryLockKey hashes an arbitrary composite key to a stable int64 for pg_advisory_xact_lock.
func AdvisoryLockKey(parts ...string) int64 {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return int64(h.Sum64())
}

// LockTx acquires a transaction-scoped PostgreSQL advisory lock.
func LockTx(ctx context.Context, tx pgx.Tx, parts ...string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, AdvisoryLockKey(parts...))
	return err
}

// --- Scenarios ---

func (r *Repository) UpsertScenario(ctx context.Context, sc *Scenario) error {
	return r.UpsertScenarioTx(ctx, nil, sc)
}

func (r *Repository) UpsertScenarioTx(ctx context.Context, tx pgx.Tx, sc *Scenario) error {
	if sc.ID == "" {
		sc.ID = tsid.Generate(tsid.ProcessScenario)
	}
	if sc.InputEventTypes == nil {
		sc.InputEventTypes = []string{}
	}
	if sc.AllowedDispatchCodes == nil {
		sc.AllowedDispatchCodes = []string{}
	}
	if sc.Source == "" {
		sc.Source = SourceCode
	}
	now := time.Now().UTC()
	if sc.CreatedAt.IsZero() {
		sc.CreatedAt = now
	}
	sc.UpdatedAt = now

	const q = `
		INSERT INTO pm_scenarios (
			id, code, application_id, application_code, name, description,
			input_event_types, allowed_dispatch_codes, default_manager_code,
			source, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (code) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			input_event_types = EXCLUDED.input_event_types,
			allowed_dispatch_codes = EXCLUDED.allowed_dispatch_codes,
			default_manager_code = EXCLUDED.default_manager_code,
			source = EXCLUDED.source,
			updated_at = EXCLUDED.updated_at
		RETURNING id, created_at, updated_at`

	var row pgx.Row
	if tx != nil {
		row = tx.QueryRow(ctx, q, sc.ID, sc.Code, sc.ApplicationID, sc.ApplicationCode, sc.Name, sc.Description,
			sc.InputEventTypes, sc.AllowedDispatchCodes, sc.DefaultManagerCode, string(sc.Source), sc.CreatedAt, sc.UpdatedAt)
	} else {
		row = r.pool.QueryRow(ctx, q, sc.ID, sc.Code, sc.ApplicationID, sc.ApplicationCode, sc.Name, sc.Description,
			sc.InputEventTypes, sc.AllowedDispatchCodes, sc.DefaultManagerCode, string(sc.Source), sc.CreatedAt, sc.UpdatedAt)
	}
	return row.Scan(&sc.ID, &sc.CreatedAt, &sc.UpdatedAt)
}

func (r *Repository) FindScenarioByCode(ctx context.Context, code string) (*Scenario, error) {
	const q = `
		SELECT id, code, application_id, application_code, name, description,
		       input_event_types, allowed_dispatch_codes, default_manager_code,
		       source, created_at, updated_at
		FROM pm_scenarios WHERE code = $1`
	var sc Scenario
	var src string
	err := r.pool.QueryRow(ctx, q, code).Scan(
		&sc.ID, &sc.Code, &sc.ApplicationID, &sc.ApplicationCode, &sc.Name, &sc.Description,
		&sc.InputEventTypes, &sc.AllowedDispatchCodes, &sc.DefaultManagerCode,
		&src, &sc.CreatedAt, &sc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	parsed, ok := ParseSource(src)
	if !ok {
		return nil, fmt.Errorf("invalid pm_scenarios.source %q", src)
	}
	sc.Source = parsed
	return &sc, nil
}

func (r *Repository) ListScenarios(ctx context.Context, appCode string) ([]Scenario, error) {
	q := `
		SELECT id, code, application_id, application_code, name, description,
		       input_event_types, allowed_dispatch_codes, default_manager_code,
		       source, created_at, updated_at
		FROM pm_scenarios`
	var args []any
	if appCode != "" {
		q += ` WHERE application_code = $1`
		args = append(args, appCode)
	}
	q += ` ORDER BY code ASC`
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scenario
	for rows.Next() {
		var sc Scenario
		var src string
		if err := rows.Scan(
			&sc.ID, &sc.Code, &sc.ApplicationID, &sc.ApplicationCode, &sc.Name, &sc.Description,
			&sc.InputEventTypes, &sc.AllowedDispatchCodes, &sc.DefaultManagerCode,
			&src, &sc.CreatedAt, &sc.UpdatedAt,
		); err != nil {
			return nil, err
		}
		parsed, ok := ParseSource(src)
		if !ok {
			return nil, fmt.Errorf("invalid pm_scenarios.source %q", src)
		}
		sc.Source = parsed
		out = append(out, sc)
	}
	return out, rows.Err()
}

// --- Managers & Versions ---

// RegisterManagerVersion validates g, generates deterministic Mermaid, upserts pm_managers,
// inserts a new pm_versions row when the graph checksum changed (or on first create),
// and advances live_version atomically.
func (r *Repository) RegisterManagerVersion(ctx context.Context, mgr *Manager, g Graph, fnVersion *int) (*Version, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ver, err := r.RegisterManagerVersionTx(ctx, tx, mgr, g, fnVersion)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return ver, nil
}

func (r *Repository) RegisterManagerVersionTx(ctx context.Context, tx pgx.Tx, mgr *Manager, g Graph, fnVersion *int) (*Version, error) {
	g.Normalize()
	if err := g.Validate(); err != nil {
		return nil, err
	}
	checksum, err := g.Checksum()
	if err != nil {
		return nil, err
	}
	graphBytes, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	mermaid := GenerateMermaid(g)

	if mgr.ID == "" {
		mgr.ID = tsid.Generate(tsid.ProcessManager)
	}
	if mgr.Code == "" {
		mgr.Code = g.Code
	}
	if mgr.Name == "" {
		mgr.Name = g.Name
	}
	if g.Description != "" && mgr.Description == nil {
		d := g.Description
		mgr.Description = &d
	}
	if g.ScenarioCode != "" && mgr.ScenarioCode == nil {
		sc := g.ScenarioCode
		mgr.ScenarioCode = &sc
	}
	if mgr.Availability == "" {
		mgr.Availability = g.Availability
	}
	if mgr.ScopedClientIDs == nil {
		mgr.ScopedClientIDs = []string{}
	}
	if mgr.ApplicationType == "" {
		mgr.ApplicationType = "APPLICATION"
	}
	if mgr.Status == "" {
		mgr.Status = ManagerActive
	}
	now := time.Now().UTC()
	if mgr.CreatedAt.IsZero() {
		mgr.CreatedAt = now
	}
	mgr.UpdatedAt = now

	// Upsert manager row.
	const upsertMgr = `
		INSERT INTO pm_managers (
			id, code, application_id, application_code, application_type,
			scenario_code, availability, scoped_client_ids, executor_kind,
			function_id, function_address, endpoint_path, connection_code,
			live_version, status, name, description, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT (code) DO UPDATE SET
			scenario_code = EXCLUDED.scenario_code,
			availability = EXCLUDED.availability,
			scoped_client_ids = EXCLUDED.scoped_client_ids,
			executor_kind = EXCLUDED.executor_kind,
			function_id = EXCLUDED.function_id,
			function_address = EXCLUDED.function_address,
			endpoint_path = EXCLUDED.endpoint_path,
			connection_code = EXCLUDED.connection_code,
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			updated_at = EXCLUDED.updated_at
		RETURNING id, live_version, created_at`

	var existingLive int
	if err := tx.QueryRow(ctx, upsertMgr,
		mgr.ID, mgr.Code, mgr.ApplicationID, mgr.ApplicationCode, mgr.ApplicationType,
		mgr.ScenarioCode, string(mgr.Availability), mgr.ScopedClientIDs, string(mgr.ExecutorKind),
		mgr.FunctionID, mgr.FunctionAddress, mgr.EndpointPath, mgr.ConnectionCode,
		1, string(mgr.Status), mgr.Name, mgr.Description, mgr.CreatedAt, mgr.UpdatedAt,
	).Scan(&mgr.ID, &existingLive, &mgr.CreatedAt); err != nil {
		return nil, err
	}

	// Check latest stored version checksum.
	var latestID, latestChecksum, latestMermaid string
	var latestNum int
	var latestFnVer *int
	var latestGraph []byte
	var latestCreated time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, version, function_version, graph, mermaid, checksum, created_at
		FROM pm_versions WHERE manager_id = $1 ORDER BY version DESC LIMIT 1`, mgr.ID).
		Scan(&latestID, &latestNum, &latestFnVer, &latestGraph, &latestMermaid, &latestChecksum, &latestCreated)

	if err == nil && latestChecksum == checksum && intPtrEq(latestFnVer, fnVersion) {
		mgr.LiveVersion = latestNum
		if _, err := tx.Exec(ctx, `UPDATE pm_managers SET live_version = $2, updated_at = $3 WHERE id = $1`,
			mgr.ID, latestNum, now); err != nil {
			return nil, err
		}
		return &Version{
			ID: latestID, ManagerID: mgr.ID, Version: latestNum, FunctionVersion: latestFnVer,
			GraphRaw: latestGraph, Graph: g, Mermaid: latestMermaid, Checksum: latestChecksum, CreatedAt: latestCreated,
		}, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	nextVer := latestNum + 1
	ver := &Version{
		ID:              tsid.Generate(tsid.ProcessManagerVersion),
		ManagerID:       mgr.ID,
		Version:         nextVer,
		FunctionVersion: fnVersion,
		GraphRaw:        graphBytes,
		Graph:           g,
		Mermaid:         mermaid,
		Checksum:        checksum,
		CreatedAt:       now,
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO pm_versions (id, manager_id, version, function_version, graph, mermaid, checksum, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		ver.ID, ver.ManagerID, ver.Version, ver.FunctionVersion, ver.GraphRaw, ver.Mermaid, ver.Checksum, ver.CreatedAt,
	); err != nil {
		return nil, err
	}
	mgr.LiveVersion = nextVer
	if _, err := tx.Exec(ctx, `UPDATE pm_managers SET live_version = $2, updated_at = $3 WHERE id = $1`,
		mgr.ID, nextVer, now); err != nil {
		return nil, err
	}
	return ver, nil
}

func intPtrEq(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func scanManager(row pgx.Row) (*Manager, error) {
	var m Manager
	var avail, execKind, status string
	err := row.Scan(
		&m.ID, &m.Code, &m.ApplicationID, &m.ApplicationCode, &m.ApplicationType,
		&m.ScenarioCode, &avail, &m.ScopedClientIDs, &execKind,
		&m.FunctionID, &m.FunctionAddress, &m.EndpointPath, &m.ConnectionCode,
		&m.LiveVersion, &status, &m.Name, &m.Description, &m.CreatedAt, &m.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ok bool
	if m.Availability, ok = ParseAvailability(avail); !ok {
		return nil, fmt.Errorf("invalid pm_managers.availability %q", avail)
	}
	if m.ExecutorKind, ok = ParseExecutorKind(execKind); !ok {
		return nil, fmt.Errorf("invalid pm_managers.executor_kind %q", execKind)
	}
	if m.Status, ok = ParseManagerStatus(status); !ok {
		return nil, fmt.Errorf("invalid pm_managers.status %q", status)
	}
	return &m, nil
}

const managerCols = `
	id, code, application_id, application_code, application_type,
	scenario_code, availability, scoped_client_ids, executor_kind,
	function_id, function_address, endpoint_path, connection_code,
	live_version, status, name, description, created_at, updated_at`

func (r *Repository) FindManagerByID(ctx context.Context, id string) (*Manager, error) {
	return scanManager(r.pool.QueryRow(ctx, `SELECT `+managerCols+` FROM pm_managers WHERE id = $1`, id))
}

func (r *Repository) FindManagerByCode(ctx context.Context, code string) (*Manager, error) {
	return scanManager(r.pool.QueryRow(ctx, `SELECT `+managerCols+` FROM pm_managers WHERE code = $1`, code))
}

func (r *Repository) ListManagers(ctx context.Context, appCode, scenarioCode string) ([]Manager, error) {
	var conds []string
	var args []any
	if appCode != "" {
		args = append(args, appCode)
		conds = append(conds, fmt.Sprintf("application_code = $%d", len(args)))
	}
	if scenarioCode != "" {
		args = append(args, scenarioCode)
		conds = append(conds, fmt.Sprintf("scenario_code = $%d", len(args)))
	}
	q := `SELECT ` + managerCols + ` FROM pm_managers`
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY code ASC`
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Manager
	for rows.Next() {
		m, err := scanManager(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (r *Repository) GetVersion(ctx context.Context, managerID string, version int) (*Version, error) {
	return r.getVersionQ(ctx, r.pool, managerID, version)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *Repository) getVersionQ(ctx context.Context, q queryRower, managerID string, version int) (*Version, error) {
	var v Version
	err := q.QueryRow(ctx, `
		SELECT id, manager_id, version, function_version, graph, mermaid, checksum, created_at
		FROM pm_versions WHERE manager_id = $1 AND version = $2`, managerID, version).
		Scan(&v.ID, &v.ManagerID, &v.Version, &v.FunctionVersion, &v.GraphRaw, &v.Mermaid, &v.Checksum, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(v.GraphRaw, &v.Graph); err != nil {
		return nil, fmt.Errorf("decode pm_versions.graph: %w", err)
	}
	v.Graph.Normalize()
	return &v, nil
}

// --- Scenario Bindings & Candidates ---

func (r *Repository) SetScenarioBinding(ctx context.Context, clientID, scenarioCode, managerCode, actor string) (*ScenarioBinding, error) {
	sc, err := r.FindScenarioByCode(ctx, scenarioCode)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, fmt.Errorf("scenario %q not found", scenarioCode)
	}
	mgr, err := r.FindManagerByCode(ctx, managerCode)
	if err != nil {
		return nil, err
	}
	if mgr == nil {
		return nil, fmt.Errorf("process manager %q not found", managerCode)
	}
	if mgr.ScenarioCode == nil || *mgr.ScenarioCode != sc.Code {
		return nil, fmt.Errorf("process manager %q does not implement scenario %q", managerCode, scenarioCode)
	}
	if !mgr.VisibleToClient(clientID) {
		return nil, fmt.Errorf("process manager %q is not available to client %q", managerCode, clientID)
	}

	now := time.Now().UTC()
	var actorPtr *string
	if actor != "" {
		actorPtr = &actor
	}
	const q = `
		INSERT INTO pm_scenario_bindings (client_id, scenario_id, manager_id, bound_by, bound_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$5)
		ON CONFLICT (client_id, scenario_id) DO UPDATE SET
			manager_id = EXCLUDED.manager_id,
			bound_by = EXCLUDED.bound_by,
			bound_at = EXCLUDED.bound_at,
			updated_at = EXCLUDED.updated_at
		RETURNING client_id, scenario_id, manager_id, bound_by, bound_at, updated_at`
	var b ScenarioBinding
	if err := r.pool.QueryRow(ctx, q, clientID, sc.ID, mgr.ID, actorPtr, now).
		Scan(&b.ClientID, &b.ScenarioID, &b.ManagerID, &b.BoundBy, &b.BoundAt, &b.UpdatedAt); err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *Repository) ClearScenarioBinding(ctx context.Context, clientID, scenarioCode string) error {
	sc, err := r.FindScenarioByCode(ctx, scenarioCode)
	if err != nil || sc == nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `DELETE FROM pm_scenario_bindings WHERE client_id = $1 AND scenario_id = $2`, clientID, sc.ID)
	return err
}

func (r *Repository) GetScenarioBinding(ctx context.Context, clientID, scenarioID string) (*ScenarioBinding, error) {
	var b ScenarioBinding
	err := r.pool.QueryRow(ctx, `
		SELECT client_id, scenario_id, manager_id, bound_by, bound_at, updated_at
		FROM pm_scenario_bindings WHERE client_id = $1 AND scenario_id = $2`, clientID, scenarioID).
		Scan(&b.ClientID, &b.ScenarioID, &b.ManagerID, &b.BoundBy, &b.BoundAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// ResolveActiveManagerForScenario returns the Manager that should start new instances
// for (clientID, scenarioCode): explicit client binding if set, else Scenario's defaultManagerCode.
func (r *Repository) ResolveActiveManagerForScenario(ctx context.Context, clientID, scenarioCode string) (*Manager, error) {
	sc, err := r.FindScenarioByCode(ctx, scenarioCode)
	if err != nil || sc == nil {
		return nil, err
	}
	binding, err := r.GetScenarioBinding(ctx, clientID, sc.ID)
	if err != nil {
		return nil, err
	}
	if binding != nil {
		m, err := r.FindManagerByID(ctx, binding.ManagerID)
		if err != nil {
			return nil, err
		}
		if m != nil && m.Status == ManagerActive && m.VisibleToClient(clientID) {
			return m, nil
		}
	}
	if sc.DefaultManagerCode != nil && *sc.DefaultManagerCode != "" {
		m, err := r.FindManagerByCode(ctx, *sc.DefaultManagerCode)
		if err != nil {
			return nil, err
		}
		if m != nil && m.Status == ManagerActive && m.VisibleToClient(clientID) {
			return m, nil
		}
	}
	return nil, nil
}

// ListScenarioCandidates returns all selectable flows for (scenarioCode, clientID)
// along with active binding status and active draining counts on previous flows.
func (r *Repository) ListScenarioCandidates(ctx context.Context, scenarioCode, clientID string) (*ScenarioCandidatesResponse, error) {
	sc, err := r.FindScenarioByCode(ctx, scenarioCode)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, nil
	}
	binding, err := r.GetScenarioBinding(ctx, clientID, sc.ID)
	if err != nil {
		return nil, err
	}
	allMgrs, err := r.ListManagers(ctx, "", sc.Code)
	if err != nil {
		return nil, err
	}

	var activeMgrID, activeCode string
	isDefault := true
	if binding != nil {
		activeMgrID = binding.ManagerID
		isDefault = false
	}

	var candidates []Candidate
	for _, m := range allMgrs {
		if !m.VisibleToClient(clientID) {
			continue
		}
		if binding == nil && sc.DefaultManagerCode != nil && m.Code == *sc.DefaultManagerCode {
			activeMgrID = m.ID
			activeCode = m.Code
		}
		if binding != nil && m.ID == binding.ManagerID {
			activeCode = m.Code
		}
		scope := ScopeShared
		if sc.DefaultManagerCode != nil && m.Code == *sc.DefaultManagerCode {
			scope = ScopeDefault
		} else if m.Availability == AvailabilityClientScoped {
			scope = ScopeClientCustom
		}
		mermaid := ""
		if v, err := r.GetVersion(ctx, m.ID, m.LiveVersion); err == nil && v != nil {
			mermaid = v.Mermaid
		}
		candidates = append(candidates, Candidate{
			ManagerID:        m.ID,
			ManagerCode:      m.Code,
			Name:             m.Name,
			Description:      m.Description,
			OwnerApplication: m.ApplicationCode,
			OwnerAppType:     m.ApplicationType,
			ExecutorKind:     m.ExecutorKind,
			Scope:            scope,
			LiveVersion:      m.LiveVersion,
			Active:           m.ID == activeMgrID,
			Mermaid:          mermaid,
		})
	}

	// Count active in-flight instances per manager for this (client, scenario) that are draining.
	rows, err := r.pool.Query(ctx, `
		SELECT manager_id, manager_code, COUNT(*)
		FROM pm_instances
		WHERE client_id = $1 AND scenario_code = $2 AND status = 'ACTIVE'
		GROUP BY manager_id, manager_code
		ORDER BY manager_code ASC`, clientID, sc.Code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var draining []DrainingCount
	for rows.Next() {
		var d DrainingCount
		if err := rows.Scan(&d.ManagerID, &d.ManagerCode, &d.ActiveInstances); err != nil {
			return nil, err
		}
		if d.ManagerID != activeMgrID {
			draining = append(draining, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	resp := &ScenarioCandidatesResponse{
		Scenario:        *sc,
		ClientID:        clientID,
		ActiveManagerID: activeMgrID,
		ActiveCode:      activeCode,
		IsDefault:       isDefault,
		Draining:        draining,
		Candidates:      candidates,
	}
	if binding != nil {
		resp.BoundBy = binding.BoundBy
		bt := binding.BoundAt
		resp.BoundAt = &bt
	}
	return resp, nil
}

// --- Instances, Correlations, Transitions ---

// InstanceFilter filters ListInstances queries.
type InstanceFilter struct {
	ClientID       string
	ManagerCode    string
	ScenarioCode   string
	Status         InstanceStatus
	CorrelationKey string // optional "key=value" or bare value
	Limit          int
	Offset         int
}

const instanceCols = `
	id, created_at, client_id, manager_id, manager_code, manager_version,
	scenario_code, status, current_state, stage, state_version, transitions,
	correlation_id, start_traceparent, flags, data, attributes,
	wake_at, deadline_at, error_code, error_message,
	purge_when_finished, purged_at, updated_at, finished_at`

func scanInstance(row pgx.Row) (*Instance, error) {
	var inst Instance
	var status string
	err := row.Scan(
		&inst.ID, &inst.CreatedAt, &inst.ClientID, &inst.ManagerID, &inst.ManagerCode, &inst.ManagerVersion,
		&inst.ScenarioCode, &status, &inst.CurrentState, &inst.Stage, &inst.StateVersion, &inst.Transitions,
		&inst.CorrelationID, &inst.StartTraceparent, &inst.Flags, &inst.Data, &inst.Attributes,
		&inst.WakeAt, &inst.DeadlineAt, &inst.ErrorCode, &inst.ErrorMessage,
		&inst.PurgeWhenFinished, &inst.PurgedAt, &inst.UpdatedAt, &inst.FinishedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ok bool
	if inst.Status, ok = ParseInstanceStatus(status); !ok {
		return nil, fmt.Errorf("invalid pm_instances.status %q", status)
	}
	return &inst, nil
}

func (r *Repository) FindInstanceByID(ctx context.Context, id string) (*Instance, error) {
	return scanInstance(r.pool.QueryRow(ctx, `SELECT `+instanceCols+` FROM pm_instances WHERE id = $1 LIMIT 1`, id))
}

func (r *Repository) ListInstances(ctx context.Context, f InstanceFilter) ([]Instance, int64, error) {
	var conds []string
	var args []any
	if f.ClientID != "" {
		args = append(args, f.ClientID)
		conds = append(conds, fmt.Sprintf("i.client_id = $%d", len(args)))
	}
	if f.ManagerCode != "" {
		args = append(args, f.ManagerCode)
		conds = append(conds, fmt.Sprintf("i.manager_code = $%d", len(args)))
	}
	if f.ScenarioCode != "" {
		args = append(args, f.ScenarioCode)
		conds = append(conds, fmt.Sprintf("i.scenario_code = $%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, string(f.Status))
		conds = append(conds, fmt.Sprintf("i.status = $%d", len(args)))
	}
	if f.CorrelationKey != "" {
		if k, v, hasEq := strings.Cut(f.CorrelationKey, "="); hasEq {
			args = append(args, k, v)
			conds = append(conds, fmt.Sprintf(
				`EXISTS (SELECT 1 FROM pm_correlations c WHERE c.instance_id = i.id AND c.key_name = $%d AND c.key_value = $%d)`,
				len(args)-1, len(args)))
		} else {
			args = append(args, f.CorrelationKey)
			conds = append(conds, fmt.Sprintf(
				`(i.correlation_id = $%d OR EXISTS (SELECT 1 FROM pm_correlations c WHERE c.instance_id = i.id AND c.key_value = $%d))`,
				len(args), len(args)))
		}
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM pm_instances i`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	q := `SELECT ` + instanceCols + ` FROM pm_instances i` + where +
		fmt.Sprintf(` ORDER BY i.created_at DESC, i.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args))
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Instance
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *inst)
	}
	return out, total, rows.Err()
}

func (r *Repository) ListTransitions(ctx context.Context, instanceID string) ([]Transition, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT instance_id, seq, created_at, client_id, trigger_kind,
		       trigger_event_id, trigger_event_type, from_state, to_state, outcome,
		       issued_dispatch_job_ids, issued_event_ids, bound_keys,
		       error_code, error_message, actor_id, started_at, finished_at, duration_ms
		FROM pm_transitions
		WHERE instance_id = $1
		ORDER BY seq ASC`, instanceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transition
	for rows.Next() {
		var tr Transition
		var tk string
		if err := rows.Scan(
			&tr.InstanceID, &tr.Seq, &tr.CreatedAt, &tr.ClientID, &tk,
			&tr.TriggerEventID, &tr.TriggerEventType, &tr.FromState, &tr.ToState, &tr.Outcome,
			&tr.IssuedDispatchJobIDs, &tr.IssuedEventIDs, &tr.BoundKeys,
			&tr.ErrorCode, &tr.ErrorMessage, &tr.ActorID, &tr.StartedAt, &tr.FinishedAt, &tr.DurationMs,
		); err != nil {
			return nil, err
		}
		parsed, ok := ParseTriggerKind(tk)
		if !ok {
			return nil, fmt.Errorf("invalid pm_transitions.trigger_kind %q", tk)
		}
		tr.TriggerKind = parsed
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (r *Repository) ListCorrelationsForInstance(ctx context.Context, instanceID string) ([]Correlation, error) {
	return r.listCorrelationsQ(ctx, r.pool, instanceID)
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (r *Repository) listCorrelationsQ(ctx context.Context, q queryer, instanceID string) ([]Correlation, error) {
	rows, err := q.Query(ctx, `
		SELECT client_id, manager_id, key_name, key_value, instance_id, instance_created_at, created_at
		FROM pm_correlations
		WHERE instance_id = $1
		ORDER BY key_name ASC, key_value ASC`, instanceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Correlation
	for rows.Next() {
		var c Correlation
		if err := rows.Scan(&c.ClientID, &c.ManagerID, &c.KeyName, &c.KeyValue, &c.InstanceID, &c.InstanceCreatedAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FindCorrelation looks up an active instance by (clientID, managerID, keyName, keyValue).
func (r *Repository) FindCorrelationTx(ctx context.Context, tx pgx.Tx, clientID, managerID, keyName, keyValue string) (*Correlation, error) {
	var c Correlation
	err := tx.QueryRow(ctx, `
		SELECT client_id, manager_id, key_name, key_value, instance_id, instance_created_at, created_at
		FROM pm_correlations
		WHERE client_id = $1 AND manager_id = $2 AND key_name = $3 AND key_value = $4`,
		clientID, managerID, keyName, keyValue).
		Scan(&c.ClientID, &c.ManagerID, &c.KeyName, &c.KeyValue, &c.InstanceID, &c.InstanceCreatedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}
