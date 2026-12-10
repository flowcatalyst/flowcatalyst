// Package api wires HTTP routes for the feature-flags control plane via huma.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

const tag = "feature-flags"

// DefaultWatchKeepalive is the SSE keepalive / recheck interval on /flags/watch.
const DefaultWatchKeepalive = 25 * time.Second

// DefaultWatchWriteTimeout bounds each SSE frame write/flush so stalled TCP
// clients fail fast instead of holding goroutines indefinitely.
const DefaultWatchWriteTimeout = 10 * time.Second

// ApplicationLookup narrows the application repository dependency.
type ApplicationLookup interface {
	FindByCode(ctx context.Context, code string) (*application.Application, error)
	FindWithFilters(ctx context.Context, appType, active *string) ([]application.Application, error)
}

// ClientLookup narrows the client repository dependency.
type ClientLookup interface {
	FindByID(ctx context.Context, id string) (*client.Client, error)
	FindByIdentifier(ctx context.Context, identifier string) (*client.Client, error)
	FindAll(ctx context.Context) ([]client.Client, error)
}

// ClientConfigLookup narrows the application client config repository dependency.
type ClientConfigLookup interface {
	FindByApplicationAndClient(ctx context.Context, applicationID, clientID string) (*application.ClientConfig, error)
	FindByClient(ctx context.Context, clientID string) ([]application.ClientConfig, error)
}

// State bundles dependencies for the feature-flags HTTP handlers.
type State struct {
	Repo          *featureflag.Repository
	Watcher       *featureflag.Watcher
	Apps          ApplicationLookup
	Clients       ClientLookup
	ClientConfigs ClientConfigLookup
	UoW           *usecasepgx.UnitOfWork
	// KeepaliveInterval overrides DefaultWatchKeepalive in tests.
	KeepaliveInterval time.Duration
	// WriteTimeout overrides DefaultWatchWriteTimeout in tests.
	WriteTimeout time.Duration
	// MaxWatchStreams caps total concurrent SSE /flags/watch streams across all apps
	// (defaults to featureflag.DefaultMaxWatchStreams = 1000).
	MaxWatchStreams int
	// MaxWatchStreamsPerApp caps concurrent SSE /flags/watch streams for one app
	// (defaults to featureflag.DefaultMaxWatchStreamsPerApp = 100).
	MaxWatchStreamsPerApp int

	watchMu     sync.Mutex
	watchTotal  int
	watchPerApp map[ids.ApplicationID]int
}

func (s *State) acquireWatchSlot(appID ids.ApplicationID) (func(), bool) {
	maxGlobal := s.MaxWatchStreams
	if maxGlobal <= 0 {
		maxGlobal = featureflag.DefaultMaxWatchStreams
	}
	maxPerApp := s.MaxWatchStreamsPerApp
	if maxPerApp <= 0 {
		maxPerApp = featureflag.DefaultMaxWatchStreamsPerApp
	}

	s.watchMu.Lock()
	if s.watchTotal >= maxGlobal || s.watchPerApp[appID] >= maxPerApp {
		s.watchMu.Unlock()
		return nil, false
	}
	if s.watchPerApp == nil {
		s.watchPerApp = make(map[ids.ApplicationID]int)
	}
	s.watchTotal++
	s.watchPerApp[appID]++
	s.watchMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.watchMu.Lock()
			s.watchTotal--
			if s.watchPerApp[appID] <= 1 {
				delete(s.watchPerApp, appID)
			} else {
				s.watchPerApp[appID]--
			}
			s.watchMu.Unlock()
		})
	}, true
}

