package processmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// IncomingEvent is an event delivered to the Process Manager Coordinator.
type IncomingEvent struct {
	EventID       string          `json:"eventId"`
	EventType     string          `json:"eventType"`
	ClientID      string          `json:"clientId"`
	ClientCode    string          `json:"clientCode,omitempty"`
	CorrelationID string          `json:"correlationId,omitempty"`
	Traceparent   string          `json:"traceparent,omitempty"`
	OccurredAt    time.Time       `json:"occurredAt"`
	Data          json.RawMessage `json:"data"`
	// ManagerCode optionally pins delivery to one specific Process Manager (used by
	// dedicated Subscriptions or operator InjectEvent). When empty, all active managers
	// matching EventType + ClientID + Scenario binding are evaluated.
	ManagerCode string `json:"managerCode,omitempty"`
	// Attempt tracks delivery attempt count for DEFER_IF_MISSING exponential backoff.
	Attempt int `json:"attempt,omitempty"`
	// ActorID is set when triggered by an operator (InjectEvent).
	ActorID string `json:"actorId,omitempty"`
}

// TimeoutTrigger fires a scheduled state timeout on one instance.
type TimeoutTrigger struct {
	InstanceID      string    `json:"instanceId"`
	ExpectedState   string    `json:"expectedState"`
	ExpectedVersion int       `json:"expectedVersion"`
	TimeoutLabel    string    `json:"timeoutLabel,omitempty"`
	FiredAt         time.Time `json:"firedAt"`
}

// EmittedJob represents a DispatchJob produced by a Process Manager transition.
type EmittedJob struct {
	JobID          string          `json:"jobId"`
	ClientID       string          `json:"clientId"`
	ManagerCode    string          `json:"managerCode"`
	InstanceID     string          `json:"instanceId"`
	Code           string          `json:"code"`
	Connection     string          `json:"connection,omitempty"`
	Pool           string          `json:"pool,omitempty"`
	Function       string          `json:"function,omitempty"`
	Path           string          `json:"path,omitempty"`
	TargetURL      string          `json:"targetUrl,omitempty"`
	MessageGroup   string          `json:"messageGroup,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey"`
	CorrelationID  string          `json:"correlationId"`
	CausationID    string          `json:"causationId,omitempty"`
	Traceparent    string          `json:"traceparent,omitempty"`
	ScheduledFor   *time.Time      `json:"scheduledFor,omitempty"`
	Payload        json.RawMessage `json:"payload"`
}

// EmittedEvent represents a domain event produced by a Process Manager transition.
type EmittedEvent struct {
	EventID       string          `json:"eventId"`
	ClientID      string          `json:"clientId"`
	EventType     string          `json:"eventType"`
	Subject       string          `json:"subject,omitempty"`
	CorrelationID string          `json:"correlationId"`
	CausationID   string          `json:"causationId,omitempty"`
	Data          json.RawMessage `json:"data"`
}

// ScheduledTimeout requests that the platform arm a durable timer for a state timeout.
type ScheduledTimeout struct {
	InstanceID      string    `json:"instanceId"`
	ClientID        string    `json:"clientId"`
	ManagerCode     string    `json:"managerCode"`
	ExpectedState   string    `json:"expectedState"`
	ExpectedVersion int       `json:"expectedVersion"`
	TimeoutLabel    string    `json:"timeoutLabel,omitempty"`
	FireAt          time.Time `json:"fireAt"`
}

// OutputSink persists emitted DispatchJobs, domain events, and durable timeouts.
// Implementations can either write inside the same pgx.Tx (when provided) or commit via platform lifecycles.
type OutputSink interface {
	Emit(ctx context.Context, tx pgx.Tx, jobs []EmittedJob, events []EmittedEvent, timeout *ScheduledTimeout) error
}

// HandleResult summarizes what HandleEvent did across matched Process Managers.
type HandleResult struct {
	InstancesAffected []string      `json:"instancesAffected"`
	JobsIssued        []string      `json:"jobsIssued"`
	DeferDelay        time.Duration `json:"deferDelay,omitempty"`
	DeferReason       string        `json:"deferReason,omitempty"`
	DuplicateCount    int           `json:"duplicateCount,omitempty"`
	IgnoredCount      int           `json:"ignoredCount,omitempty"`
}

// Coordinator executes Process Manager state transitions safely and atomically.
type Coordinator struct {
	Repo     *Repository
	Executor DecisionExecutor
	Sink     OutputSink
	Now      func() time.Time
}

