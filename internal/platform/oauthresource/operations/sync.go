package operations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// SyncResourceInput is one resource of a sync.
type SyncResourceInput struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// SyncResourcesCommand replaces an application's set of protected resources: the payload is
// the set.
type SyncResourcesCommand struct {
	ApplicationID   string              `json:"applicationId"`
	ApplicationCode string              `json:"applicationCode"`
	Resources       []SyncResourceInput `json:"resources"`
}

// The refusals of a resources sync. Every one refuses the whole sync; nothing is written.
const (
	CodeResourceURIInvalid = "RESOURCE_URI_INVALID"
	CodeResourceDuplicate  = "RESOURCE_DUPLICATE"
	CodeResourceInvalid    = "RESOURCE_INVALID"
	CodeResourceReserved   = "RESOURCE_RESERVED"
	CodeResourceTaken      = oauthresource.CodeResourceTaken
	codeApplicationNeeded  = "APPLICATION_REQUIRED"
)

// SyncResources makes the application's protected resources the listed set (spec section 2.1):
// a new URI is created, a listed one's name is updated, an unlisted one is deleted. A URI
// another application holds refuses the whole sync (409 RESOURCE_TAKEN); one with the origin of
// the platform's own issuer (issuerOrigin, the canonical scheme://host[:port]) is refused as
// reserved, so no application can be issued tokens for the platform itself.
//
// Authorization is the handler's (the sync permission and requireAppAccess on the application of
// the path): the op is reached only through that route.
func SyncResources(repo *oauthresource.Repository, issuerOrigin string) usecaseop.Operation[SyncResourcesCommand, ResourcesSynced] {
	return usecaseop.Operation[SyncResourcesCommand, ResourcesSynced]{
		Name:      "SyncResources",
		Validate:  func(ctx context.Context, cmd SyncResourcesCommand) error { return validateSync(cmd, issuerOrigin) },
		Authorize: usecaseop.Public[SyncResourcesCommand],
		Execute: func(ctx context.Context, cmd SyncResourcesCommand, ec usecase.ExecutionContext) (usecaseop.Plan[ResourcesSynced], error) {
			listed := make([]SyncResourceInput, 0, len(cmd.Resources))
			uris := make([]string, 0, len(cmd.Resources))
			for _, in := range cmd.Resources {
				uri, _ := oauthresource.Canonical(in.URI) // validated
				listed = append(listed, SyncResourceInput{URI: uri, Name: strings.TrimSpace(in.Name)})
				uris = append(uris, uri)
			}
			if len(uris) > 0 {
				held, err := repo.FindByURIs(ctx, uris)
				if err != nil {
					return nil, usecase.Internal("REPO", "find resources failed", err)
				}
				for _, h := range held {
					if h.ApplicationID != cmd.ApplicationID {
						return nil, usecase.Conflict(CodeResourceTaken, fmt.Sprintf(
							"the resource %s is held by application %s: a resource belongs to one application", h.URI, h.ApplicationCode))
					}
				}
			}
			existing, err := repo.FindByApplication(ctx, cmd.ApplicationID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find resources failed", err)
			}
			byURI := make(map[string]*oauthresource.Resource, len(existing))
			for i := range existing {
				byURI[existing[i].URI] = &existing[i]
			}
			now := time.Now().UTC()
			var (
				changed                   []oauthresource.Resource
				created, updated, deleted uint32
				keep                      = make(map[string]bool, len(listed))
			)
			for _, in := range listed {
				keep[in.URI] = true
				cur, ok := byURI[in.URI]
				if !ok {
					changed = append(changed, *oauthresource.New(cmd.ApplicationID, cmd.ApplicationCode, in.URI, in.Name, now))
					created++
					continue
				}
				if cur.Name == in.Name {
					continue
				}
				cur.Name, cur.UpdatedAt = in.Name, now
				changed = append(changed, *cur)
				updated++
			}
			for _, cur := range existing {
				if keep[cur.URI] {
					continue
				}
				cur.Removed = true
				changed = append(changed, cur)
				deleted++
			}
			event := ResourcesSynced{
				Metadata:        usecase.NewEventMetadata(ec, ResourcesSyncedType, ResourceSourceConst, "platform.oauth-resources."+cmd.ApplicationCode),
				ApplicationCode: cmd.ApplicationCode,
				Created:         created, Updated: updated, Deleted: deleted,
				SyncedURIs: uris,
			}
			return usecaseop.SaveAll(changed, repo, event), nil
		},
	}
}

func validateSync(cmd SyncResourcesCommand, issuerOrigin string) error {
	if strings.TrimSpace(cmd.ApplicationID) == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
		return usecase.Validation(codeApplicationNeeded, "the application is required")
	}
	if len(cmd.Resources) > oauthresource.MaxPerApplication {
		return usecase.Validation(CodeResourceInvalid, fmt.Sprintf("an application declares at most %d resources", oauthresource.MaxPerApplication))
	}
	seen := make(map[string]bool, len(cmd.Resources))
	for _, in := range cmd.Resources {
		uri, err := oauthresource.Canonical(in.URI)
		if err != nil {
			return usecase.Validation(CodeResourceURIInvalid, fmt.Sprintf("the resource %q %s", in.URI, err.Error()))
		}
		if issuerOrigin != "" && oauthresource.Origin(uri) == issuerOrigin {
			return usecase.Validation(CodeResourceReserved, fmt.Sprintf(
				"the resource %s is on the platform's own origin: an application declares its own endpoints", uri))
		}
		if seen[uri] {
			return usecase.Validation(CodeResourceDuplicate, "the resource "+uri+" is listed twice")
		}
		seen[uri] = true
		if !oauthresource.ValidName(in.Name) {
			return usecase.Validation(CodeResourceInvalid, fmt.Sprintf("the name of resource %s is 1 to %d characters", uri, oauthresource.MaxNameLength))
		}
	}
	return nil
}
