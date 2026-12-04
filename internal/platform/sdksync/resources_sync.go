package sdksync

import (
	"context"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	resourceops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// Resources sync: POST /api/applications/{appCode}/resources/sync (docs/mcp-auth-spec.md
// section 2). An application declares the URIs it serves as an OAuth resource server (its MCP
// endpoint) and syncs them; the platform then issues tokens bound to them (RFC 8707). The
// payload is the set: an unlisted resource is deleted. A URI another application holds is
// 409 RESOURCE_TAKEN.

type syncResourceRequest struct {
	URI  string `json:"uri" doc:"The resource's URI, such as the application's MCP endpoint: https (http only on a loopback host), no query, no fragment. Stored and compared in canonical form (lower-case scheme and host, no default port)"`
	Name string `json:"name" doc:"1 to 100 characters, shown on the page where a person approves an agent"`
}

type syncResourcesRequest struct {
	Resources []syncResourceRequest `json:"resources" maxItems:"20"`
}

type syncResourcesInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    syncResourcesRequest
}

func (s *State) syncResources(ctx context.Context, in *syncResourcesInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncResources(ac); err != nil {
		return nil, err
	}
	if s.Resources == nil {
		return nil, usecase.Internal("RESOURCES", "resources sync is not wired", nil)
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}
	cmd := resourceops.SyncResourcesCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		Resources:       make([]resourceops.SyncResourceInput, 0, len(in.Body.Resources)),
	}
	for _, r := range in.Body.Resources {
		cmd.Resources = append(cmd.Resources, resourceops.SyncResourceInput{URI: r.URI, Name: r.Name})
	}
	event, err := usecaseop.Run(ctx, s.UoW, resourceops.SyncResources(s.Resources, s.IssuerOrigin), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	uris := event.SyncedURIs
	if uris == nil {
		uris = []string{}
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: event.ApplicationCode,
		Created:         event.Created,
		Updated:         event.Updated,
		Deleted:         event.Deleted,
		SyncedCodes:     uris,
	}}, nil
}

// OAuthResourceResponse is one protected resource as the operator reads it.
type OAuthResourceResponse struct {
	ID              string    `json:"id"`
	URI             string    `json:"uri"`
	ApplicationID   string    `json:"applicationId"`
	ApplicationCode string    `json:"applicationCode"`
	Name            string    `json:"name"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type listResourcesInput struct {
	ApplicationCode string `query:"applicationCode" doc:"Only this application's resources"`
}

type listResourcesOutput struct {
	Body struct {
		Resources []OAuthResourceResponse `json:"resources"`
	}
}

// listResources is GET /api/oauth/resources: the operator's view of every declared resource
// (anchor scope and the permission that reads OAuth clients).
func (s *State) listResources(ctx context.Context, in *listResourcesInput) (*listResourcesOutput, error) {
	if err := auth.CanReadOAuthClients(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if s.Resources == nil {
		return nil, usecase.Internal("RESOURCES", "resources are not wired", nil)
	}
	var code *string
	if in.ApplicationCode != "" {
		code = &in.ApplicationCode
	}
	rows, err := s.Resources.List(ctx, code)
	if err != nil {
		return nil, usecase.Internal("REPO", "list resources failed", err)
	}
	out := &listResourcesOutput{}
	out.Body.Resources = make([]OAuthResourceResponse, 0, len(rows))
	for _, r := range rows {
		out.Body.Resources = append(out.Body.Resources, resourceResponse(r))
	}
	return out, nil
}

func resourceResponse(r oauthresource.Resource) OAuthResourceResponse {
	return OAuthResourceResponse{
		ID: r.ID, URI: r.URI, ApplicationID: r.ApplicationID, ApplicationCode: r.ApplicationCode,
		Name: r.Name, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