// Register mounts all feature-flag API endpoints on api.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)

	// Application SDK endpoints (x-sdk: app)
	apiroute.Post(g, "syncFeatureFlags", "/api/applications/{appCode}/flags/sync",
		"Sync code-declared feature flags for an application", http.StatusOK, s.syncFlags)

	huma.Register(api, huma.Operation{
		OperationID: "getFeatureFlagSnapshot",
		Method:      http.MethodGet,
		Path:        "/api/applications/{appCode}/flags/snapshot",
		Summary:     "Fetch the compact revisioned feature-flag snapshot for an application",
		Description: "Supports conditional GET with If-None-Match returning 304 Not Modified when the revision is unchanged.",
		Tags:        []string{tag},
		Responses: map[string]*huma.Response{
			"200": {Description: "Current revisioned feature-flag snapshot"},
			"304": {Description: "Not modified (If-None-Match matched current revision)"},
		},
	}, s.getSnapshot)

	huma.Register(api, huma.Operation{
		OperationID: "watchFeatureFlags",
		Method:      http.MethodGet,
		Path:        "/api/applications/{appCode}/flags/watch",
		Summary:     "Stream feature-flag revision change notifications (SSE)",
		Description: "Server-Sent Events stream emitting `event: rev` frames (`data: {\"revision\":\"...\"}`) on connect and whenever the application's revision advances.",
		Tags:        []string{tag},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "SSE stream of revision notifications",
				Content: map[string]*huma.MediaType{
					"text/event-stream": {},
				},
			},
		},
	}, s.watchFlags)

	// Dual-authority client override endpoints (operator OR delegated app service account)
	apiroute.Put(g, "setFeatureFlagClientOverride", "/api/applications/{appCode}/flags/{key}/clients/{clientId}",
		"Set or update a client's override on a feature flag", http.StatusOK, s.setClientOverride)
	apiroute.Delete(g, "deleteFeatureFlagClientOverride", "/api/applications/{appCode}/flags/{key}/clients/{clientId}",
		"Delete a client's override on a feature flag", http.StatusNoContent, s.deleteClientOverride)

	// Operator / console endpoints (x-sdk: admin)
	apiroute.Get(g, "listFeatureFlags", "/api/feature-flags",
		"List feature flags across all applications", s.listAll)
	apiroute.Get(g, "listApplicationFeatureFlags", "/api/applications/{appCode}/flags",
		"List feature flags for one application", s.listByApp)
	apiroute.Get(g, "getFeatureFlag", "/api/applications/{appCode}/flags/{key}",
		"Get full details and client overrides for one feature flag", s.getFlag)
	apiroute.Patch(g, "updateFeatureFlag", "/api/applications/{appCode}/flags/{key}",
		"Update operator-controlled runtime state of a feature flag", http.StatusOK, s.updateFlag)
	apiroute.Delete(g, "deleteOrphanFeatureFlag", "/api/applications/{appCode}/flags/{key}",
		"Delete an orphaned feature flag that is no longer declared in code", http.StatusNoContent, s.deleteOrphan)
	apiroute.Get(g, "listClientFeatureFlags", "/api/clients/{clientId}/flags",
		"List feature flags and overrides for one client across enabled applications", s.listByClient)
}

// ── POST /api/applications/{appCode}/flags/sync ────────────────────────────

type syncFlagsInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    SyncFlagsRequest
}

func (s *State) syncFlags(ctx context.Context, in *syncFlagsInput) (*apicommon.Out[SyncFlagsResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncFeatureFlags(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	ec := auth.NewExecutionContext(ctx)
	ev, err := usecaseop.Run(ctx, s.UoW, operations.SyncFlags(s.Repo), operations.SyncFlagsCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Flags:           in.Body.toItems(),
	}, ec)
	if err != nil {
		return nil, err
	}
	rev, err := s.Repo.CurrentRevision(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "read revision failed", err)
	}
	keys := ev.SyncedKeys
	if keys == nil {
		keys = []string{}
	}
	return &apicommon.Out[SyncFlagsResponse]{
		Body: SyncFlagsResponse{
			ApplicationCode: ev.ApplicationCode,
			Created:         ev.Created,
			Updated:         ev.Updated,
			Orphaned:        ev.Orphaned,
			SyncedKeys:      keys,
			Revision:        rev,
		},
	}, nil
}

// ── GET /api/applications/{appCode}/flags/snapshot ─────────────────────────

type snapshotInput struct {
	AppCode     string `path:"appCode" doc:"Application code"`
	IfNoneMatch string `header:"If-None-Match" doc:"ETag from a previous snapshot response; returns 304 when unchanged"`
}

type snapshotOutput struct {
	Status       int
	ETag         string                `header:"ETag"`
	CacheControl string                `header:"Cache-Control"`
	Body         *featureflag.Snapshot `json:"body,omitempty"`
}

