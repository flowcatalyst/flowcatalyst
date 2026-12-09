package pages

import (
	"context"
	"encoding/hex"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	skops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The "Searchable keys" section of the application detail: the keys of the
// application's events and dispatch jobs that can be searched on (migration
// 180), with the controls to declare and remove one. The operations carry the
// permissions (the event type create and delete permissions at anchor scope);
// the page shows the controls only to a caller who holds them.

const (
	appKeysID         = "app-keys"
	appKeyRemoveDlg   = "app-key-remove"
	appKeysAdviceText = "Events and dispatch jobs can be found by these keys. Only declare keys whose values identify one record or a handful, such as an order number or a shipment id. Do not declare short codes that repeat (a daily counter, a status): look up the full id first. A key is searchable from the moment it is declared; earlier records are not indexed."
)

// SearchKeyCommands are the operations of the Searchable keys section;
// SearchKeyOps runs the use cases.
type SearchKeyCommands interface {
	Declare(ctx context.Context, applicationCode, key string) error
	Remove(ctx context.Context, applicationCode, key string) error
}

// SearchKeyOps runs the declare and remove use cases through the unit of work,
// exactly as an API would.
type SearchKeyOps struct {
	Repo *searchkey.Repository
	UoW  *usecasepgx.UnitOfWork
}

// Declare runs DeclareSearchableKey.
func (o SearchKeyOps) Declare(ctx context.Context, applicationCode, key string) error {
	_, err := usecaseop.Run(ctx, o.UoW, skops.DeclareSearchableKey(o.Repo),
		skops.DeclareCommand{ApplicationCode: applicationCode, Key: key}, auth.NewExecutionContext(ctx))
	return err
}

// Remove runs RemoveSearchableKey.
func (o SearchKeyOps) Remove(ctx context.Context, applicationCode, key string) error {
	_, err := usecaseop.Run(ctx, o.UoW, skops.RemoveSearchableKey(o.Repo),
		skops.RemoveCommand{ApplicationCode: applicationCode, Key: key}, auth.NewExecutionContext(ctx))
	return err
}

func (h *Applications) keysOn() bool { return h.Keys != nil && h.KeyOps != nil }

// keyAdd and keyRemove are the permissions of the controls: what the
// operations check (an anchor holding the event type create or delete
// permission).
func keyAdd(ac *auth.AuthContext) bool {
	return auth.CanCreateEventTypes(ac) == nil && auth.CheckScopeAccess(ac, nil) == nil
}

func keyRemove(ac *auth.AuthContext) bool {
	return auth.CanDeleteEventTypes(ac) == nil && auth.CheckScopeAccess(ac, nil) == nil
}

// appKeysView is the section for one application.
type appKeysView struct {
	Keys []string
	// FromCode is the keys an application's sync created (source API): each shows a "from code" tag.
	FromCode             map[string]bool
	CanAdd, CanRemove    bool
	Base                 string
	Max                  int
	Value, Error, Advice string
}

// removeAction is the action of a key's Remove button: the key travels in the
// path, hex-encoded, so no character of it needs escaping.
func (v appKeysView) removeAction(key string) string {
	return v.Base + "/search-keys/" + hex.EncodeToString([]byte(key)) + "/remove"
}

func (h *Applications) keysView(ctx context.Context, ac *auth.AuthContext, a *application.Application, value, errMsg string) (*appKeysView, error) {
	all, err := h.Keys.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	v := &appKeysView{
		CanAdd: keyAdd(ac), CanRemove: keyRemove(ac), Base: appURL(string(a.ID)),
		Max: searchkey.MaxKeysPerApplication, Value: value, Error: errMsg, Advice: appKeysAdviceText,
	}
	for _, k := range all {
		if k.ApplicationCode == a.Code {
			v.Keys = append(v.Keys, k.Key)
			if k.Source == searchkey.SourceAPI {
				if v.FromCode == nil {
					v.FromCode = map[string]bool{}
				}
				v.FromCode[k.Key] = true
			}
		}
	}
	slices.Sort(v.Keys)
	return v, nil
}

func (h *Applications) mountKeys(post chi.Router) {
	if !h.keysOn() {
		return
	}
	post.Post("/applications/{id}/search-keys", h.declareKey)
	post.Post("/applications/{id}/search-keys/{key}/remove", h.removeKey)
}

// keyTarget runs the checks both routes share: the permission, a valid id and
// the application's read with its checks.
func (h *Applications) keyTarget(w http.ResponseWriter, r *http.Request, allowed func(*auth.AuthContext) bool, check func(*auth.AuthContext) error) (*auth.AuthContext, *application.Application, bool) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := check(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	if !allowed(ac) {
		h.Shell.Fail(w, r, httperror.Forbidden("Searchable keys are managed by an anchor user with the event type permissions"))
		return nil, nil, false
	}
	id, err := appID(r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	a, err := h.loadApplication(ctx, ac, id)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	return ac, a, true
}

// keyAnswer finishes a declare or remove: the section as it is now (with the
// refusal and the typed value when the operation was refused), or, for a form
// posted without Datastar, the application's page.
func (h *Applications) keyAnswer(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, a *application.Application, value string, err error) {
	ctx := r.Context()
	msg, refused := "", false
	if err != nil {
		if msg, refused = refusal(r, err); !refused {
			h.Shell.Fail(w, r, err)
			return
		}
	}
	if !ds.IsDatastar(r) {
		if refused {
			h.Shell.Fail(w, r, err)
			return
		}
		http.Redirect(w, r, appURL(string(a.ID)), http.StatusSeeOther) //nolint:gosec // G710: appsPath plus the id of an application just loaded
		return
	}
	if !refused {
		value = ""
	}
	v, kerr := h.keysView(ctx, ac, a, value, msg)
	if kerr != nil {
		h.Shell.Fail(w, r, usecase.Internal("REPO", "list searchable keys failed", kerr))
		return
	}
	if e := ds.NewSSE(w, r).Patch(appKeysSection(*v)); e != nil {
		slog.DebugContext(ctx, "ui: searchable keys patch not delivered", "err", e)
	}
}

// declareKey declares a key (POST /applications/{id}/search-keys).
func (h *Applications) declareKey(w http.ResponseWriter, r *http.Request) {
	ac, a, ok := h.keyTarget(w, r, keyAdd, auth.CanCreateEventTypes)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.PostFormValue("key"))
	h.keyAnswer(w, r, ac, a, key, h.KeyOps.Declare(r.Context(), a.Code, key))
}

// removeKey removes a key (POST /applications/{id}/search-keys/{key}/remove,
// the key hex-encoded).
func (h *Applications) removeKey(w http.ResponseWriter, r *http.Request) {
	ac, a, ok := h.keyTarget(w, r, keyRemove, auth.CanDeleteEventTypes)
	if !ok {
		return
	}
	raw, err := hex.DecodeString(chi.URLParam(r, "key"))
	if err != nil || len(raw) == 0 || len(raw) > searchkey.MaxKeyLen*4 {
		h.Shell.Fail(w, r, httperror.NotFound("SearchableKey", chi.URLParam(r, "key")))
		return
	}
	h.keyAnswer(w, r, ac, a, "", h.KeyOps.Remove(r.Context(), a.Code, string(raw)))
}
