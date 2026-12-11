package processmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/abi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// SyncProcessCatalogTx upserts the Process Manager's deterministic Mermaid diagram
// into msg_processes (source='CODE', diagram_type='mermaid') so it is immediately
// visible in the Platform Console Processes catalog.
func SyncProcessCatalogTx(ctx context.Context, tx pgx.Tx, mgr Manager, ver Version) error {
	app, sub, procName, err := ValidateThreeSegmentCode(mgr.Code)
	if err != nil {
		return err
	}
	tags := []string{"process-manager", "executor:" + strings.ToLower(string(mgr.ExecutorKind))}
	if mgr.ScenarioCode != nil && *mgr.ScenarioCode != "" {
		tags = append(tags, "scenario:"+*mgr.ScenarioCode)
	}
	now := time.Now().UTC()
	id := tsid.Generate(tsid.Process)
	_, err = tx.Exec(ctx, `
		INSERT INTO msg_processes (
			id, code, name, description, status, source,
			application, subdomain, process_name, body, diagram_type, tags,
			created_at, updated_at
		) VALUES ($1,$2,$3,$4,'CURRENT','CODE',$5,$6,$7,$8,'mermaid',$9,$10,$10)
		ON CONFLICT (code) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			body = EXCLUDED.body,
			diagram_type = EXCLUDED.diagram_type,
			tags = EXCLUDED.tags,
			updated_at = EXCLUDED.updated_at
		WHERE msg_processes.source IN ('CODE', 'API')`,
		id, mgr.Code, mgr.Name, mgr.Description,
		app, sub, procName, ver.Mermaid, tags, now,
	)
	return err
}