func (s *State) getSnapshot(ctx context.Context, in *snapshotInput) (*snapshotOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadFeatureFlagSnapshot(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	rev, err := s.Repo.CurrentRevision(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "read revision failed", err)
	}
	etag := `"` + rev + `"`
	if etagMatches(in.IfNoneMatch, etag) {
		return &snapshotOutput{
			Status:       http.StatusNotModified,
			ETag:         etag,
			CacheControl: "no-cache",
		}, nil
	}
	snap, err := s.Repo.BuildSnapshot(ctx, app.ID, app.Code)
	if err != nil {
		return nil, err
	}
	return &snapshotOutput{
		Status:       http.StatusOK,
		ETag:         `"` + snap.Revision + `"`,
		CacheControl: "no-cache",
		Body:         snap,
	}, nil
}

// ── GET /api/applications/{appCode}/flags/watch ────────────────────────────

type watchInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
}

func (s *State) watchFlags(ctx context.Context, in *watchInput) (*huma.StreamResponse, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadFeatureFlagSnapshot(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}

	releaseSlot, ok := s.acquireWatchSlot(app.ID)
	if !ok {
		return nil, httpcompat.NewStatusError(http.StatusTooManyRequests, "TOO_MANY_STREAMS",
			"Too many concurrent feature-flag watch streams")
	}

	keepalive := s.KeepaliveInterval
	if keepalive <= 0 {
		keepalive = DefaultWatchKeepalive
	}
	writeTimeout := s.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = DefaultWatchWriteTimeout
	}

	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer releaseSlot()

		streamCtx := hctx.Context()
		bw := hctx.BodyWriter()
		var rc *http.ResponseController
		if rw, ok := bw.(http.ResponseWriter); ok {
			rc = http.NewResponseController(rw)
			_ = rc.SetWriteDeadline(time.Time{})
		}
		flusher, _ := bw.(http.Flusher)

		hctx.SetHeader("Content-Type", "text/event-stream")
		hctx.SetHeader("Cache-Control", "no-cache, no-store")
		hctx.SetHeader("Connection", "keep-alive")
		hctx.SetHeader("X-Accel-Buffering", "no")
		hctx.SetStatus(http.StatusOK)

		var wake <-chan struct{}
		if s.Watcher != nil {
			var unsub func()
			wake, unsub = s.Watcher.Subscribe(app.ID)
			defer unsub()
		}

		writeChunk := func(frame string) bool {
			if rc != nil {
				_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
				defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
			}
			if _, err := fmt.Fprint(bw, frame); err != nil {
				return false
			}
			if flusher != nil {
				flusher.Flush()
			}
			return true
		}

		writeRev := func(rev string) bool {
			payload, _ := json.Marshal(struct {
				Revision string `json:"revision"`
			}{Revision: rev})
			return writeChunk(fmt.Sprintf("event: rev\ndata: %s\n\n", payload))
		}

		lastRev, err := s.Repo.CurrentRevision(streamCtx, app.ID)
		if err != nil {
			return
		}
		if !writeRev(lastRev) {
			return
		}

		ticker := time.NewTicker(keepalive)
		defer ticker.Stop()

		for {
			select {
			case <-streamCtx.Done(): // client disconnected or server shutting down
				return
			case <-wake: // NOTIFY fc_flags_changed for this application
				var rev string
				if s.Watcher != nil {
					if cached, ok := s.Watcher.CachedRevision(app.ID); ok {
						rev = cached
					}
				}
				if rev == "" {
					var err error
					rev, err = s.Repo.CurrentRevision(streamCtx, app.ID)
					if err != nil {
						continue
					}
				}
				if rev != lastRev {
					if !writeRev(rev) {
						return
					}
					lastRev = rev
				}
			case <-ticker.C: // keepalive and periodic fallback recheck
				rev, err := s.Repo.CurrentRevision(streamCtx, app.ID)
				if err == nil && rev != lastRev {
					if !writeRev(rev) {
						return
					}
					lastRev = rev
					continue
				}
				if !writeChunk(": keepalive\n\n") {
					return
				}
			}
		}
	}}, nil
}

// ── PUT/DELETE /api/applications/{appCode}/flags/{key}/clients/{clientId} ──

type setClientOverrideInput struct {
	AppCode    string `path:"appCode" doc:"Application code"`
	Key        string `path:"key" doc:"Feature flag key"`
	ClientID   string `path:"clientId" doc:"Client ID (clt_...) or client identifier slug"`
	OnBehalfOf string `header:"X-On-Behalf-Of" doc:"Person the calling service account acts for, recorded in audit logs and domain events. Honoured only from service accounts."`
	Body       SetClientOverrideRequest
}

