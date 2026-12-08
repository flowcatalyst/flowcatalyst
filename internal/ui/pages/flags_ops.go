package pages

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	flagops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// FeatureFlagStore narrows *featureflag.Repository for the console UI pages.
type FeatureFlagStore interface {
	ListAll(ctx context.Context) ([]featureflag.Flag, error)
	ListByApplication(ctx context.Context, appID ids.ApplicationID) ([]featureflag.Flag, error)
	FindByAppAndKey(ctx context.Context, appID ids.ApplicationID, key string) (*featureflag.Flag, error)
	ListOverridesByFlag(ctx context.Context, flagID ids.FeatureFlagID) ([]featureflag.ClientOverride, error)
	ListOverridesByApplication(ctx context.Context, appID ids.ApplicationID) ([]featureflag.ClientOverride, error)
	ListOverridesByClient(ctx context.Context, clientID ids.ClientID) ([]featureflag.ClientOverride, error)
	CurrentRevision(ctx context.Context, appID ids.ApplicationID) (string, error)
}

// FeatureFlagApps narrows *application.Repository for the flags pages.
type FeatureFlagApps interface {
	FindByCode(ctx context.Context, code string) (*application.Application, error)
	FindWithFilters(ctx context.Context, appType, active *string) ([]application.Application, error)
}

// FeatureFlagCommands executes feature-flag mutations directly in-process via
// usecaseop.Run (no HTTP self-calls).
type FeatureFlagCommands interface {
	Update(ctx context.Context, cmd flagops.UpdateFlagCommand) error
	SetClientOverride(ctx context.Context, cmd flagops.SetClientOverrideCommand) error
	DeleteClientOverride(ctx context.Context, cmd flagops.DeleteClientOverrideCommand) error
	DeleteOrphan(ctx context.Context, cmd flagops.DeleteOrphanFlagCommand) error
}

// FeatureFlagOps wires FeatureFlagCommands against the platform repositories and UoW.
type FeatureFlagOps struct {
	Repo          *featureflag.Repository
	ClientConfigs *application.ClientConfigRepo
	UoW           *usecasepgx.UnitOfWork
}

func (o FeatureFlagOps) Update(ctx context.Context, cmd flagops.UpdateFlagCommand) error {
	_, err := usecaseop.Run(ctx, o.UoW, flagops.UpdateFlag(o.Repo), cmd, auth.NewExecutionContext(ctx))
	return err
}

func (o FeatureFlagOps) SetClientOverride(ctx context.Context, cmd flagops.SetClientOverrideCommand) error {
	_, err := usecaseop.Run(ctx, o.UoW, flagops.SetClientOverride(o.Repo, o.ClientConfigs), cmd, auth.NewExecutionContext(ctx))
	return err
}

func (o FeatureFlagOps) DeleteClientOverride(ctx context.Context, cmd flagops.DeleteClientOverrideCommand) error {
	_, err := usecaseop.Run(ctx, o.UoW, flagops.DeleteClientOverride(o.Repo, o.ClientConfigs), cmd, auth.NewExecutionContext(ctx))
	return err
}

func (o FeatureFlagOps) DeleteOrphan(ctx context.Context, cmd flagops.DeleteOrphanFlagCommand) error {
	_, err := usecaseop.Run(ctx, o.UoW, flagops.DeleteOrphanFlag(o.Repo), cmd, auth.NewExecutionContext(ctx))
	return err
}

// ClientFlagsReader provides the cross-app Feature Flags section inside /ui/clients/{id}.
type ClientFlagsReader interface {
	ListForClient(ctx context.Context, ac *auth.AuthContext, clt *client.Client) ([]cliFlagRow, error)
}

// AppFlagsReader provides the Feature Flags section inside /ui/applications/{id|code}.
type AppFlagsReader interface {
	ListForApplication(ctx context.Context, ac *auth.AuthContext, app *application.Application) ([]appFlagRow, error)
}
