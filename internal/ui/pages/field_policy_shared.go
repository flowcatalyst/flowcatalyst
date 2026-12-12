package pages

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	fieldSharedEnableForm   = "field-policy-shared-enable-form"
	fieldSharedDisableModal = "field-policy-shared-disable"
)

// sharedWorkerAppRow is one application's active shared-worker exception on
// the Field Policy page.
type sharedWorkerAppRow struct {
	AppID, AppCode, AppName string
	DecisionRef, Reason     string
	EnabledBy               string
	EnabledAt               time.Time
	DisableDialog           string
}

// policySharedWorkersView is the shared-device-accounts section of the Field
// Policy page.
type policySharedWorkersView struct {
	Rows       []sharedWorkerAppRow
	AppOptions []kit.Option
	CanManage  bool
	Error      string
	// Preserved form inputs when a submission is refused.
	SelectedApp, DecisionRef, Reason string
}

func (h *FieldPolicy) readSharedWorkers(ctx context.Context, ac *auth.AuthContext, clientID string) (policySharedWorkersView, error) {
	v := policySharedWorkersView{
		CanManage: auth.CanManageFieldSharedWorkers(ac, clientID) == nil,
	}
	apps, err := h.Store.Applications(ctx)
	if err != nil {
		return v, usecase.Internal("REPO", "list_applications failed", err)
	}
	names := map[string][2]string{}
	for _, a := range apps {
		names[string(a.ID)] = [2]string{a.Code, a.Name}
		if a.Active && ac.CanAccessApplication(string(a.ID)) {
			serves, serr := h.Store.ApplicationServes(ctx, clientID, string(a.ID))
			if serr != nil {
				return v, usecase.Internal("REPO", "find_client_config failed", serr)
			}
			if serves {
				v.AppOptions = append(v.AppOptions, kit.Option{Value: string(a.ID), Label: a.Name + " (" + a.Code + ")"})
			}
		}
	}
	rows, err := h.Store.SharedWorkerApps(ctx, clientID)
	if err != nil {
		return v, usecase.Internal("REPO", "list_field_shared_worker_apps failed", err)
	}
	for n, r := range rows {
		if !ac.CanAccessApplication(r.ApplicationID) {
			continue
		}
		code, name := names[r.ApplicationID][0], names[r.ApplicationID][1]
		if code == "" {
			code, name = r.ApplicationID, r.ApplicationID
		}
		enabledBy := r.EnabledBy
		if pname, found, perr := h.Store.PrincipalName(ctx, r.EnabledBy); perr == nil && found && pname != "" {
			enabledBy = pname + " (" + r.EnabledBy + ")"
		}
		v.Rows = append(v.Rows, sharedWorkerAppRow{
			AppID: r.ApplicationID, AppCode: code, AppName: name,
			DecisionRef: r.DecisionRef, Reason: r.Reason,
			EnabledBy: enabledBy, EnabledAt: r.EnabledAt,
			DisableDialog: fieldSharedDisableModal + "-" + strconv.Itoa(n),
		})
	}
	return v, nil
}

func (h *FieldPolicy) sharedDone(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, clientID string,
	changeErr error, keepApp, keepRef, keepReason, flash, detail string,
) {
	ctx := r.Context()
	v, err := h.read(ctx, ac, clientID)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if changeErr != nil {
		var fe formErrors
		fe.apply(r, changeErr, nil)
		msg := fe.Form
		for _, m := range fe.Fields {
			msg = m
		}
		if ue := usecase.AsError(changeErr); ue != nil && msg == "" {
			msg = sentence(ue.Message)
		}
		v.Shared.Error = "The change was not saved: " + msg
		v.Shared.SelectedApp = keepApp
		v.Shared.DecisionRef = keepRef
		v.Shared.Reason = keepReason
	}
	if !ds.IsDatastar(r) {
		if changeErr != nil {
			h.render(w, r, http.StatusUnprocessableEntity, v)
			return
		}
		h.Shell.SetFlash(w, flash)
		http.Redirect(w, r, fieldPolicyPath+"?"+fieldClientParam+"="+url.QueryEscape(clientID), http.StatusSeeOther) //nolint:gosec // G710: page constant + checked client id
		return
	}
	sse := ds.NewSSE(w, r)
	if err := sse.Patch(fieldPolicyBody(v)); err != nil {
		slog.DebugContext(ctx, "ui: field policy shared patch not delivered", "err", err)
	}
	if changeErr == nil {
		if err := portalFlash(sse, flash, detail); err != nil {
			slog.DebugContext(ctx, "ui: field policy shared flash not delivered", "err", err)
		}
	}
}

func (h *FieldPolicy) enableSharedWorkers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	clientID := strings.TrimSpace(r.PostFormValue(fieldClientParam))
	if err := auth.CanManageFieldSharedWorkers(ac, clientID); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	appID := strings.TrimSpace(r.PostFormValue("application"))
	ref := strings.TrimSpace(r.PostFormValue("decisionRef"))
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	acked := r.PostFormValue("acknowledged") == "1"
	var changeErr error
	if appID == "" {
		changeErr = usecase.Validation("POLICY_INVALID", "Choose an application.")
	} else {
		changeErr = h.Ops.EnableSharedWorkers(ctx, fieldidentity.EnableSharedWorkersCommand{
			ClientID:      clientID,
			ApplicationID: appID,
			DecisionRef:   ref,
			Reason:        reason,
			Acknowledged:  acked,
		})
	}
	h.sharedDone(w, r, ac, clientID, changeErr, appID, ref, reason, flashFieldSharedWorkersEnabled, "Shared device accounts enabled (audited)")
}

func (h *FieldPolicy) disableSharedWorkers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	clientID := strings.TrimSpace(r.PostFormValue(fieldClientParam))
	if err := auth.CanManageFieldSharedWorkers(ac, clientID); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	appID := strings.TrimSpace(r.PostFormValue("application"))
	revoked, changeErr := h.Ops.DisableSharedWorkers(ctx, fieldidentity.DisableSharedWorkersCommand{
		ClientID: clientID, ApplicationID: appID,
	})
	detail := "Shared device accounts disabled"
	if revoked > 0 {
		detail += " (" + strconv.FormatInt(revoked, 10) + " active session(s) ended)"
	}
	h.sharedDone(w, r, ac, clientID, changeErr, "", "", "", flashFieldSharedWorkersDisabled, detail)
}
