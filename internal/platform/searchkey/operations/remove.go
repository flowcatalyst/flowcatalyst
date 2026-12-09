package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// RemoveCommand is the input DTO of RemoveSearchableKey.
type RemoveCommand struct {
	ApplicationCode string `json:"applicationCode"`
	Key             string `json:"key"`
}

// RemoveSearchableKey stops indexing a key: new events and jobs get no key
// rows for it. Rows already written age out with retention. Notifies every
// node's cache inside the committing transaction.
func RemoveSearchableKey(repo *searchkey.Repository) usecaseop.Operation[RemoveCommand, KeyRemoved] {
	return usecaseop.Operation[RemoveCommand, KeyRemoved]{
		Name: "RemoveSearchableKey",
		Validate: func(_ context.Context, cmd RemoveCommand) error {
			return validateTarget(cmd.ApplicationCode, cmd.Key)
		},
		Authorize: func(ctx context.Context, _ RemoveCommand) error {
			return authorizeAnchor(ctx, auth.CanDeleteEventTypes)
		},
		Execute: func(ctx context.Context, cmd RemoveCommand, ec usecase.ExecutionContext) (usecaseop.Plan[KeyRemoved], error) {
			k, err := repo.Find(ctx, cmd.ApplicationCode, cmd.Key)
			if err != nil {
				return nil, usecase.Internal("REPO", "find failed", err)
			}
			if k == nil {
				return nil, usecase.NotFound("KEY_NOT_FOUND", "Key '"+cmd.Key+"' is not searchable for '"+cmd.ApplicationCode+"'")
			}
			event := KeyRemoved{
				Metadata:        usecase.NewEventMetadata(ec, KeyRemovedType, Source, subjectFor(k.ApplicationCode, k.Key)),
				ApplicationCode: k.ApplicationCode,
				Key:             k.Key,
			}
			return usecaseop.Delete(k, repo, event), nil
		},
	}
}
