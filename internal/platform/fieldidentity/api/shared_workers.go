package api

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// FieldSharedWorkerAppResponse is one application's shared-worker opt-in for a
// client, together with its Decision Register reference and audit metadata.
type FieldSharedWorkerAppResponse struct {
	ClientID      string          `json:"clientId"`
	ApplicationID string          `json:"applicationId"`
	AppCode       string          `json:"appCode"`
	AppName       string          `json:"appName"`
	DecisionRef   string          `json:"decisionRef"`
	Reason        string          `json:"reason,omitempty"`
	EnabledBy     string          `json:"enabledBy"`
	EnabledAt     httpcompat.Time `json:"enabledAt"`
}

// FieldSharedWorkerAppsResponse is GET /api/field-policies/{clientId}/shared-workers.
type FieldSharedWorkerAppsResponse struct {
	Applications []FieldSharedWorkerAppResponse `json:"applications"`
}

// EnableFieldSharedWorkersRequest is the body of
// PUT /api/field-policies/{clientId}/applications/{appCode}/shared-workers.
type EnableFieldSharedWorkersRequest struct {
	DecisionRef  string `json:"decisionRef" doc:"Required Decision Register reference documenting approval for this exception"`
	Reason       string `json:"reason,omitempty" doc:"Optional notes or context for the audit trail"`
	Acknowledged bool   `json:"acknowledged" doc:"Must be true: confirms acknowledgement that shared accounts remove individual accountability, must be recorded in the Decision Register, and are audited"`
}

// DisableFieldSharedWorkersResponse is the response of
// DELETE /api/field-policies/{clientId}/applications/{appCode}/shared-workers.
type DisableFieldSharedWorkersResponse struct {
	ClientID        string `json:"clientId"`
	ApplicationID   string `json:"applicationId"`
	AppCode         string `json:"appCode"`
	RevokedSessions int64  `json:"revokedSessions"`
}

type enableSharedWorkersInput struct {
	ClientID string `path:"clientId" doc:"A clt_ id or the client's identifier"`
	AppCode  string `path:"appCode" doc:"The application's code"`
	Body     EnableFieldSharedWorkersRequest
}

func (s *State) listSharedWorkerApps(ctx context.Context, in *policyInput) (*apicommon.Out[FieldSharedWorkerAppsResponse], error) {
	ac := auth.FromContext(ctx)
	clientID, err := s.clientGate(ctx, in.ClientID, nil, auth.CanReadFieldPolicyOverrides)
	if err != nil {
		return nil, err
	}
	rows, err := s.Ops.R.Policies.SharedWorkerApps(ctx, clientID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list_field_shared_worker_apps failed", err)
	}
	idx, err := s.appIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]FieldSharedWorkerAppResponse, 0, len(rows))
	for _, r := range rows {
		if !ac.CanAccessApplication(r.ApplicationID) {
			continue
		}
		ref := idx.ref(r.ApplicationID)
		out = append(out, FieldSharedWorkerAppResponse{
			ClientID:      r.ClientID,
			ApplicationID: r.ApplicationID,
			AppCode:       ref.Code,
			AppName:       ref.Name,
			DecisionRef:   r.DecisionRef,
			Reason:        r.Reason,
			EnabledBy:     r.EnabledBy,
			EnabledAt:     jsontime.New(r.EnabledAt),
		})
	}
	return &apicommon.Out[FieldSharedWorkerAppsResponse]{Body: FieldSharedWorkerAppsResponse{Applications: out}}, nil
}

func (s *State) enableSharedWorkers(ctx context.Context, in *enableSharedWorkersInput) (*apicommon.Out[FieldSharedWorkerAppResponse], error) {
	clientID, app, err := s.policyApp(ctx, in.ClientID, in.AppCode, auth.CanManageFieldSharedWorkers)
	if err != nil {
		return nil, err
	}
	cmd := fieldidentity.EnableSharedWorkersCommand{
		ClientID:      clientID,
		ApplicationID: string(app.ID),
		DecisionRef:   strings.TrimSpace(in.Body.DecisionRef),
		Reason:        strings.TrimSpace(in.Body.Reason),
		Acknowledged:  in.Body.Acknowledged,
	}
	row, err := usecaseop.RunTx(ctx, s.UoW, s.Ops.EnableSharedWorkers(), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, fail(err)
	}
	return &apicommon.Out[FieldSharedWorkerAppResponse]{Body: FieldSharedWorkerAppResponse{
		ClientID:      row.ClientID,
		ApplicationID: row.ApplicationID,
		AppCode:       app.Code,
		AppName:       app.Name,
		DecisionRef:   row.DecisionRef,
		Reason:        row.Reason,
		EnabledBy:     row.EnabledBy,
		EnabledAt:     jsontime.New(row.EnabledAt),
	}}, nil
}

func (s *State) disableSharedWorkers(ctx context.Context, in *policyAppInput) (*apicommon.Out[DisableFieldSharedWorkersResponse], error) {
	clientID, app, err := s.policyApp(ctx, in.ClientID, in.AppCode, auth.CanManageFieldSharedWorkers)
	if err != nil {
		return nil, err
	}
	cmd := fieldidentity.DisableSharedWorkersCommand{
		ClientID:      clientID,
		ApplicationID: string(app.ID),
	}
	revoked, err := usecaseop.RunTx(ctx, s.UoW, s.Ops.DisableSharedWorkers(), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, fail(err)
	}
	return &apicommon.Out[DisableFieldSharedWorkersResponse]{Body: DisableFieldSharedWorkersResponse{
		ClientID:        clientID,
		ApplicationID:   string(app.ID),
		AppCode:         app.Code,
		RevokedSessions: revoked,
	}}, nil
}