func (s *State) setClientOverride(ctx context.Context, in *setClientOverrideInput) (*apicommon.Out[ClientOverrideResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSetFeatureFlagClientOverride(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	obo, err := featureflag.OnBehalfOf(ac, in.OnBehalfOf)
	if err != nil {
		return nil, err
	}
	clt, err := s.resolveClient(ctx, in.ClientID)
	if err != nil {
		if !auth.IsFeatureFlagOperator(ac) && httperror.IsNotFound(err) {
			return nil, usecase.Authorization("CLIENT_NOT_ENABLED_FOR_APPLICATION", "Client is not active and enabled for this application")
		}
		return nil, err
	}
	cmd := operations.SetClientOverrideCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             in.Key,
		ClientID:        clt.ID,
		ClearValue:      in.Body.ClearValue,
		Locked:          in.Body.Locked,
	}
	if in.Body.Value != nil {
		cmd.SetValue = true
		cmd.Value = in.Body.Value
	}
	if in.Body.SubRules != nil {
		cmd.SetSubRules = true
		cmd.SubRules = ruleDTOsToDomain(in.Body.SubRules)
	}
	if obo != "" {
		cmd.OnBehalfOf = &obo
	}
	ec := auth.NewExecutionContext(ctx)
	ev, err := usecaseop.Run(ctx, s.UoW, operations.SetClientOverride(s.Repo, s.ClientConfigs), cmd, ec)
	if err != nil {
		return nil, err
	}
	ov, err := s.Repo.FindOverride(ctx, ev.FlagID, clt.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "load saved override failed", err)
	}
	if ov == nil {
		return nil, usecase.Internal("REPO", "override missing after save", nil)
	}
	return &apicommon.Out[ClientOverrideResponse]{
		Body: overrideToDTO(*ov, clt.Identifier, clt.Name),
	}, nil
}

type deleteClientOverrideInput struct {
	AppCode    string `path:"appCode" doc:"Application code"`
	Key        string `path:"key" doc:"Feature flag key"`
	ClientID   string `path:"clientId" doc:"Client ID (clt_...) or client identifier slug"`
	OnBehalfOf string `header:"X-On-Behalf-Of" doc:"Person the calling service account acts for, recorded in audit logs and domain events. Honoured only from service accounts."`
}

func (s *State) deleteClientOverride(ctx context.Context, in *deleteClientOverrideInput) (*apicommon.Empty, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSetFeatureFlagClientOverride(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	obo, err := featureflag.OnBehalfOf(ac, in.OnBehalfOf)
	if err != nil {
		return nil, err
	}
	clt, err := s.resolveClient(ctx, in.ClientID)
	if err != nil {
		if !auth.IsFeatureFlagOperator(ac) && httperror.IsNotFound(err) {
			return nil, usecase.Authorization("CLIENT_NOT_ENABLED_FOR_APPLICATION", "Client is not active and enabled for this application")
		}
		return nil, err
	}
	cmd := operations.DeleteClientOverrideCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             in.Key,
		ClientID:        clt.ID,
	}
	if obo != "" {
		cmd.OnBehalfOf = &obo
	}
	ec := auth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteClientOverride(s.Repo, s.ClientConfigs), cmd, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── Operator / Admin endpoints ─────────────────────────────────────────────

type listAllInput struct {
	ApplicationCode string `query:"applicationCode" doc:"Filter by application code"`
	Lifecycle       string `query:"lifecycle" doc:"Filter by lifecycle (RELEASE, EXPERIMENT, KILL_SWITCH, PERMANENT)"`
	InCode          string `query:"inCode" doc:"Filter by in-code status (true or false)"`
	PastReview      bool   `query:"pastReview" doc:"When true, return only flags past their reviewAfter date"`
	Killed          string `query:"killed" doc:"Filter by kill switch state (true or false)"`
}

func (s *State) listAll(ctx context.Context, in *listAllInput) (*apicommon.Out[FlagListResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		return nil, err
	}
	apps, err := s.Apps.FindWithFilters(ctx, nil, nil)
	if err != nil {
		return nil, usecase.Internal("REPO", "list applications failed", err)
	}
	appCodeByID := make(map[ids.ApplicationID]string, len(apps))
	var filterAppID ids.ApplicationID
	for _, a := range apps {
		appCodeByID[a.ID] = a.Code
		if in.ApplicationCode != "" && a.Code == in.ApplicationCode {
			filterAppID = a.ID
		}
	}
	if in.ApplicationCode != "" && filterAppID == "" {
		return &apicommon.Out[FlagListResponse]{Body: FlagListResponse{Items: []FlagSummaryResponse{}}}, nil
	}

	var (
		flags    []featureflag.Flag
		ovCounts map[ids.FeatureFlagID]int
	)
	if filterAppID != "" {
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(filterAppID)) {
			return nil, httperror.Forbidden("Not authorised for application '" + in.ApplicationCode + "'")
		}
		flags, err = s.Repo.ListByApplication(ctx, filterAppID)
		if err == nil {
			ovCounts, err = s.Repo.CountOverridesByApplication(ctx, filterAppID)
		}
	} else {
		flags, err = s.Repo.ListAll(ctx)
		if err == nil {
			ovCounts, err = s.Repo.CountOverridesAll(ctx)
		}
	}
	if err != nil {
		return nil, usecase.Internal("REPO", "list feature flags failed", err)
	}

	now := time.Now().UTC()
	items := make([]FlagSummaryResponse, 0, len(flags))
	for i := range flags {
		f := &flags[i]
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(f.ApplicationID)) {
			continue
		}
		if in.Lifecycle != "" && string(f.Lifecycle) != in.Lifecycle {
			continue
		}
		if in.InCode == "true" && !f.InCode {
			continue
		}
		if in.InCode == "false" && f.InCode {
			continue
		}
		if in.Killed == "true" && !f.Killed {
			continue
		}
		if in.Killed == "false" && f.Killed {
			continue
		}
		if in.PastReview && !f.IsPastReview(now) {
			continue
		}
		items = append(items, flagSummaryToDTO(f, appCodeByID[f.ApplicationID], ovCounts[f.ID], now))
	}
	return &apicommon.Out[FlagListResponse]{Body: FlagListResponse{Items: items}}, nil
}

type listByAppInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
}

func (s *State) listByApp(ctx context.Context, in *listByAppInput) (*apicommon.Out[ApplicationFlagListResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	flags, err := s.Repo.ListByApplication(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list feature flags failed", err)
	}
	ovCounts, err := s.Repo.CountOverridesByApplication(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "count overrides failed", err)
	}
	rev, err := s.Repo.CurrentRevision(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "read revision failed", err)
	}
	now := time.Now().UTC()
	items := make([]FlagSummaryResponse, 0, len(flags))
	for i := range flags {
		items = append(items, flagSummaryToDTO(&flags[i], app.Code, ovCounts[flags[i].ID], now))
	}
	return &apicommon.Out[ApplicationFlagListResponse]{
		Body: ApplicationFlagListResponse{
			ApplicationCode: app.Code,
			Revision:        rev,
			Items:           items,
		},
	}, nil
}

type flagKeyInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Key     string `path:"key" doc:"Feature flag key"`
}

func (s *State) getFlag(ctx context.Context, in *flagKeyInput) (*apicommon.Out[FlagDetailResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	detail, err := s.loadFlagDetail(ctx, app, in.Key)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[FlagDetailResponse]{Body: *detail}, nil
}

type updateFlagInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Key     string `path:"key" doc:"Feature flag key"`
	Body    UpdateFlagRequest
}

func (s *State) updateFlag(ctx context.Context, in *updateFlagInput) (*apicommon.Out[FlagDetailResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	cmd := operations.UpdateFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             in.Key,
		Killed:          in.Body.Killed,
		ClearDefault:    in.Body.ClearDefaultOverride,
		RotateSalt:      in.Body.RotateSalt,
	}
	if in.Body.DefaultOverride != nil {
		cmd.SetDefault = true
		cmd.DefaultOverride = in.Body.DefaultOverride
	}
	if in.Body.Rules != nil {
		cmd.SetRules = true
		cmd.Rules = ruleDTOsToDomain(in.Body.Rules)
	}
	ec := auth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.UpdateFlag(s.Repo), cmd, ec); err != nil {
		return nil, err
	}
	detail, err := s.loadFlagDetail(ctx, app, in.Key)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[FlagDetailResponse]{Body: *detail}, nil
}

