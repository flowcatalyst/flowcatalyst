package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// DeclareCommand is the input DTO of DeclareSearchableKey.
type DeclareCommand struct {
	// ApplicationCode is the first segment of the event types the key is found on.
	ApplicationCode string `json:"applicationCode"`
	Key             string `json:"key"`
}

// validateTarget checks the application code and key of a declare or remove.
func validateTarget(applicationCode, key string) error {
	if strings.TrimSpace(applicationCode) == "" || strings.Contains(applicationCode, ":") {
		return usecase.Validation("INVALID_APPLICATION_CODE", "applicationCode must be an application code (the first segment of an event type)")
	}
	if len(applicationCode) > 100 {
		return usecase.Validation("INVALID_APPLICATION_CODE", "applicationCode must be at most 100 characters")
	}
	if !searchkey.ValidKey(key) {
		return usecase.Validation("INVALID_KEY", "key must be 1 to 100 characters with no leading or trailing space")
	}
	return nil
}

// authorizeAnchor: a searchable key is platform-level configuration, like an
// event type, so the caller needs anchor reach (auth.CheckScopeAccess on no
// client) and the messaging permission that event type administration holds
// (the coarse check an HTTP handler would do, held here because no handler
// exists yet).
func authorizeAnchor(ctx context.Context, perm func(*auth.AuthContext) error) error {
	a := auth.FromContext(ctx)
	if err := perm(a); err != nil {
		return err
	}
	return auth.CheckScopeAccess(a, nil)
}

// DeclareSearchableKey makes a key of an application searchable: from now on
// the stream projectors index it on new events and jobs. It refuses a key
// already declared and an application past 20 keys (TOO_MANY_KEYS), and
// notifies every node's cache inside the committing transaction.
func DeclareSearchableKey(repo *searchkey.Repository) usecaseop.Operation[DeclareCommand, KeyDeclared] {
	return usecaseop.Operation[DeclareCommand, KeyDeclared]{
		Name: "DeclareSearchableKey",
		Validate: func(_ context.Context, cmd DeclareCommand) error {
			return validateTarget(cmd.ApplicationCode, cmd.Key)
		},
		Authorize: func(ctx context.Context, _ DeclareCommand) error {
			return authorizeAnchor(ctx, auth.CanCreateEventTypes)
		},
		Execute: func(ctx context.Context, cmd DeclareCommand, ec usecase.ExecutionContext) (usecaseop.Plan[KeyDeclared], error) {
			existing, err := repo.Find(ctx, cmd.ApplicationCode, cmd.Key)
			if err != nil {
				return nil, usecase.Internal("REPO", "find failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict("KEY_EXISTS", "Key '"+cmd.Key+"' is already searchable for '"+cmd.ApplicationCode+"'")
			}
			n, err := repo.CountByApplication(ctx, cmd.ApplicationCode)
			if err != nil {
				return nil, usecase.Internal("REPO", "count failed", err)
			}
			if n >= searchkey.MaxKeysPerApplication {
				return nil, searchkey.TooManyKeys()
			}
			by := ec.PrincipalID
			k := &searchkey.SearchableKey{
				ApplicationCode: cmd.ApplicationCode,
				Key:             cmd.Key,
				CreatedAt:       time.Now().UTC(),
				CreatedBy:       &by,
				Source:          searchkey.SourceUI,
			}
			event := KeyDeclared{
				Metadata:        usecase.NewEventMetadata(ec, KeyDeclaredType, Source, subjectFor(k.ApplicationCode, k.Key)),
				ApplicationCode: k.ApplicationCode,
				Key:             k.Key,
			}
			return usecaseop.Save(k, repo, event), nil
		},
	}
}
