package fieldidentity

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Error codes for per-application shared field worker accounts.
const (
	// CodeSharedWorkersNotEnabled: shared field worker accounts are not enabled
	// for (client, application) (409).
	CodeSharedWorkersNotEnabled = "SHARED_WORKERS_NOT_ENABLED"
	// CodeSharedWorkerPinImmutable: a shared account's PIN can only be changed
	// by an administrator, not from a device (403).
	CodeSharedWorkerPinImmutable = "SHARED_WORKER_PIN_IMMUTABLE"
	// CodeSharedWorkerForbidden: an operation is not allowed on a shared
	// account (e.g. converting an existing worker, impersonation, sign-in codes).
	CodeSharedWorkerForbidden = "SHARED_WORKER_FORBIDDEN"
)

const (
	maxDecisionRefLength = 255
	maxSharedReasonLen   = 1000
)

// EnableSharedWorkersCommand enables shared (non-individual) field worker
// accounts for one application of a client. Requires a Decision Register
// reference and explicit acknowledgement; platform administrators only.
type EnableSharedWorkersCommand struct {
	ClientID      string `json:"clientId"`
	ApplicationID string `json:"applicationId"`
	DecisionRef   string `json:"decisionRef"`
	Reason        string `json:"reason,omitempty"`
	Acknowledged  bool   `json:"acknowledged"`
}

// DisableSharedWorkersCommand disables shared field worker accounts for one
// application of a client and revokes their live sessions in that application.
type DisableSharedWorkersCommand struct {
	ClientID      string `json:"clientId"`
	ApplicationID string `json:"applicationId"`
}

// SharedWorkerAllowed reports whether shared field worker accounts are enabled
// for (clientID, applicationID) AND the application is active and enabled for
// the client.
func (o *Ops) SharedWorkerAllowed(ctx context.Context, clientID, applicationID string) (bool, error) {
	if clientID == "" || applicationID == "" {
		return false, nil
	}
	serves, err := o.R.Policies.ApplicationServes(ctx, clientID, applicationID)
	if err != nil || !serves {
		return false, err
	}
	row, err := o.R.Policies.SharedWorkerApp(ctx, clientID, applicationID)
	if err != nil {
		return false, err
	}
	return row != nil, nil
}