func (s *State) deleteOrphan(ctx context.Context, in *flagKeyInput) (*apicommon.Empty, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveAndConfineApp(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	ec := auth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteOrphanFlag(s.Repo), operations.DeleteOrphanFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             in.Key,
	}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

type listByClientInput struct {
	ClientID string `path:"clientId" doc:"Client ID (clt_...) or client identifier slug"`
}

func (s *State) listByClient(ctx context.Context, in *listByClientInput) (*apicommon.Out[ClientFlagListResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		return nil, err
	}
	clt, err := s.resolveClient(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}

	configs, err := s.ClientConfigs.FindByClient(ctx, string(clt.ID))
	if err != nil {
		return nil, usecase.Internal("REPO", "list client application configs failed", err)
	}
	enabledApps := make(map[ids.ApplicationID]bool, len(configs))
	for _, c := range configs {
		if c.Enabled {
			enabledApps[c.ApplicationID] = true
		}
	}

	apps, err := s.Apps.FindWithFilters(ctx, nil, nil)
	if err != nil {
		return nil, usecase.Internal("REPO", "list applications failed", err)
	}
	appCodeByID := make(map[ids.ApplicationID]string, len(apps))
	for _, a := range apps {
		appCodeByID[a.ID] = a.Code
	}

	ovs, err := s.Repo.ListOverridesByClient(ctx, clt.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list client overrides failed", err)
	}
	ovByFlag := make(map[ids.FeatureFlagID]featureflag.ClientOverride, len(ovs))
	relevantApps := make(map[ids.ApplicationID]bool, len(enabledApps)+len(ovs))
	for appID := range enabledApps {
		relevantApps[appID] = true
	}
	for _, o := range ovs {
		ovByFlag[o.FlagID] = o
		relevantApps[o.ApplicationID] = true
	}

	appIDs := make([]ids.ApplicationID, 0, len(relevantApps))
	for appID := range relevantApps {
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(appID)) {
			continue
		}
		appIDs = append(appIDs, appID)
	}

	allFlags, err := s.Repo.ListByApplications(ctx, appIDs)
	if err != nil {
		return nil, usecase.Internal("REPO", "list feature flags failed", err)
	}

	evalCtx := featureflag.EvalContext{Client: string(clt.ID)}
	items := make([]ClientFlagItemResponse, 0)
	for i := range allFlags {
		f := &allFlags[i]
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(f.ApplicationID)) {
			continue
		}
		ov, hasOv := ovByFlag[f.ID]
		if !enabledApps[f.ApplicationID] && !hasOv {
			continue
		}
		var flagOvs []featureflag.ClientOverride
		var ovDTO *ClientOverrideResponse
		if hasOv {
			ov.ClientIdentifier = clt.Identifier
			flagOvs = []featureflag.ClientOverride{ov}
			d := overrideToDTO(ov, clt.Identifier, clt.Name)
			ovDTO = &d
		}
		res := featureflag.Evaluate(f, flagOvs, evalCtx)
		items = append(items, ClientFlagItemResponse{
			ApplicationID:   string(f.ApplicationID),
			ApplicationCode: appCodeByID[f.ApplicationID],
			Key:             f.Key,
			ValueType:       string(f.ValueType),
			AllowedValues:   nonNilStrings(f.AllowedValues),
			CodeDefault:     f.CodeDefault,
			DefaultOverride: f.DefaultOverride,
			Description:     f.Description,
			Lifecycle:       string(f.Lifecycle),
			Governance:      string(f.Governance),
			InCode:          f.InCode,
			Killed:          f.Killed,
			EffectiveValue:  res.Value,
			EffectiveReason: string(res.Reason),
			Override:        ovDTO,
		})
	}
	return &apicommon.Out[ClientFlagListResponse]{
		Body: ClientFlagListResponse{
			ClientID:         string(clt.ID),
			ClientIdentifier: clt.Identifier,
			Items:            items,
		},
	}, nil
}

// ── helpers ────────────────────────────────────────────────────────────────

func (s *State) resolveAndConfineApp(ctx context.Context, ac *auth.AuthContext, appCode string) (*application.Application, error) {
	app, err := s.Apps.FindByCode(ctx, appCode)
	if err != nil {
		return nil, usecase.Internal("REPO", "find application failed", err)
	}
	if ac.IsApplicationScoped() || !ac.IsAnchor() {
		if app == nil || !ac.CanAccessApplication(string(app.ID)) {
			return nil, httperror.Forbidden("Not authorised for application '" + appCode + "'")
		}
	}
	if app == nil {
		return nil, httperror.NotFound("Application", appCode)
	}
	return app, nil
}