func (c *Coordinator) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// HandleEvent routes an incoming event to:
//  1. Any active in-flight instances correlated to this event (pinned to their started manager+version), and
//  2. The active Process Manager for new starts (respecting per-client Scenario Bindings so default
//     and custom overrides never double-fire).
func (c *Coordinator) HandleEvent(ctx context.Context, ev IncomingEvent) (HandleResult, error) {
	var res HandleResult
	if strings.TrimSpace(ev.EventID) == "" {
		ev.EventID = tsid.Generate(tsid.Event)
	}
	if strings.TrimSpace(ev.EventType) == "" {
		return res, errors.New("eventType is required")
	}
	if strings.TrimSpace(ev.ClientID) == "" {
		return res, errors.New("clientId is required")
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = c.now()
	}

	var evObj any
	if len(ev.Data) > 0 {
		if err := json.Unmarshal(ev.Data, &evObj); err != nil {
			return res, fmt.Errorf("invalid event data JSON: %w", err)
		}
	}

	var managers []Manager
	if ev.ManagerCode != "" {
		m, err := c.Repo.FindManagerByCode(ctx, ev.ManagerCode)
		if err != nil {
			return res, err
		}
		if m != nil && m.Status == ManagerActive {
			managers = []Manager{*m}
		}
	} else {
		all, err := c.Repo.ListManagers(ctx, "", "")
		if err != nil {
			return res, err
		}
		for _, m := range all {
			if m.Status == ManagerActive {
				managers = append(managers, m)
			}
		}
	}

	// Track which scenarios already matched an active binding for start eligibility.
	scenarioWinner := make(map[string]string)

	for _, mgr := range managers {
		ver, err := c.Repo.GetVersion(ctx, mgr.ID, mgr.LiveVersion)
		if err != nil || ver == nil {
			continue
		}
		if !slices.Contains(ver.Graph.SubscribedEventTypes(), ev.EventType) {
			continue
		}

		// Determine if this manager is allowed to START new instances for this client.
		canStart := mgr.VisibleToClient(ev.ClientID)
		if canStart && mgr.ScenarioCode != nil && *mgr.ScenarioCode != "" {
			scCode := *mgr.ScenarioCode
			winID, cached := scenarioWinner[scCode]
			if !cached {
				winner, err := c.Repo.ResolveActiveManagerForScenario(ctx, ev.ClientID, scCode)
				if err != nil {
					return res, err
				}
				if winner != nil {
					winID = winner.ID
				}
				scenarioWinner[scCode] = winID
			}
			canStart = (winID == mgr.ID)
		}

		if err := c.handleEventForManager(ctx, mgr, *ver, ev, evObj, canStart, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (c *Coordinator) handleEventForManager(
	ctx context.Context,
	mgr Manager,
	liveVer Version,
	ev IncomingEvent,
	evObj any,
	canStart bool,
	res *HandleResult,
) error {
	// Extract all correlation keys declared by triggers for this EventType on liveVer.
	// First try matching any existing active correlation row for this manager (which might
	// belong to an earlier pinned version draining in flight!).
	type keyPair struct{ k, v string }
	var extracted []keyPair
	seenPair := make(map[string]bool)
	var candidateTriggers []TriggerSpec
	for _, tr := range liveVer.Graph.Triggers {
		if tr.EventType != ev.EventType {
			continue
		}
		candidateTriggers = append(candidateTriggers, tr)
		for _, ex := range tr.Correlate {
			if val, ok := ExtractStringPath(evObj, ex.Path); ok {
				pk := ex.Key + "\x00" + val
				if !seenPair[pk] {
					seenPair[pk] = true
					extracted = append(extracted, keyPair{k: ex.Key, v: val})
				}
			}
		}
	}
	if len(candidateTriggers) == 0 {
		return nil
	}
	if len(extracted) == 0 {
		res.IgnoredCount++
		return nil
	}

	tx, err := c.Repo.Pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the primary correlation key so concurrent starting events cannot create duplicate instances.
	if err := LockTx(ctx, tx, "pm-corr", ev.ClientID, mgr.ID, extracted[0].k, extracted[0].v); err != nil {
		return err
	}

	// Look up any existing active instance via extracted correlation keys.
	var corr *Correlation
	for _, kp := range extracted {
		found, err := c.Repo.FindCorrelationTx(ctx, tx, ev.ClientID, mgr.ID, kp.k, kp.v)
		if err != nil {
			return err
		}
		if found != nil {
			corr = found
			break
		}
	}

	var inst *Instance
	var activeVer *Version
	isNew := false

	if corr != nil {
		// Load the existing active instance (and lock by instance_id).
		if err := LockTx(ctx, tx, "pm-inst", corr.InstanceID); err != nil {
			return err
		}
		inst, err = scanInstance(tx.QueryRow(ctx,
			`SELECT `+instanceCols+` FROM pm_instances WHERE id = $1 AND created_at = $2`,
			corr.InstanceID, corr.InstanceCreatedAt))
		if err != nil {
			return err
		}
		if inst == nil || inst.Status.IsTerminal() {
			res.IgnoredCount++
			return nil
		}
		// Load the instance's PINNED version!
		if inst.ManagerVersion == liveVer.Version {
			activeVer = &liveVer
		} else {
			activeVer, err = c.Repo.getVersionQ(ctx, tx, mgr.ID, inst.ManagerVersion)
			if err != nil || activeVer == nil {
				return fmt.Errorf("pinned version %d not found for manager %s", inst.ManagerVersion, mgr.Code)
			}
		}
	} else {
		// No active instance found — evaluate missing-instance policy across matching triggers.
		var starter *TriggerSpec
		var deferTrig *TriggerSpec
		for i := range candidateTriggers {
			tr := &candidateTriggers[i]
			if tr.WhenMissing == WhenMissingStart && canStart {
				starter = tr
				break
			}
			if tr.WhenMissing == WhenMissingDefer && deferTrig == nil {
				deferTrig = tr
			}
		}
		if starter == nil {
			if deferTrig != nil && canStart {
				delay := deferBackoff(ev.Attempt)
				if res.DeferDelay == 0 || delay < res.DeferDelay {
					res.DeferDelay = delay
					res.DeferReason = fmt.Sprintf("waiting for starting event on %s (%s=%s)", mgr.Code, extracted[0].k, extracted[0].v)
				}
			} else {
				res.IgnoredCount++
			}
			return nil
		}

		// Create new instance pinned to liveVer!
		now := c.now()
		corrID := ev.CorrelationID
		if corrID == "" {
			corrID = tsid.GenerateWithPrefix("cor")
		}
		var tpPtr *string
		if ev.Traceparent != "" {
			tp := ev.Traceparent
			tpPtr = &tp
		}
		var stagePtr *string
		if initSpec := liveVer.Graph.States[liveVer.Graph.InitialState]; initSpec.Stage != "" {
			st := initSpec.Stage
			stagePtr = &st
		}
		var deadlinePtr *time.Time
		if liveVer.Graph.Limits.DefaultTimeout != "" {
			if d, err := time.ParseDuration(liveVer.Graph.Limits.DefaultTimeout); err == nil && d > 0 {
				dl := now.Add(d)
				deadlinePtr = &dl
			}
		}

		inst = &Instance{
			ID:                tsid.Generate(tsid.ProcessManagerInstance),
			CreatedAt:         now,
			ClientID:          ev.ClientID,
			ManagerID:         mgr.ID,
			ManagerCode:       mgr.Code,
			ManagerVersion:    liveVer.Version,
			ScenarioCode:      mgr.ScenarioCode,
			Status:            InstanceActive,
			CurrentState:      liveVer.Graph.InitialState,
			Stage:             stagePtr,
			StateVersion:      1,
			Transitions:       0,
			CorrelationID:     corrID,
			StartTraceparent:  tpPtr,
			Flags:             []string{},
			Data:              json.RawMessage(`{}`),
			Attributes:        json.RawMessage(`{}`),
			DeadlineAt:        deadlinePtr,
			PurgeWhenFinished: liveVer.Graph.PurgeWhenFinished,
			UpdatedAt:         now,
		}
		if err := LockTx(ctx, tx, "pm-inst", inst.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO pm_instances (
				id, created_at, client_id, manager_id, manager_code, manager_version,
				scenario_code, status, current_state, stage, state_version, transitions,
				correlation_id, start_traceparent, flags, data, attributes,
				wake_at, deadline_at, purge_when_finished, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`,
			inst.ID, inst.CreatedAt, inst.ClientID, inst.ManagerID, inst.ManagerCode, inst.ManagerVersion,
			inst.ScenarioCode, string(inst.Status), inst.CurrentState, inst.Stage, inst.StateVersion, inst.Transitions,
			inst.CorrelationID, inst.StartTraceparent, inst.Flags, inst.Data, inst.Attributes,
			inst.WakeAt, inst.DeadlineAt, inst.PurgeWhenFinished, inst.UpdatedAt,
		); err != nil {
			return err
		}
		// Bind initial extracted correlation keys.
		for _, kp := range extracted {
			if _, err := tx.Exec(ctx, `
				INSERT INTO pm_correlations (client_id, manager_id, key_name, key_value, instance_id, instance_created_at, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
				ev.ClientID, mgr.ID, kp.k, kp.v, inst.ID, inst.CreatedAt, now,
			); err != nil {
				return err
			}
		}
		activeVer = &liveVer
		isNew = true
	}

	// Event deduplication check (pm_seen_events).
	var seenExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pm_seen_events WHERE instance_id = $1 AND event_id = $2)`,
		inst.ID, ev.EventID).Scan(&seenExists); err != nil {
		return err
	}
	if seenExists {
		res.DuplicateCount++
		return nil
	}

	// Load current correlation keys map for templates & DecisionRequest.
	corrRows, err := c.Repo.listCorrelationsQ(ctx, tx, inst.ID)
	if err != nil {
		return err
	}
	keysMap := make(map[string]string, len(corrRows))
	for _, cr := range corrRows {
		keysMap[cr.KeyName] = cr.KeyValue
	}

	// Select matching trigger on activeVer.Graph for (EventType, CurrentState, Guards).
	var dataObj any = map[string]any{}
	if len(inst.Data) > 0 {
		_ = json.Unmarshal(inst.Data, &dataObj)
	}
	keysAny := make(map[string]any, len(keysMap))
	for k, v := range keysMap {
		keysAny[k] = v
	}
	evalRoot := map[string]any{"event": evObj, "data": dataObj, "keys": keysAny}

	matchedTrig := selectTrigger(activeVer.Graph, ev.EventType, inst.CurrentState, isNew, evalRoot)
	if matchedTrig == nil {
		// Check if any trigger for this event type specifies DEFER or FAIL when unhandled.
		for _, tr := range activeVer.Graph.Triggers {
			if tr.EventType != ev.EventType {
				continue
			}
			switch tr.WhenUnhandled {
			case UnhandledDefer:
				delay := deferBackoff(ev.Attempt)
				if res.DeferDelay == 0 || delay < res.DeferDelay {
					res.DeferDelay = delay
					res.DeferReason = fmt.Sprintf("state %q does not yet handle %s", inst.CurrentState, ev.EventType)
				}
				return nil
			case UnhandledFail:
				return fmt.Errorf("process %s instance %s in state %q cannot handle %s", mgr.Code, inst.ID, inst.CurrentState, ev.EventType)
			case UnhandledIgnore:
				// Explicitly ignored.
			}
		}
		res.IgnoredCount++
		return nil
	}

	// Enforce maxTransitions guard.
	maxTrans := activeVer.Graph.Limits.MaxTransitions
	if maxTrans <= 0 {
		maxTrans = DefaultMaxTransitions
	}
	if inst.Transitions >= maxTrans {
		return fmt.Errorf("instance %s reached maxTransitions limit (%d)", inst.ID, maxTrans)
	}

	startedAt := c.now()
	var decision DecisionResponse
	switch matchedTrig.Mode {
	case TriggerModeDeclarative:
		decision, err = evalDeclarative(*matchedTrig, evalRoot, evObj)
		if err != nil {
			return err
		}
	case TriggerModeFunction, TriggerModeRemoteHTTP:
		if c.Executor == nil {
			return fmt.Errorf("process manager %s requires a DecisionExecutor for mode %s", mgr.Code, matchedTrig.Mode)
		}
		scCode := ""
		if inst.ScenarioCode != nil {
			scCode = *inst.ScenarioCode
		}
		req := DecisionRequest{
			ProtocolVersion: DecisionProtocolVersion,
			ProcessCode:     mgr.Code,
			ProcessVersion:  activeVer.Version,
			ScenarioCode:    scCode,
			Instance: DecisionInstanceRef{
				ID:            inst.ID,
				ClientID:      inst.ClientID,
				ClientCode:    ev.ClientCode,
				IsNew:         isNew,
				State:         inst.CurrentState,
				Version:       inst.StateVersion,
				CorrelationID: inst.CorrelationID,
				Keys:          keysMap,
				Flags:         inst.Flags,
				Data:          inst.Data,
				CreatedAt:     inst.CreatedAt,
			},
			Trigger: DecisionTriggerRef{
				Kind:       TriggerEvent,
				EventID:    ev.EventID,
				EventType:  ev.EventType,
				OccurredAt: ev.OccurredAt,
				Data:       ev.Data,
			},
		}
		decision, err = c.Executor.Execute(ctx, mgr, *activeVer, req)
		if err != nil {
			return err
		}
		if err := ValidateDecision(activeVer.Graph, *matchedTrig, inst.CurrentState, decision); err != nil {
			return fmt.Errorf("invalid decision from %s: %w", mgr.Code, err)
		}
	default:
		return fmt.Errorf("unsupported trigger mode %q", matchedTrig.Mode)
	}

	// Handle DEFER outcome without recording pm_seen_events or committing new instance.
	if decision.Outcome == OutcomeDefer {
		delay := time.Duration(decision.DelaySeconds) * time.Second
		if delay <= 0 {
			delay = deferBackoff(ev.Attempt)
		}
		if res.DeferDelay == 0 || delay < res.DeferDelay {
			res.DeferDelay = delay
			res.DeferReason = decision.Reason
		}
		return nil
	}

	// Record event seen in pm_seen_events.
	now := c.now()
	if _, err := tx.Exec(ctx, `
		INSERT INTO pm_seen_events (instance_id, event_id, created_at, client_id)
		VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
		inst.ID, ev.EventID, inst.CreatedAt, inst.ClientID,
	); err != nil {
		return err
	}

	trigKind := TriggerEvent
	if ev.ActorID != "" {
		trigKind = TriggerOperator
	}
	emittedJobIDs, err := c.applyDecisionTx(ctx, tx, mgr, *activeVer, inst, keysMap, trigKind, &ev.EventID, &ev.EventType, ev.Traceparent, ev.ActorID, decision, startedAt, now)
	if err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	res.InstancesAffected = append(res.InstancesAffected, inst.ID)
	res.JobsIssued = append(res.JobsIssued, emittedJobIDs...)
	return nil
}

// HandleTimeout fires a scheduled state timeout if the instance is still in ExpectedState
// at ExpectedVersion. Stale timers are safely acknowledged as no-ops.
func (c *Coordinator) HandleTimeout(ctx context.Context, trig TimeoutTrigger) (bool, error) {
	tx, err := c.Repo.Pool().Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := LockTx(ctx, tx, "pm-inst", trig.InstanceID); err != nil {
		return false, err
	}
	inst, err := scanInstance(tx.QueryRow(ctx, `SELECT `+instanceCols+` FROM pm_instances WHERE id = $1 LIMIT 1`, trig.InstanceID))
	if err != nil {
		return false, err
	}
	if inst == nil || inst.Status.IsTerminal() {
		return false, nil
	}
	if inst.CurrentState != trig.ExpectedState || inst.StateVersion != trig.ExpectedVersion {
		return false, nil
	}
	mgr, err := c.Repo.FindManagerByID(ctx, inst.ManagerID)
	if err != nil || mgr == nil {
		return false, err
	}
	ver, err := c.Repo.getVersionQ(ctx, tx, mgr.ID, inst.ManagerVersion)
	if err != nil || ver == nil {
		return false, err
	}
	stSpec, ok := ver.Graph.States[inst.CurrentState]
	if !ok || stSpec.Timeout == nil {
		return false, nil
	}

	corrRows, err := c.Repo.listCorrelationsQ(ctx, tx, inst.ID)
	if err != nil {
		return false, err
	}
	keysMap := make(map[string]string, len(corrRows))
	keysAny := make(map[string]any, len(corrRows))
	for _, cr := range corrRows {
		keysMap[cr.KeyName] = cr.KeyValue
		keysAny[cr.KeyName] = cr.KeyValue
	}
	var dataObj any = map[string]any{}
	if len(inst.Data) > 0 {
		_ = json.Unmarshal(inst.Data, &dataObj)
	}
	scope := map[string]any{"data": dataObj, "keys": keysAny, "event": map[string]any{}}

	dec := DecisionResponse{
		Outcome:   OutcomeTransition,
		NextState: stSpec.Timeout.To,
	}
	for _, j := range stSpec.Timeout.Dispatch {
		payload := RenderTemplate(j.Payload, scope)
		pb, _ := json.Marshal(payload)
		dec.DispatchJobs = append(dec.DispatchJobs, DecisionJobOutput{
			Code:         j.Code,
			MessageGroup: RenderTemplateString(j.MessageGroup, scope),
			Payload:      pb,
		})
	}

	now := c.now()
	tp := ""
	if inst.StartTraceparent != nil {
		tp = *inst.StartTraceparent
	}
	if _, err := c.applyDecisionTx(ctx, tx, *mgr, *ver, inst, keysMap, TriggerTimeout, nil, nil, tp, "", dec, now, now); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// CancelInstance cancels an active instance and cleans up its active correlation rows.
func (c *Coordinator) CancelInstance(ctx context.Context, instanceID, actorID, reason string) error {
	tx, err := c.Repo.Pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := LockTx(ctx, tx, "pm-inst", instanceID); err != nil {
		return err
	}
	inst, err := scanInstance(tx.QueryRow(ctx, `SELECT `+instanceCols+` FROM pm_instances WHERE id = $1 LIMIT 1`, instanceID))
	if err != nil {
		return err
	}
	if inst == nil {
		return fmt.Errorf("instance %q not found", instanceID)
	}
	if inst.Status.IsTerminal() {
		return nil
	}
	now := c.now()
	fromState := inst.CurrentState
	inst.Status = InstanceCancelled
	inst.StateVersion++
	inst.Transitions++
	inst.WakeAt = nil
	inst.UpdatedAt = now
	inst.FinishedAt = &now
	if reason != "" {
		inst.ErrorMessage = &reason
	}
	if inst.PurgeWhenFinished {
		inst.Data = nil
		inst.PurgedAt = &now
	}
	if _, err := tx.Exec(ctx, `
		UPDATE pm_instances
		SET status = $3, state_version = $4, transitions = $5, wake_at = NULL,
		    error_message = $6, data = $7, purged_at = $8, updated_at = $9, finished_at = $9
		WHERE id = $1 AND created_at = $2`,
		inst.ID, inst.CreatedAt, string(inst.Status), inst.StateVersion, inst.Transitions,
		inst.ErrorMessage, inst.Data, inst.PurgedAt, now,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pm_correlations WHERE instance_id = $1`, inst.ID); err != nil {
		return err
	}
	var actorPtr *string
	if actorID != "" {
		actorPtr = &actorID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO pm_transitions (
			instance_id, seq, created_at, client_id, trigger_kind,
			from_state, to_state, outcome, error_message, actor_id,
			started_at, finished_at, duration_ms
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,0)`,
		inst.ID, inst.Transitions, inst.CreatedAt, inst.ClientID, string(TriggerOperator),
		&fromState, inst.CurrentState, "CANCELLED", inst.ErrorMessage, actorPtr, now,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (c *Coordinator) applyDecisionTx(
	ctx context.Context,
	tx pgx.Tx,
	mgr Manager,
	ver Version,
	inst *Instance,
	keysMap map[string]string,
	trigKind TriggerKind,
	trigEventID *string,
	trigEventType *string,
	traceparent string,
	actorID string,
	dec DecisionResponse,
	startedAt time.Time,
	now time.Time,
) ([]string, error) {
	fromState := inst.CurrentState
	var issuedJobIDs []string
	var emittedJobs []EmittedJob
	var emittedEvents []EmittedEvent

	if dec.Outcome == OutcomeNoOp {
		inst.Transitions++
		inst.UpdatedAt = now
		if _, err := tx.Exec(ctx, `UPDATE pm_instances SET transitions = $3, updated_at = $4 WHERE id = $1 AND created_at = $2`,
			inst.ID, inst.CreatedAt, inst.Transitions, now); err != nil {
			return nil, err
		}
		if err := insertTransitionTx(ctx, tx, inst, trigKind, trigEventID, trigEventType, &fromState, inst.CurrentState, "NO_OP", nil, nil, nil, nil, nil, actorID, startedAt, now); err != nil {
			return nil, err
		}
		return nil, nil
	}

	if dec.Outcome == OutcomeFail {
		inst.Status = InstanceFailed
		inst.StateVersion++
		inst.Transitions++
		inst.WakeAt = nil
		inst.UpdatedAt = now
		inst.FinishedAt = &now
		if dec.ErrorCode != "" {
			ec := dec.ErrorCode
			inst.ErrorCode = &ec
		}
		if dec.Message != "" {
			em := dec.Message
			inst.ErrorMessage = &em
		}
		if _, err := tx.Exec(ctx, `
			UPDATE pm_instances
			SET status = $3, state_version = $4, transitions = $5, wake_at = NULL,
			    error_code = $6, error_message = $7, updated_at = $8, finished_at = $8
			WHERE id = $1 AND created_at = $2`,
			inst.ID, inst.CreatedAt, string(inst.Status), inst.StateVersion, inst.Transitions,
			inst.ErrorCode, inst.ErrorMessage, now,
		); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pm_correlations WHERE instance_id = $1`, inst.ID); err != nil {
			return nil, err
		}
		if err := insertTransitionTx(ctx, tx, inst, trigKind, trigEventID, trigEventType, &fromState, inst.CurrentState, "FAILED", nil, nil, nil, inst.ErrorCode, inst.ErrorMessage, actorID, startedAt, now); err != nil {
			return nil, err
		}
		return nil, nil
	}

	// OutcomeTransition
	inst.CurrentState = dec.NextState
	inst.StateVersion++
	inst.Transitions++
	if len(dec.Data) > 0 {
		inst.Data = dec.Data
	}
	if len(dec.Attributes) > 0 {
		attrs := map[string]string{}
		if len(inst.Attributes) > 0 {
			_ = json.Unmarshal(inst.Attributes, &attrs)
		}
		maps.Copy(attrs, dec.Attributes)
		if b, err := json.Marshal(attrs); err == nil {
			inst.Attributes = b
		}
	}
	for _, fl := range dec.SetFlags {
		if fl != "" && !slices.Contains(inst.Flags, fl) {
			inst.Flags = append(inst.Flags, fl)
		}
	}
	slices.Sort(inst.Flags)

	// Bind new correlation keys.
	var boundKeysJSON json.RawMessage
	if len(dec.BindKeys) > 0 {
		for k, v := range dec.BindKeys {
			keysMap[k] = v
			if _, err := tx.Exec(ctx, `
				INSERT INTO pm_correlations (client_id, manager_id, key_name, key_value, instance_id, instance_created_at, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
				inst.ClientID, inst.ManagerID, k, v, inst.ID, inst.CreatedAt, now,
			); err != nil {
				return nil, err
			}
		}
		boundKeysJSON, _ = json.Marshal(dec.BindKeys)
	}

	causationID := ""
	if trigEventID != nil {
		causationID = *trigEventID
	}

	// Materialize jobs from the decision.
	for idx, j := range dec.DispatchJobs {
		ej := buildEmittedJob(ver.Graph, inst, j, inst.Transitions, idx, causationID, traceparent)
		emittedJobs = append(emittedJobs, ej)
		issuedJobIDs = append(issuedJobIDs, ej.JobID)
	}
	var issuedEventIDs []string
	for _, evOut := range dec.Events {
		eid := tsid.Generate(tsid.Event)
		emittedEvents = append(emittedEvents, EmittedEvent{
			EventID:       eid,
			ClientID:      inst.ClientID,
			EventType:     evOut.EventType,
			Subject:       evOut.Subject,
			CorrelationID: inst.CorrelationID,
			CausationID:   causationID,
			Data:          evOut.Data,
		})
		issuedEventIDs = append(issuedEventIDs, eid)
	}

	// Check join barriers on the new state!
	var barrierFired *BarrierSpec
	for i := range ver.Graph.Barriers {
		bar := &ver.Graph.Barriers[i]
		if bar.State != inst.CurrentState {
			continue
		}
		if allFlagsPresent(inst.Flags, bar.RequireAll) {
			barrierFired = bar
			break
		}
	}

	nextSpec := ver.Graph.States[inst.CurrentState]
	if nextSpec.Stage != "" {
		st := nextSpec.Stage
		inst.Stage = &st
	}
	outcomeLabel := "TRANSITION"
	if nextSpec.Terminal && barrierFired == nil {
		inst.Status = nextSpec.Outcome
		inst.FinishedAt = &now
		inst.WakeAt = nil
		outcomeLabel = string(nextSpec.Outcome)
	}

	if err := insertTransitionTx(ctx, tx, inst, trigKind, trigEventID, trigEventType, &fromState, inst.CurrentState, outcomeLabel, issuedJobIDs, issuedEventIDs, boundKeysJSON, nil, nil, actorID, startedAt, now); err != nil {
		return nil, err
	}

	// Fire barrier immediately in the same atomic transaction if satisfied!
	if barrierFired != nil {
		barFrom := inst.CurrentState
		inst.CurrentState = barrierFired.To
		inst.StateVersion++
		inst.Transitions++
		var dataObj any = map[string]any{}
		if len(inst.Data) > 0 {
			_ = json.Unmarshal(inst.Data, &dataObj)
		}
		keysAny := make(map[string]any, len(keysMap))
		for k, v := range keysMap {
			keysAny[k] = v
		}
		scope := map[string]any{"data": dataObj, "keys": keysAny, "event": map[string]any{}}
		var barJobIDs []string
		for idx, bj := range barrierFired.Dispatch {
			pb, _ := json.Marshal(RenderTemplate(bj.Payload, scope))
			ej := buildEmittedJob(ver.Graph, inst, DecisionJobOutput{
				Code:         bj.Code,
				MessageGroup: RenderTemplateString(bj.MessageGroup, scope),
				Payload:      pb,
			}, inst.Transitions, idx, causationID, traceparent)
			emittedJobs = append(emittedJobs, ej)
			issuedJobIDs = append(issuedJobIDs, ej.JobID)
			barJobIDs = append(barJobIDs, ej.JobID)
		}
		nextSpec = ver.Graph.States[inst.CurrentState]
		if nextSpec.Stage != "" {
			st := nextSpec.Stage
			inst.Stage = &st
		}
		barOutcome := "BARRIER"
		if nextSpec.Terminal {
			inst.Status = nextSpec.Outcome
			inst.FinishedAt = &now
			inst.WakeAt = nil
			barOutcome = string(nextSpec.Outcome)
		}
		if err := insertTransitionTx(ctx, tx, inst, TriggerBarrier, trigEventID, trigEventType, &barFrom, inst.CurrentState, barOutcome, barJobIDs, nil, nil, nil, nil, actorID, now, now); err != nil {
			return nil, err
		}
	}

	// Compute state timeout (if non-terminal and state/decision specifies one).
	var schedTimeout *ScheduledTimeout
	if !inst.Status.IsTerminal() {
		var afterStr, label string
		if dec.Timeout != nil && dec.Timeout.After != "" {
			afterStr = dec.Timeout.After
			label = dec.Timeout.Label
		} else if nextSpec.Timeout != nil && (inst.CurrentState != fromState || barrierFired != nil || inst.WakeAt == nil) {
			afterStr = nextSpec.Timeout.After
			label = nextSpec.Timeout.Label
		}
		if afterStr != "" {
			if d, err := time.ParseDuration(afterStr); err == nil && d > 0 {
				fireAt := now.Add(d)
				inst.WakeAt = &fireAt
				schedTimeout = &ScheduledTimeout{
					InstanceID:      inst.ID,
					ClientID:        inst.ClientID,
					ManagerCode:     inst.ManagerCode,
					ExpectedState:   inst.CurrentState,
					ExpectedVersion: inst.StateVersion,
					TimeoutLabel:    label,
					FireAt:          fireAt,
				}
			}
		} else if inst.CurrentState != fromState {
			inst.WakeAt = nil
		}
	}

	// Purge & clean active correlations if terminal.
	if inst.Status.IsTerminal() {
		if inst.PurgeWhenFinished {
			inst.Data = nil
			inst.PurgedAt = &now
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pm_correlations WHERE instance_id = $1`, inst.ID); err != nil {
			return nil, err
		}
	}

	inst.UpdatedAt = now
	if _, err := tx.Exec(ctx, `
		UPDATE pm_instances
		SET status = $3, current_state = $4, stage = $5, state_version = $6, transitions = $7,
		    flags = $8, data = $9, attributes = $10, wake_at = $11, purged_at = $12,
		    updated_at = $13, finished_at = $14
		WHERE id = $1 AND created_at = $2`,
		inst.ID, inst.CreatedAt, string(inst.Status), inst.CurrentState, inst.Stage, inst.StateVersion, inst.Transitions,
		inst.Flags, inst.Data, inst.Attributes, inst.WakeAt, inst.PurgedAt, inst.UpdatedAt, inst.FinishedAt,
	); err != nil {
		return nil, err
	}

	if c.Sink != nil && (len(emittedJobs) > 0 || len(emittedEvents) > 0 || schedTimeout != nil) {
		if err := c.Sink.Emit(ctx, tx, emittedJobs, emittedEvents, schedTimeout); err != nil {
			return nil, err
		}
	}

	return issuedJobIDs, nil
}

func buildEmittedJob(g Graph, inst *Instance, j DecisionJobOutput, seq, idx int, causationID, traceparent string) EmittedJob {
	jobID := tsid.Generate(tsid.DispatchJob)
	suffix := j.IdempotencyKeySuffix
	if suffix == "" {
		suffix = fmt.Sprintf("%d:%s", idx, j.Code)
	}
	dt, _ := g.DispatchTargetFor(j.Code)
	payload := j.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	return EmittedJob{
		JobID:          jobID,
		ClientID:       inst.ClientID,
		ManagerCode:    inst.ManagerCode,
		InstanceID:     inst.ID,
		Code:           j.Code,
		Connection:     dt.Connection,
		Pool:           dt.Pool,
		Function:       dt.Function,
		Path:           dt.Path,
		TargetURL:      dt.TargetURL,
		MessageGroup:   j.MessageGroup,
		IdempotencyKey: fmt.Sprintf("pm:%s:seq:%d:%s", inst.ID, seq, suffix),
		CorrelationID:  inst.CorrelationID,
		CausationID:    causationID,
		Traceparent:    traceparent,
		ScheduledFor:   j.ScheduledFor,
		Payload:        payload,
	}
}

func insertTransitionTx(
	ctx context.Context,
	tx pgx.Tx,
	inst *Instance,
	kind TriggerKind,
	evID, evType, fromState *string,
	toState, outcome string,
	jobIDs, eventIDs []string,
	boundKeys json.RawMessage,
	errCode, errMsg *string,
	actorID string,
	startedAt, finishedAt time.Time,
) error {
	if jobIDs == nil {
		jobIDs = []string{}
	}
	if eventIDs == nil {
		eventIDs = []string{}
	}
	var actorPtr *string
	if actorID != "" {
		actorPtr = &actorID
	}
	durMs := max(finishedAt.Sub(startedAt).Milliseconds(), 0)
	_, err := tx.Exec(ctx, `
		INSERT INTO pm_transitions (
			instance_id, seq, created_at, client_id, trigger_kind,
			trigger_event_id, trigger_event_type, from_state, to_state, outcome,
			issued_dispatch_job_ids, issued_event_ids, bound_keys,
			error_code, error_message, actor_id, started_at, finished_at, duration_ms
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		inst.ID, inst.Transitions, inst.CreatedAt, inst.ClientID, string(kind),
		evID, evType, fromState, toState, outcome,
		jobIDs, eventIDs, boundKeys,
		errCode, errMsg, actorPtr, startedAt, finishedAt, durMs,
	)
	return err
}

func selectTrigger(g Graph, eventType, currentState string, isNew bool, evalRoot map[string]any) *TriggerSpec {
	// Prefer exact state match (or "*" when new), then fall back to ANY_ACTIVE.
	var anyFallback *TriggerSpec
	for i := range g.Triggers {
		tr := &g.Triggers[i]
		if tr.EventType != eventType {
			continue
		}
		if len(tr.Guards) > 0 && !EvalGuards(tr.Guards, evalRoot) {
			continue
		}
		if isNew && slices.Contains(tr.From, FromStart) {
			return tr
		}
		if slices.Contains(tr.From, currentState) {
			return tr
		}
		if slices.Contains(tr.From, FromAnyActive) && anyFallback == nil {
			anyFallback = tr
		}
	}
	return anyFallback
}

func evalDeclarative(tr TriggerSpec, evalRoot map[string]any, evObj any) (DecisionResponse, error) {
	if tr.Transition == nil {
		return DecisionResponse{Outcome: OutcomeNoOp}, nil
	}
	t := tr.Transition
	resp := DecisionResponse{
		Outcome:   OutcomeTransition,
		NextState: t.To,
		SetFlags:  slices.Clone(t.SetFlags),
	}
	if len(t.BindKeys) > 0 {
		resp.BindKeys = make(map[string]string, len(t.BindKeys))
		for _, bk := range t.BindKeys {
			if val, ok := ExtractStringPath(evObj, bk.Path); ok {
				resp.BindKeys[bk.Key] = val
			}
		}
	}
	if len(t.SetData) > 0 {
		merged := map[string]any{}
		if existing, ok := evalRoot["data"].(map[string]any); ok {
			maps.Copy(merged, existing)
		}
		for k, v := range t.SetData {
			merged[k] = RenderTemplate(v, evalRoot)
		}
		b, err := json.Marshal(merged)
		if err != nil {
			return DecisionResponse{}, err
		}
		resp.Data = b
	}
	if len(t.Attributes) > 0 {
		resp.Attributes = make(map[string]string, len(t.Attributes))
		for k, v := range t.Attributes {
			resp.Attributes[k] = RenderTemplateString(v, evalRoot)
		}
	}
	for _, j := range t.Dispatch {
		pb, err := json.Marshal(RenderTemplate(j.Payload, evalRoot))
		if err != nil {
			return DecisionResponse{}, err
		}
		var sched *time.Time
		if j.Delay != "" {
			if d, err := time.ParseDuration(j.Delay); err == nil && d > 0 {
				t0 := time.Now().UTC().Add(d)
				sched = &t0
			}
		}
		resp.DispatchJobs = append(resp.DispatchJobs, DecisionJobOutput{
			Code:         j.Code,
			MessageGroup: RenderTemplateString(j.MessageGroup, evalRoot),
			ScheduledFor: sched,
			Payload:      pb,
		})
	}
	return resp, nil
}

func allFlagsPresent(have, need []string) bool {
	for _, n := range need {
		if !slices.Contains(have, n) {
			return false
		}
	}
	return true
}

func deferBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 0:
		return 2 * time.Second
	case attempt == 1:
		return 5 * time.Second
	case attempt == 2:
		return 15 * time.Second
	case attempt == 3:
		return 30 * time.Second
	default:
		return 60 * time.Second
	}
}
