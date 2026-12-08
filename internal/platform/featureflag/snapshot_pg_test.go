//go:build integration

package featureflag

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

type dummyEvent struct {
	meta usecase.EventMetadata
}

func (e dummyEvent) EventID() string       { return e.meta.EventID }
func (e dummyEvent) EventType() string     { return "platform:admin:feature-flag:updated" }
func (e dummyEvent) SpecVersion() string   { return "1.0" }
func (e dummyEvent) Source() string        { return "platform:admin" }
func (e dummyEvent) Subject() string       { return "platform.feature-flag.test" }
func (e dummyEvent) Time() time.Time       { return e.meta.OccurredAt }
func (e dummyEvent) PrincipalID() string   { return e.meta.PrincipalID }
func (e dummyEvent) CorrelationID() string { return e.meta.CorrelationID }
func (e dummyEvent) CausationID() string   { return e.meta.CausationID }
func (e dummyEvent) ExecutionID() string   { return e.meta.ExecutionID }
func (e dummyEvent) MessageGroup() string  { return "test" }
func (e dummyEvent) ToDataJSON() ([]byte, error) {
	return []byte(`{"flagId":"ffg_1","applicationId":"app_1","applicationCode":"test","key":"k","killed":false,"version":1}`), nil
}

func TestTwoWatchersListenNotifyPropagation(t *testing.T) {
	ctx := t.Context()

	pool := testpg.Pool(t)
	repo := NewRepository(pool)
	uow := testpg.NewUoW(t)

	appA := ids.ApplicationID(testpg.EnsureApplication(t, "ff-watch-a"))
	appB := ids.ApplicationID(testpg.EnsureApplication(t, "ff-watch-b"))

	w1 := NewWatcher(pool, nil)
	w2 := NewWatcher(pool, nil)
	ready1 := make(chan struct{}, 1)
	ready2 := make(chan struct{}, 1)
	w1.onReady = func() {
		select {
		case ready1 <- struct{}{}:
		default:
		}
	}
	w2.onReady = func() {
		select {
		case ready2 <- struct{}{}:
		default:
		}
	}

	go w1.Run(ctx)
	go w2.Run(ctx)

	select {
	case <-ready1:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher 1 did not become ready")
	}
	select {
	case <-ready2:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher 2 did not become ready")
	}

	ch1A, unsub1A := w1.Subscribe(appA)
	defer unsub1A()
	ch2A, unsub2A := w2.Subscribe(appA)
	defer unsub2A()
	ch1B, unsub1B := w1.Subscribe(appB)
	defer unsub1B()

	// Commit a flag write for appA through UoW.
	fl, err := NewFlag(appA, "watch.test", ValueBool, nil, false)
	require.NoError(t, err)
	ec := usecase.NewExecutionContext("prn_test")
	op := usecaseop.Operation[struct{}, dummyEvent]{
		Name:      "TestSaveFlag",
		Authorize: usecaseop.Public[struct{}],
		Execute: func(_ context.Context, _ struct{}, ec usecase.ExecutionContext) (usecaseop.Plan[dummyEvent], error) {
			ev := dummyEvent{meta: usecase.NewEventMetadata(ec, "platform:admin:feature-flag:updated", "platform:admin", "s")}
			return usecaseop.Save(fl, repo, ev), nil
		},
	}
	_, err = usecaseop.Run(ctx, uow, op, struct{}{}, ec)
	require.NoError(t, err)

	// Both watchers must wake for appA.
	select {
	case <-ch1A:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher 1 did not receive notification for appA")
	}
	select {
	case <-ch2A:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher 2 did not receive notification for appA")
	}

	// appB must NOT have been woken.
	select {
	case <-ch1B:
		t.Fatal("watcher 1 received spurious wake for unrelated appB")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestSnapshotFiltersActiveEnabledClientsAndAttachesIdentifier(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := NewRepository(pool)
	uow := testpg.NewUoW(t)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-snap-filter"))

	// Create 3 clients:
	//  1) active + enabled -> MUST be included with clientIdentifier
	//  2) active + disabled in app_client_configs -> MUST be excluded
	//  3) suspended + enabled in app_client_configs -> MUST be excluded
	cActiveEnabled := ids.NewClientID()
	cActiveDisabled := ids.NewClientID()
	cSuspendedEnabled := ids.NewClientID()

	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status) VALUES
		($1, 'Acme', 'ff-acme', 'ACTIVE'),
		($2, 'Beta', 'ff-beta', 'ACTIVE'),
		($3, 'Gamma', 'ff-gamma', 'SUSPENDED')`,
		string(cActiveEnabled), string(cActiveDisabled), string(cSuspendedEnabled))
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES
		($1, $4, $5, TRUE),
		($2, $4, $6, FALSE),
		($3, $4, $7, TRUE)`,
		tsid.Generate(tsid.AppClientConfig), tsid.Generate(tsid.AppClientConfig), tsid.Generate(tsid.AppClientConfig),
		string(appID), string(cActiveEnabled), string(cActiveDisabled), string(cSuspendedEnabled))
	require.NoError(t, err)

	fl, err := NewFlag(appID, "snap.filter", ValueBool, nil, false)
	require.NoError(t, err)
	fl.DefaultOverride = false // explicit false override must survive round-trip

	saveFlag := func(f *Flag) {
		ec := usecase.NewExecutionContext("prn_test")
		op := usecaseop.Operation[struct{}, dummyEvent]{
			Name:      "SaveFlag",
			Authorize: usecaseop.Public[struct{}],
			Execute: func(_ context.Context, _ struct{}, ec usecase.ExecutionContext) (usecaseop.Plan[dummyEvent], error) {
				ev := dummyEvent{meta: usecase.NewEventMetadata(ec, "platform:admin:feature-flag:updated", "platform:admin", "s")}
				return usecaseop.Save(f, repo, ev), nil
			},
		}
		_, err := usecaseop.Run(ctx, uow, op, struct{}{}, ec)
		require.NoError(t, err)
	}
	saveOverride := func(cid ids.ClientID, val any) {
		ov := NewClientOverride(fl, cid)
		ov.Value = val
		ec := usecase.NewExecutionContext("prn_test")
		op := usecaseop.Operation[struct{}, dummyEvent]{
			Name:      "SaveOverride",
			Authorize: usecaseop.Public[struct{}],
			Execute: func(_ context.Context, _ struct{}, ec usecase.ExecutionContext) (usecaseop.Plan[dummyEvent], error) {
				ev := dummyEvent{meta: usecase.NewEventMetadata(ec, "platform:admin:feature-flag:updated", "platform:admin", "s")}
				return usecaseop.Save(ov, repo.Overrides(), ev), nil
			},
		}
		_, err := usecaseop.Run(ctx, uow, op, struct{}{}, ec)
		require.NoError(t, err)
	}

	saveFlag(fl)
	saveOverride(cActiveEnabled, true)
	saveOverride(cActiveDisabled, true)
	saveOverride(cSuspendedEnabled, true)

	snap, err := repo.BuildSnapshot(ctx, appID, "ff-snap-filter")
	require.NoError(t, err)
	assert.Equal(t, "ff-snap-filter", snap.Application)
	assert.Equal(t, "4", snap.Revision) // 1 flag + 3 overrides
	require.Len(t, snap.Flags, 1)
	assert.Equal(t, false, snap.Flags[0].DefaultValue)
	require.Len(t, snap.Flags[0].ClientOverrides, 1)

	ov, ok := snap.Flags[0].ClientOverrides[string(cActiveEnabled)]
	require.True(t, ok, "active+enabled client must be present in snapshot")
	assert.Equal(t, "ff-acme", ov.ClientIdentifier)
	assert.Equal(t, true, ov.Value)
}

func TestRepositoryCorruptEnumFailsLoudly(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := NewRepository(pool)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-corrupt"))
	badID := ids.NewFeatureFlagID()

	// Drop check constraint temporarily to simulate a corrupt row (X-06).
	testpg.WithConstraintDropped(t, pool, "ffg_flags", "ffg_flags_value_type_check", func() {
		_, err := pool.Exec(ctx, `INSERT INTO ffg_flags (id, application_id, key, value_type, allowed_values, code_default, salt)
			VALUES ($1, $2, 'corrupt.flag', 'STRING', '[]'::jsonb, '"abc"'::jsonb, 'salt')`,
			string(badID), string(appID))
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM ffg_flags WHERE id = $1`, string(badID))
		})
	})

	fl, err := repo.FindByID(ctx, badID)
	require.Error(t, err)
	assert.Nil(t, fl)
	assert.Contains(t, err.Error(), "CORRUPT_FEATURE_FLAG_VALUE_TYPE")

	list, err := repo.ListByApplication(ctx, appID)
	require.Error(t, err)
	assert.Nil(t, list)
	assert.Contains(t, err.Error(), "CORRUPT_FEATURE_FLAG_VALUE_TYPE")
}
