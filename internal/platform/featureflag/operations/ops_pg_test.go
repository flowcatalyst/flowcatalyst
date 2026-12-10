//go:build integration

package operations_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func operatorAuth() *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID:     "prn_ff_operator",
		PrincipalType:   auth.PrincipalTypeUser,
		Scope:           auth.ScopeAnchor,
		AllApplications: true,
		Permissions:     []string{"platform:admin:flags:view", "platform:admin:flags:manage"},
	}
}

func appServiceAuth(appID ids.ApplicationID) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID:   "prn_ff_appsvc",
		PrincipalType: auth.PrincipalTypeService,
		Scope:         auth.ScopeAnchor,
		Applications:  []string{string(appID)},
		Permissions: []string{
			"platform:application-service:flags:sync",
			"platform:application-service:flags:read",
			"platform:application-service:flags:client-override",
		},
	}
}

func TestSyncPreservesRuntimeAndOrphansOmitted(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := featureflag.NewRepository(pool)
	uow := testpg.NewUoW(t)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-ops-sync"))
	otherAppID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-ops-other"))
	svcCtx := testpg.WithAuth(ctx, appServiceAuth(appID))
	opCtx := testpg.WithAuth(ctx, operatorAuth())

	// App service account cannot sync another application.
	_, err := usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   otherAppID,
		ApplicationCode: "ff-ops-other",
		Flags:           []operations.SyncFlagInput{{Key: "a.flag", ValueType: "BOOL", DefaultValue: false}},
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FORBIDDEN")

	// Initial sync creates 2 flags.
	ev1, err := usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Flags: []operations.SyncFlagInput{
			{Key: "locating.enabled", ValueType: "BOOL", DefaultValue: false, Governance: "CLIENT_MANAGED"},
			{Key: "routing.solver", ValueType: "ENUM", AllowedValues: []string{"standard", "vroom"}, DefaultValue: "standard"},
		},
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)
	assert.Equal(t, uint32(2), ev1.Created)
	assert.Equal(t, uint32(0), ev1.Updated)
	assert.Equal(t, uint32(0), ev1.Orphaned)

	rev1, err := repo.CurrentRevision(ctx, appID)
	require.NoError(t, err)

	// Re-syncing identical definitions makes 0 changes and does not bump revision.
	evNoop, err := usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Flags: []operations.SyncFlagInput{
			{Key: "locating.enabled", ValueType: "BOOL", DefaultValue: false, Governance: "CLIENT_MANAGED"},
			{Key: "routing.solver", ValueType: "ENUM", AllowedValues: []string{"standard", "vroom"}, DefaultValue: "standard"},
		},
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)
	assert.Equal(t, uint32(0), evNoop.Created)
	assert.Equal(t, uint32(0), evNoop.Updated)
	revNoop, err := repo.CurrentRevision(ctx, appID)
	require.NoError(t, err)
	assert.Equal(t, rev1, revNoop)

	// Operator sets kill switch and global default override on locating.enabled.
	killedTrue := true
	updEv, err := usecaseop.Run(opCtx, uow, operations.UpdateFlag(repo), operations.UpdateFlagCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Key:             "locating.enabled",
		Killed:          &killedTrue,
		SetDefault:      true,
		DefaultOverride: true,
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)
	assert.Equal(t, operations.FeatureFlagKilledType, updEv.EventType())

	// Second sync updates description of locating.enabled and omits routing.solver -> orphaned.
	ev2, err := usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Flags: []operations.SyncFlagInput{
			{Key: "locating.enabled", ValueType: "BOOL", DefaultValue: false, Description: "Updated desc", Governance: "CLIENT_MANAGED"},
		},
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)
	assert.Equal(t, uint32(0), ev2.Created)
	assert.Equal(t, uint32(1), ev2.Updated)
	assert.Equal(t, uint32(1), ev2.Orphaned)

	// Runtime overrides (killed=true, defaultOverride=true) MUST be preserved!
	fl, err := repo.FindByAppAndKey(ctx, appID, "locating.enabled")
	require.NoError(t, err)
	require.NotNil(t, fl)
	assert.True(t, fl.Killed)
	assert.Equal(t, true, fl.DefaultOverride)
	assert.Equal(t, "Updated desc", fl.Description)

	// Cannot delete in-code flag.
	_, err = usecaseop.Run(opCtx, uow, operations.DeleteOrphanFlag(repo), operations.DeleteOrphanFlagCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Key:             "locating.enabled",
	}, auth.NewExecutionContext(opCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindBusinessRule, "FLAG_IN_CODE")

	// Orphaned flag CAN be deleted by operator.
	delEv, err := usecaseop.Run(opCtx, uow, operations.DeleteOrphanFlag(repo), operations.DeleteOrphanFlagCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-sync",
		Key:             "routing.solver",
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)
	assert.Equal(t, operations.FeatureFlagDeletedType, delEv.EventType())

	gone, err := repo.FindByAppAndKey(ctx, appID, "routing.solver")
	require.NoError(t, err)
	assert.Nil(t, gone)
}

