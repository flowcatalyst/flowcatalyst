// Package api wires the client lifecycle routes (docs/client-lifecycle-spec.md):
// the answer an application's service account reads about the clients it has
// an entitlement row for.
package api

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// State bundles the routes' dependencies.
type State struct {
	Apps   *application.Repository
	States *clientlifecycle.Reader
	// The offboarding routes' (section 5 and 6).
	Clients      *client.Repository
	Offboardings *clientlifecycle.OffboardingRepository
	UoW          *usecasepgx.UnitOfWork
	// MinNotice is the minimum notice of an offboarding
	// (FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS); 0 is 30 days.
	MinNotice time.Duration
	// Now is the offboarding routes' clock; nil is time.Now.
	Now func() time.Time
}

const tag = "client-lifecycle"

// Register mounts the client lifecycle routes.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Get(g, "listClientStates", "/api/applications/{appCode}/client-states",
		"List the clients an application has an entitlement row for, with their state and revision (its service account)", s.list)
	apiroute.Get(g, "getClientState", "/api/applications/{appCode}/client-states/{clientId}",
		"Read one client's state for an application (its service account)", s.get)
	registerOffboardings(api, s)
}

// ClientStateResponse is what the platform says about one client to one
// application (docs/client-lifecycle-spec.md section 3.1).
type ClientStateResponse struct {
	ClientID   string    `json:"clientId" doc:"The client's id (clt_...)"`
	Identifier string    `json:"identifier" doc:"The client's identifier; it cannot be changed"`
	Status     string    `json:"status" enum:"ACTIVE,SUSPENDED,INACTIVE" doc:"The client's status"`
	Enabled    bool      `json:"enabled" doc:"The application is enabled for the client"`
	EntitledAt time.Time `json:"entitledAt" doc:"When the entitlement row was created"`
	// Offboarding is absent when there is none, or once it is cancelled or
	// reported.
	Offboarding *ClientStateOffboarding `json:"offboarding,omitempty" doc:"The open offboarding of this client for this application; absent when there is none, or once it is cancelled or reported"`
	Revision    int64                   `json:"revision" doc:"Rises with every change to any member of this answer; 0 when it has not changed since revisions began"`
}

// ClientStateOffboarding is the open offboarding of a client for the
// application (docs/client-lifecycle-spec.md section 3.1).
type ClientStateOffboarding struct {
	ID           string     `json:"id" doc:"The offboarding's id (cof_...)"`
	AnnouncedAt  time.Time  `json:"announcedAt" doc:"When the operator announced it"`
	OffboardDate time.Time  `json:"offboardDate" doc:"By when the application must have destroyed the client's data and key"`
	ClaimedAt    *time.Time `json:"claimedAt,omitempty" doc:"When the application claimed it; absent before a claim"`
}

// ClientStateListResponse is the list.
type ClientStateListResponse struct {
	Items []ClientStateResponse `json:"items"`
}

type listInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
}

type getInput struct {
	AppCode  string `path:"appCode" doc:"Application code"`
	ClientID string `path:"clientId" doc:"The client's id (clt_...)"`
}

func (s *State) list(ctx context.Context, in *listInput) (*apicommon.Out[ClientStateListResponse], error) {
	ac := auth.FromContext(ctx)
	app, err := s.reach(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	states, err := s.States.List(ctx, app.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list client states failed", err)
	}
	items := make([]ClientStateResponse, 0, len(states))
	for _, st := range states {
		if !ac.CanAccessClient(string(st.ClientID)) {
			continue
		}
		items = append(items, responseOf(st))
	}
	return &apicommon.Out[ClientStateListResponse]{Body: ClientStateListResponse{Items: items}}, nil
}

func (s *State) get(ctx context.Context, in *getInput) (*apicommon.Out[ClientStateResponse], error) {
	ac := auth.FromContext(ctx)
	app, err := s.reach(ctx, ac, in.AppCode)
	if err != nil {
		return nil, err
	}
	// A client the caller may not act for reads as absent, like one with no
	// entitlement row: the answer does not tell which.
	if !ac.CanAccessClient(in.ClientID) {
		return nil, notFound(in.ClientID)
	}
	st, err := s.States.One(ctx, app.ID, ids.ClientID(in.ClientID)) //idconv:ok path parameter names a client
	if err != nil {
		return nil, usecase.Internal("REPO", "read client state failed", err)
	}
	if st == nil {
		return nil, notFound(in.ClientID)
	}
	return &apicommon.Out[ClientStateResponse]{Body: responseOf(*st)}, nil
}

// reach checks the permission, resolves the application and confines the
// caller to the applications it reaches: an application's service account
// reads its own application only, at any tier.
func (s *State) reach(ctx context.Context, ac *auth.AuthContext, code string) (*application.Application, error) {
	if err := auth.CanReadClientStates(ac); err != nil {
		return nil, err
	}
	app, err := s.Apps.FindByCode(ctx, code)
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

func notFound(clientID string) error {
	return usecase.NotFound("CLIENT_STATE_NOT_FOUND",
		"the application has no entitlement for client "+clientID)
}

func responseOf(st clientlifecycle.State) ClientStateResponse {
	r := ClientStateResponse{
		ClientID:   string(st.ClientID),
		Identifier: st.Identifier,
		Status:     string(st.Status),
		Enabled:    st.Enabled,
		EntitledAt: st.EntitledAt,
		Revision:   st.Revision,
	}
	if o := st.Offboarding; o != nil {
		r.Offboarding = &ClientStateOffboarding{ID: o.ID, AnnouncedAt: o.AnnouncedAt, OffboardDate: o.OffboardDate, ClaimedAt: o.ClaimedAt}
	}
	return r
}