// ReconcileFunctionProcessManagersTx registers or updates all Process Managers declared
// in a Function version's describe document when that version is promoted to live,
// and syncs their Mermaid diagrams into msg_processes in the same transaction.
func (r *Repository) ReconcileFunctionProcessManagersTx(
	ctx context.Context,
	tx pgx.Tx,
	fnID, fnAddress, appID, appCode, appType string,
	clientIDs []string,
	fnVersion int,
	entries []abi.ProcessManagerDescribe,
) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	count := 0
	fv := fnVersion
	for _, entry := range entries {
		var g Graph
		if err := json.Unmarshal(entry.Graph, &g); err != nil {
			return count, fmt.Errorf("decode processManager graph for %s: %w", entry.EndpointPath, err)
		}
		g.Normalize()
		if err := g.Validate(); err != nil {
			return count, err
		}
		avail := g.Availability
		scopedIDs := clientIDs
		if avail == AvailabilityGlobal {
			scopedIDs = []string{}
		}
		fid := fnID
		faddr := fnAddress
		ep := entry.EndpointPath
		mgr := &Manager{
			Code:            g.Code,
			ApplicationID:   appID,
			ApplicationCode: appCode,
			ApplicationType: appType,
			Availability:    avail,
			ScopedClientIDs: scopedIDs,
			ExecutorKind:    ExecutorFunction,
			FunctionID:      &fid,
			FunctionAddress: &faddr,
			EndpointPath:    &ep,
			Name:            g.Name,
		}
		if g.Description != "" {
			d := g.Description
			mgr.Description = &d
		}
		if g.ScenarioCode != "" {
			sc := g.ScenarioCode
			mgr.ScenarioCode = &sc
		}
		ver, err := r.RegisterManagerVersionTx(ctx, tx, mgr, g, &fv)
		if err != nil {
			return count, err
		}
		if err := SyncProcessCatalogTx(ctx, tx, *mgr, *ver); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// PlatformDispatchSink creates real FlowCatalyst DispatchJobs for emitted Process Manager
// jobs and scheduled state timeouts via dispatchjob.Lifecycle.
type PlatformDispatchSink struct {
	Lifecycle       *dispatchjob.Lifecycle
	TimeoutEndpoint string // e.g. "http://127.0.0.1:8080/api/internal/process-managers/timeout"
	DefaultTargetFn func(ctx context.Context, job EmittedJob) (targetURL string, connID, poolID, saID *string, err error)
}

func (s *PlatformDispatchSink) Emit(ctx context.Context, _ pgx.Tx, jobs []EmittedJob, _ []EmittedEvent, timeout *ScheduledTimeout) error {
	if s.Lifecycle == nil {
		return nil
	}
	now := time.Now().UTC()
	batch := make([]dispatchjob.DispatchJob, 0, len(jobs)+1)

	for _, ej := range jobs {
		targetURL := ej.TargetURL
		var connID, poolID, saID *string
		if s.DefaultTargetFn != nil {
			u, c, p, sa, err := s.DefaultTargetFn(ctx, ej)
			if err != nil {
				return err
			}
			if u != "" {
				targetURL = u
			}
			connID, poolID, saID = c, p, sa
		}
		if targetURL == "" {
			continue
		}
		cid := ej.ClientID
		corr := ej.CorrelationID
		idem := ej.IdempotencyKey
		payload := string(ej.Payload)
		var mg *string
		if ej.MessageGroup != "" {
			g := ej.MessageGroup
			mg = &g
		}
		src := "process-manager:" + ej.ManagerCode
		batch = append(batch, dispatchjob.DispatchJob{
			ID:                 ej.JobID,
			Kind:               dispatchjob.KindTask,
			Code:               ej.Code,
			Source:             &src,
			ClientID:           &cid,
			TargetURL:          targetURL,
			Protocol:           dispatchjob.ProtocolHTTPWebhook,
			Payload:            &payload,
			PayloadContentType: "application/json",
			CorrelationID:      &corr,
			IdempotencyKey:     &idem,
			MessageGroup:       mg,
			ConnectionID:       connID,
			DispatchPoolID:     poolID,
			ServiceAccountID:   saID,
			Mode:               common.DispatchImmediate,
			Status:             common.DispatchPending,
			MaxRetries:         5,
			TimeoutSeconds:     30,
			ScheduledFor:       ej.ScheduledFor,
			CreatedAt:          now,
			UpdatedAt:          now,
		})
	}

	if timeout != nil && s.TimeoutEndpoint != "" {
		tb, err := json.Marshal(TimeoutTrigger{
			InstanceID:      timeout.InstanceID,
			ExpectedState:   timeout.ExpectedState,
			ExpectedVersion: timeout.ExpectedVersion,
			TimeoutLabel:    timeout.TimeoutLabel,
			FiredAt:         timeout.FireAt,
		})
		if err != nil {
			return err
		}
		payload := string(tb)
		cid := timeout.ClientID
		src := "process-manager:" + timeout.ManagerCode
		idem := fmt.Sprintf("pm-timeout:%s:%s:%d", timeout.InstanceID, timeout.ExpectedState, timeout.ExpectedVersion)
		fireAt := timeout.FireAt
		batch = append(batch, dispatchjob.DispatchJob{
			ID:                 tsid.Generate(tsid.DispatchJob),
			Kind:               dispatchjob.KindTask,
			Code:               "platform:process-manager:timeout",
			Source:             &src,
			ClientID:           &cid,
			TargetURL:          s.TimeoutEndpoint,
			Protocol:           dispatchjob.ProtocolHTTPWebhook,
			Payload:            &payload,
			PayloadContentType: "application/json",
			IdempotencyKey:     &idem,
			Mode:               common.DispatchImmediate,
			Status:             common.DispatchPending,
			MaxRetries:         5,
			TimeoutSeconds:     30,
			ScheduledFor:       &fireAt,
			CreatedAt:          now,
			UpdatedAt:          now,
		})
	}

	if len(batch) == 0 {
		return nil
	}
	_, err := s.Lifecycle.CreateBatch(ctx, batch)
	return err
}