func TestClientOverrideGovernanceLocksAndConfinement(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := featureflag.NewRepository(pool)
	clientConfigs := application.NewClientConfigRepo(pool)
	uow := testpg.NewUoW(t)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-ops-gov"))
	svcCtx := testpg.WithAuth(ctx, appServiceAuth(appID))
	opCtx := testpg.WithAuth(ctx, operatorAuth())

	// Create 2 clients: one enabled for app, one not enabled.
	enabledClt := ids.NewClientID()
	disabledClt := ids.NewClientID()
	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status) VALUES
		($1, 'Enabled Co', 'ff-gov-en', 'ACTIVE'),
		($2, 'Disabled Co', 'ff-gov-dis', 'ACTIVE')`,
		string(enabledClt), string(disabledClt))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES ($1, $2, $3, TRUE)`,
		tsid.Generate(tsid.AppClientConfig), string(appID), string(enabledClt))
	require.NoError(t, err)

	// Sync 1 OPERATORS_ONLY flag and 1 CLIENT_MANAGED flag.
	_, err = usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Flags: []operations.SyncFlagInput{
			{Key: "ops.only", ValueType: "BOOL", DefaultValue: false, Governance: "OPERATORS_ONLY"},
			{Key: "client.managed", ValueType: "BOOL", DefaultValue: false, Governance: "CLIENT_MANAGED"},
		},
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)

	// Delegated app is refused on OPERATORS_ONLY flag.
	obo := "admin@enabled.co"
	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "ops.only",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           true,
		OnBehalfOf:      &obo,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FLAG_OPERATORS_ONLY")

	// Delegated app is refused for client not enabled for the application.
	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        disabledClt,
		SetValue:        true,
		Value:           true,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "CLIENT_NOT_ENABLED_FOR_APPLICATION")

	// Delegated app is refused if attempting to set Locked.
	lockTrue := true
	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           true,
		Locked:          &lockTrue,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FLAG_LOCK_OPERATORS_ONLY")

	// Delegated app SUCCEEDS on CLIENT_MANAGED + unlocked + enabled client.
	evSet, err := usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           true,
		OnBehalfOf:      &obo,
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)
	assert.Equal(t, operations.FeatureFlagClientOverrideSetType, evSet.EventType())
	require.NotNil(t, evSet.OnBehalfOf)
	assert.Equal(t, obo, *evSet.OnBehalfOf)

	// Operator locks the override.
	_, err = usecaseop.Run(opCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		Locked:          &lockTrue,
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)

	// Delegated app can no longer modify OR delete the locked override.
	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           false,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FLAG_LOCKED")

	_, err = usecaseop.Run(svcCtx, uow, operations.DeleteClientOverride(repo, clientConfigs), operations.DeleteClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FLAG_LOCKED")

	// Operator CAN delete the locked override.
	evDel, err := usecaseop.Run(opCtx, uow, operations.DeleteClientOverride(repo, clientConfigs), operations.DeleteClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)
	assert.Equal(t, operations.FeatureFlagClientOverrideDeletedType, evDel.EventType())

	// Delegated caller fails closed when clientConfigs is nil.
	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, nil), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           true,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindInternal, "MISCONFIGURED")

	// Delegated caller is refused for a suspended client even if enabled in app_client_configs.
	suspendedClt := ids.NewClientID()
	_, err = pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status) VALUES ($1, 'Suspended Co', 'ff-gov-susp', 'SUSPENDED')`, string(suspendedClt))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES ($1, $2, $3, TRUE)`,
		tsid.Generate(tsid.AppClientConfig), string(appID), string(suspendedClt))
	require.NoError(t, err)

	_, err = usecaseop.Run(svcCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        suspendedClt,
		SetValue:        true,
		Value:           true,
	}, auth.NewExecutionContext(svcCtx))
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "CLIENT_NOT_ENABLED_FOR_APPLICATION")

	// Human user OnBehalfOf is ignored inside operation even if supplied on command.
	spoofedOBO := "spoofed@example.com"
	evOpSet, err := usecaseop.Run(opCtx, uow, operations.SetClientOverride(repo, clientConfigs), operations.SetClientOverrideCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-gov",
		Key:             "client.managed",
		ClientID:        enabledClt,
		SetValue:        true,
		Value:           true,
		OnBehalfOf:      &spoofedOBO,
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)
	assert.Nil(t, evOpSet.OnBehalfOf)
}

func TestConcurrentSyncConvergesAndPreservesRuntimeState(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := featureflag.NewRepository(pool)
	uow := testpg.NewUoW(t)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-ops-conc"))
	svcCtx := testpg.WithAuth(ctx, appServiceAuth(appID))
	opCtx := testpg.WithAuth(ctx, operatorAuth())

	// Simulate 4 replicas booting simultaneously and syncing identical new flags.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			_, err := usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
				ApplicationID:   appID,
				ApplicationCode: "ff-ops-conc",
				Flags: []operations.SyncFlagInput{
					{Key: "boot.race", ValueType: "BOOL", DefaultValue: false, Description: "Initial"},
				},
			}, auth.NewExecutionContext(svcCtx))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	// Operator activates kill switch & sets default override.
	killed := true
	_, err := usecaseop.Run(opCtx, uow, operations.UpdateFlag(repo), operations.UpdateFlagCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-conc",
		Key:             "boot.race",
		Killed:          &killed,
		SetDefault:      true,
		DefaultOverride: true,
	}, auth.NewExecutionContext(opCtx))
	require.NoError(t, err)

	// Re-sync updates description via SyncPersister; runtime state must survive intact.
	_, err = usecaseop.Run(svcCtx, uow, operations.SyncFlags(repo), operations.SyncFlagsCommand{
		ApplicationID:   appID,
		ApplicationCode: "ff-ops-conc",
		Flags: []operations.SyncFlagInput{
			{Key: "boot.race", ValueType: "BOOL", DefaultValue: false, Description: "Updated"},
		},
	}, auth.NewExecutionContext(svcCtx))
	require.NoError(t, err)

	fl, err := repo.FindByAppAndKey(ctx, appID, "boot.race")
	require.NoError(t, err)
	require.NotNil(t, fl)
	assert.Equal(t, "Updated", fl.Description)
	assert.True(t, fl.Killed)
	assert.Equal(t, true, fl.DefaultOverride)
}