// EnableSharedWorkers enables shared field worker accounts for one application
// of a client. Platform administrators only (platform:iam:field-policy:shared-workers).
// Audited automatically via the UoW sink with the Decision Register reference.
func (o *Ops) EnableSharedWorkers() usecaseop.TxOperation[EnableSharedWorkersCommand, SharedWorkerApp] {
	return usecaseop.TxOperation[EnableSharedWorkersCommand, SharedWorkerApp]{
		Name: "EnableFieldSharedWorkers",
		Validate: func(_ context.Context, cmd EnableSharedWorkersCommand) error {
			if strings.TrimSpace(cmd.ClientID) == "" || strings.TrimSpace(cmd.ApplicationID) == "" {
				return usecase.Validation("POLICY_INVALID", "clientId and applicationId are required")
			}
			ref := strings.TrimSpace(cmd.DecisionRef)
			if ref == "" {
				return usecase.Validation("DECISION_REF_REQUIRED", "a Decision Register reference is required to enable shared accounts").
					WithDetails(map[string]any{"field": "decisionRef"})
			}
			if len(ref) > maxDecisionRefLength {
				return usecase.Validation("DECISION_REF_INVALID", "decisionRef is at most 255 characters").
					WithDetails(map[string]any{"field": "decisionRef"})
			}
			if len(strings.TrimSpace(cmd.Reason)) > maxSharedReasonLen {
				return usecase.Validation("REASON_INVALID", "reason is at most 1000 characters").
					WithDetails(map[string]any{"field": "reason"})
			}
			if !cmd.Acknowledged {
				return usecase.Validation("ACKNOWLEDGEMENT_REQUIRED", "you must acknowledge the security and audit warning before enabling shared accounts").
					WithDetails(map[string]any{"field": "acknowledged"})
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd EnableSharedWorkersCommand) error {
			return auth.CanManageFieldSharedWorkers(auth.FromContext(ctx), cmd.ClientID)
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd EnableSharedWorkersCommand, ec usecase.ExecutionContext) (SharedWorkerApp, error) {
			var zero SharedWorkerApp
			if err := requireClient(ctx, o.Clients, cmd.ClientID); err != nil {
				return zero, err
			}
			app, err := o.Apps.FindByID(ctx, cmd.ApplicationID)
			if err != nil {
				return zero, repoErr("find_application", err)
			}
			if app == nil {
				return zero, httperror.NotFound("Application", cmd.ApplicationID)
			}
			if err := o.lockPolicy(ctx, s, cmd.ClientID); err != nil {
				return zero, err
			}
			serves, err := o.R.Policies.ApplicationServes(ctx, cmd.ClientID, cmd.ApplicationID)
			if err != nil {
				return zero, repoErr("find_client_config", err)
			}
			if !serves {
				return zero, usecase.Conflict(CodeApplicationNotEnabled, "the application is not active and enabled for this client")
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			row := SharedWorkerApp{
				ClientID:      cmd.ClientID,
				ApplicationID: cmd.ApplicationID,
				DecisionRef:   strings.TrimSpace(cmd.DecisionRef),
				Reason:        strings.TrimSpace(cmd.Reason),
				EnabledBy:     ec.PrincipalID,
				EnabledAt:     now,
			}
			if err := s.WithTx(ctx, func(tx pgx.Tx) error {
				return o.R.Policies.UpsertSharedWorkerApp(ctx, tx, row)
			}); err != nil {
				return zero, repoErr("save_field_shared_worker_app", err)
			}
			data := map[string]any{
				"clientId":      row.ClientID,
				"applicationId": row.ApplicationID,
				"appCode":       app.Code,
				"decisionRef":   row.DecisionRef,
			}
			if row.Reason != "" {
				data["reason"] = row.Reason
			}
			ev := NewEvent(ec, PolicySharedWorkersEnabledType, "field-policy", row.ClientID, data)
			if _, err := usecase.Into(usecasepgx.EmitEventScoped(ctx, s, ev, cmd)); err != nil {
				return zero, err
			}
			return row, nil
		},
	}
}

// DisableSharedWorkers disables shared field worker accounts for one
// application of a client and revokes all live sessions of shared workers in
// that application. Platform administrators only.
func (o *Ops) DisableSharedWorkers() usecaseop.TxOperation[DisableSharedWorkersCommand, int64] {
	return usecaseop.TxOperation[DisableSharedWorkersCommand, int64]{
		Name: "DisableFieldSharedWorkers",
		Validate: func(_ context.Context, cmd DisableSharedWorkersCommand) error {
			if strings.TrimSpace(cmd.ClientID) == "" || strings.TrimSpace(cmd.ApplicationID) == "" {
				return usecase.Validation("POLICY_INVALID", "clientId and applicationId are required")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd DisableSharedWorkersCommand) error {
			return auth.CanManageFieldSharedWorkers(auth.FromContext(ctx), cmd.ClientID)
		},
		Execute: func(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, cmd DisableSharedWorkersCommand, ec usecase.ExecutionContext) (int64, error) {
			if err := requireClient(ctx, o.Clients, cmd.ClientID); err != nil {
				return 0, err
			}
			app, err := o.Apps.FindByID(ctx, cmd.ApplicationID)
			if err != nil {
				return 0, repoErr("find_application", err)
			}
			if app == nil {
				return 0, httperror.NotFound("Application", cmd.ApplicationID)
			}
			// Lock order (lock_order.go): policy lock, then all shared workers
			// of the client in ascending id, then sessions.
			if err := o.lockPolicy(ctx, s, cmd.ClientID); err != nil {
				return 0, err
			}
			var workerIDs []string
			if err := s.WithTx(ctx, func(tx pgx.Tx) error {
				var qerr error
				workerIDs, qerr = o.R.Policies.q.WithTx(tx).FieldSharedWorkersOfClient(ctx, cmd.ClientID)
				return qerr
			}); err != nil {
				return 0, repoErr("find_shared_workers", err)
			}
			if err := o.lockWorkers(ctx, s, workerIDs...); err != nil {
				return 0, err
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			var revoked int64
			if err := s.WithTx(ctx, func(tx pgx.Tx) error {
				if _, derr := o.R.Policies.DeleteSharedWorkerApp(ctx, tx, cmd.ClientID, cmd.ApplicationID); derr != nil {
					return derr
				}
				var rerr error
				revoked, rerr = o.R.Policies.EndSharedSessionsForApp(ctx, tx, cmd.ClientID, cmd.ApplicationID, ReasonSharedDisabled, now)
				return rerr
			}); err != nil {
				return 0, repoErr("disable_field_shared_workers", err)
			}
			ev := NewEvent(ec, PolicySharedWorkersDisabledType, "field-policy", cmd.ClientID, map[string]any{
				"clientId":        cmd.ClientID,
				"applicationId":   cmd.ApplicationID,
				"appCode":         app.Code,
				"revokedSessions": revoked,
			})
			if _, err := usecase.Into(usecasepgx.EmitEventScoped(ctx, s, ev, cmd)); err != nil {
				return 0, err
			}
			if revoked > 0 {
				if _, err := usecase.Into(usecasepgx.EmitEventScoped(ctx, s,
					sessionsRevokedEvent(ec, cmd.ClientID, ReasonSharedDisabled, int(revoked), "", "", cmd.ApplicationID, []string{app.Code}), cmd)); err != nil {
					return 0, err
				}
			}
			return revoked, nil
		},
	}
}