func (s *State) resolveClient(ctx context.Context, ref string) (*client.Client, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, httperror.NotFound("Client", ref)
	}
	clt, err := s.Clients.FindByID(ctx, ref)
	if err != nil {
		return nil, usecase.Internal("REPO", "find client by id failed", err)
	}
	if clt != nil {
		return clt, nil
	}
	clt, err = s.Clients.FindByIdentifier(ctx, ref)
	if err != nil {
		return nil, usecase.Internal("REPO", "find client by identifier failed", err)
	}
	if clt == nil {
		return nil, httperror.NotFound("Client", ref)
	}
	return clt, nil
}

func (s *State) loadFlagDetail(ctx context.Context, app *application.Application, key string) (*FlagDetailResponse, error) {
	fl, err := s.Repo.FindByAppAndKey(ctx, app.ID, key)
	if err != nil {
		return nil, usecase.Internal("REPO", "find feature flag failed", err)
	}
	if fl == nil {
		return nil, httperror.NotFound("FeatureFlag", key)
	}
	ovs, err := s.Repo.ListOverridesByFlagWithClient(ctx, fl.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list client overrides failed", err)
	}
	ovDTOs := make([]ClientOverrideResponse, 0, len(ovs))
	for _, o := range ovs {
		ovDTOs = append(ovDTOs, overrideToDTO(o, o.ClientIdentifier, o.ClientName))
	}
	now := time.Now().UTC()
	return &FlagDetailResponse{
		ID:              string(fl.ID),
		ApplicationID:   string(fl.ApplicationID),
		ApplicationCode: app.Code,
		Key:             fl.Key,
		ValueType:       string(fl.ValueType),
		AllowedValues:   nonNilStrings(fl.AllowedValues),
		CodeDefault:     fl.CodeDefault,
		Description:     fl.Description,
		Lifecycle:       string(fl.Lifecycle),
		Governance:      string(fl.Governance),
		ExposeToClient:  fl.ExposeToClient,
		ReviewAfter:     fl.ReviewAfter,
		PastReview:      fl.IsPastReview(now),
		InCode:          fl.InCode,
		Killed:          fl.Killed,
		DefaultOverride: fl.DefaultOverride,
		Rules:           rulesToDTO(fl.Rules),
		Salt:            fl.Salt,
		Version:         fl.Version,
		ClientOverrides: ovDTOs,
		CreatedAt:       jsontime.New(fl.CreatedAt),
		UpdatedAt:       jsontime.New(fl.UpdatedAt),
	}, nil
}

func flagSummaryToDTO(f *featureflag.Flag, appCode string, ovCount int, now time.Time) FlagSummaryResponse {
	return FlagSummaryResponse{
		ID:              string(f.ID),
		ApplicationID:   string(f.ApplicationID),
		ApplicationCode: appCode,
		Key:             f.Key,
		ValueType:       string(f.ValueType),
		AllowedValues:   nonNilStrings(f.AllowedValues),
		CodeDefault:     f.CodeDefault,
		Description:     f.Description,
		Lifecycle:       string(f.Lifecycle),
		Governance:      string(f.Governance),
		ExposeToClient:  f.ExposeToClient,
		ReviewAfter:     f.ReviewAfter,
		PastReview:      f.IsPastReview(now),
		InCode:          f.InCode,
		Killed:          f.Killed,
		DefaultOverride: f.DefaultOverride,
		RuleCount:       len(f.Rules),
		OverrideCount:   ovCount,
		Version:         f.Version,
		CreatedAt:       jsontime.New(f.CreatedAt),
		UpdatedAt:       jsontime.New(f.UpdatedAt),
	}
}

func overrideToDTO(o featureflag.ClientOverride, ident, name string) ClientOverrideResponse {
	return ClientOverrideResponse{
		ID:               string(o.ID),
		FlagID:           string(o.FlagID),
		ClientID:         string(o.ClientID),
		ClientIdentifier: ident,
		ClientName:       name,
		Value:            o.Value,
		SubRules:         rulesToDTO(o.SubRules),
		Locked:           o.Locked,
		Version:          o.Version,
		CreatedAt:        jsontime.New(o.CreatedAt),
		UpdatedAt:        jsontime.New(o.UpdatedAt),
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// etagMatches reports whether an If-None-Match header names etag (RFC 7232:
// comma-separated list, weak validators, or "*").
func etagMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	for part := range strings.SplitSeq(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" {
			return true
		}
		if strings.TrimPrefix(p, "W/") == want {
			return true
		}
	}
	return false
}
