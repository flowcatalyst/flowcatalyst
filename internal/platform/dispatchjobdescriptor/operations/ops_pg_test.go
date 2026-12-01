//go:build integration

package operations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// adminCtx is a platform administrator: anchor reach, every application (a
// user's default; testpg.AnchorCtx is not all-applications, so it would be
// confined to no application at all).
func adminCtx() context.Context {
	return testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_optestrunner1", Scope: auth.ScopeAnchor, AllApplications: true,
		Permissions: []string{"platform:messaging:dispatch-job-descriptor:create"},
	})
}

type fixture struct {
	repo *dispatchjobdescriptor.Repository
	apps *application.Repository
	uow  *usecasepgx.UnitOfWork
	// app is an application code unique to the test.
	app string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool := testpg.Pool(t)
	return fixture{
		repo: dispatchjobdescriptor.NewRepository(pool),
		apps: application.NewRepository(pool),
		uow:  testpg.NewUoW(t),
		app:  "djd" + strings.ToLower(tsid.GenerateUntyped())[5:],
	}
}

func (f fixture) create(ctx context.Context, cmd operations.CreateCommand) (operations.DescriptorCreated, error) {
	return usecaseop.Run(ctx, f.uow, operations.CreateDispatchJobDescriptor(f.repo, f.apps), cmd, testpg.TestEC())
}

func (f fixture) mustCreate(t *testing.T, code, name string) operations.DescriptorCreated {
	t.Helper()
	ev, err := f.create(adminCtx(), operations.CreateCommand{Code: code, Name: name})
	require.NoError(t, err)
	return ev
}

// committed counts the event and audit rows the envelope wrote for one
// descriptor.
func committed(t *testing.T, id, eventType string) (events, audits int) {
	t.Helper()
	ctx := context.Background()
	pool := testpg.Pool(t)
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM msg_events WHERE type = $1 AND subject = $2`,
		eventType, "platform.dispatchjobdescriptor."+id).Scan(&events))
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM aud_logs WHERE entity_id = $1`, id).Scan(&audits))
	return events, audits
}

func TestCreateDispatchJobDescriptor_PersistsAndEmits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	code := f.app + ":billing:invoice:export"
	desc := "  Pushes the invoice to accounting  "

	ev, err := f.create(adminCtx(), operations.CreateCommand{Code: "  " + code + " ", Name: "  Export invoice ", Description: &desc})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(ev.DescriptorID, "djd_"), "a typed descriptor id: %s", ev.DescriptorID)
	assert.Len(t, ev.DescriptorID, 17)

	got, err := f.repo.FindByID(ctx, ev.DescriptorID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, code, got.Code, "the code is trimmed")
	assert.Equal(t, f.app, got.ApplicationCode, "the application is the code's first segment")
	assert.Equal(t, "Export invoice", got.Name)
	require.NotNil(t, got.Description)
	assert.Equal(t, "Pushes the invoice to accounting", *got.Description)

	byCode, err := f.repo.FindByCode(ctx, code)
	require.NoError(t, err)
	require.NotNil(t, byCode)
	assert.Equal(t, ev.DescriptorID, byCode.ID)

	listed, err := f.repo.FindAll(ctx, &f.app)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, code, listed[0].Code)

	events, audits := committed(t, ev.DescriptorID, operations.DescriptorCreatedType)
	assert.Equal(t, 1, events, "the created event is committed with the row")
	assert.Equal(t, 1, audits, "the create is audited")
}

func TestCreateDispatchJobDescriptor_RejectsBadInput(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tc := range []struct {
		name, code, descName, wantCode string
	}{
		{"no code", "", "Name", "CODE_REQUIRED"},
		{"three segments", f.app + ":billing:invoice", "Name", "INVALID_CODE_FORMAT"},
		{"five segments", f.app + ":a:b:c:d", "Name", "INVALID_CODE_FORMAT"},
		{"empty segment", f.app + "::invoice:export", "Name", "INVALID_CODE_FORMAT"},
		{"code too long", f.app + ":a:b:" + strings.Repeat("x", 200), "Name", "CODE_TOO_LONG"},
		{"no name", f.app + ":billing:invoice:export", "  ", "NAME_REQUIRED"},
		{"name too long", f.app + ":billing:invoice:export", strings.Repeat("n", 256), "NAME_TOO_LONG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.create(adminCtx(), operations.CreateCommand{Code: tc.code, Name: tc.descName})
			testpg.RequireUsecaseError(t, err, usecase.KindValidation, tc.wantCode)
		})
	}
}

func TestCreateDispatchJobDescriptor_DuplicateCodeConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	code := f.app + ":billing:invoice:export"
	f.mustCreate(t, code, "First")
	_, err := f.create(adminCtx(), operations.CreateCommand{Code: code, Name: "Second"})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "CODE_EXISTS")
}

func TestUpdateDispatchJobDescriptor_ChangesNameAndClearsDescription(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	desc := "old"
	created, err := f.create(adminCtx(), operations.CreateCommand{Code: f.app + ":a:b:c", Name: "Old", Description: &desc})
	require.NoError(t, err)

	name, blank := " New name ", " "
	_, err = usecaseop.Run(adminCtx(), f.uow, operations.UpdateDispatchJobDescriptor(f.repo, f.apps),
		operations.UpdateCommand{ID: created.DescriptorID, Name: &name, Description: &blank}, testpg.TestEC())
	require.NoError(t, err)

	got, err := f.repo.FindByID(ctx, created.DescriptorID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "New name", got.Name)
	assert.Nil(t, got.Description, "a blank description clears it")
	assert.Equal(t, f.app+":a:b:c", got.Code, "the code never changes")

	events, _ := committed(t, created.DescriptorID, operations.DescriptorUpdatedType)
	assert.Equal(t, 1, events)

	missing := "djd_0000000000000"
	_, err = usecaseop.Run(adminCtx(), f.uow, operations.UpdateDispatchJobDescriptor(f.repo, f.apps),
		operations.UpdateCommand{ID: missing, Name: &name}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "DispatchJobDescriptor_NOT_FOUND")
}

func TestDeleteDispatchJobDescriptor_RemovesRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	created := f.mustCreate(t, f.app+":a:b:c", "Doomed")

	_, err := usecaseop.Run(adminCtx(), f.uow, operations.DeleteDispatchJobDescriptor(f.repo, f.apps),
		operations.DeleteCommand{ID: created.DescriptorID}, testpg.TestEC())
	require.NoError(t, err)

	got, err := f.repo.FindByID(ctx, created.DescriptorID)
	require.NoError(t, err)
	assert.Nil(t, got)
	events, audits := committed(t, created.DescriptorID, operations.DescriptorDeletedType)
	assert.Equal(t, 1, events)
	assert.Equal(t, 2, audits, "the create and the delete are both audited")
}

// A descriptor is platform-wide: a CLIENT-scoped principal cannot write one,
// even holding every descriptor permission (as for event types; the
// super-admin wildcard is the one exception, as everywhere).
func TestDispatchJobDescriptorWrites_RequireAnchorReach(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	created := f.mustCreate(t, f.app+":a:b:c", "Existing")
	clientCtx := testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_optestclient1", Scope: auth.ScopeClient, Clients: []string{"clt_someclient001"},
		AllApplications: true, Permissions: []string{
			"platform:messaging:dispatch-job-descriptor:create",
			"platform:messaging:dispatch-job-descriptor:update",
			"platform:messaging:dispatch-job-descriptor:delete",
		},
	})
	_, err := f.create(clientCtx, operations.CreateCommand{Code: f.app + ":a:b:d", Name: "Nope"})
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")
	name := "Nope"
	_, err = usecaseop.Run(clientCtx, f.uow, operations.UpdateDispatchJobDescriptor(f.repo, f.apps),
		operations.UpdateCommand{ID: created.DescriptorID, Name: &name}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")
	_, err = usecaseop.Run(clientCtx, f.uow, operations.DeleteDispatchJobDescriptor(f.repo, f.apps),
		operations.DeleteCommand{ID: created.DescriptorID}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")
}

// An application-scoped caller (an application's service account) writes
// only its own applications' descriptors, and sees only those.
func TestDispatchJobDescriptor_ApplicationScopedCallerConfined(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	ownID := testpg.EnsureApplication(t, f.app)
	other := f.app + "x"
	testpg.EnsureApplication(t, other)
	foreign := f.mustCreate(t, other+":a:b:c", "Theirs")

	scoped := testpg.WithAuth(ctx, &auth.AuthContext{
		PrincipalID: "prn_optestappsa01", Scope: auth.ScopeAnchor,
		Applications: []string{ownID}, Permissions: []string{"platform:*:*:*"},
	})
	own, err := f.create(scoped, operations.CreateCommand{Code: f.app + ":a:b:c", Name: "Mine"})
	require.NoError(t, err, "its own application's descriptor")

	_, err = f.create(scoped, operations.CreateCommand{Code: other + ":a:b:d", Name: "Not mine"})
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")
	_, err = f.create(scoped, operations.CreateCommand{Code: "nosuchapp" + f.app + ":a:b:c", Name: "Unknown app"})
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")

	name := "Hijacked"
	_, err = usecaseop.Run(scoped, f.uow, operations.UpdateDispatchJobDescriptor(f.repo, f.apps),
		operations.UpdateCommand{ID: foreign.DescriptorID, Name: &name}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")
	_, err = usecaseop.Run(scoped, f.uow, operations.DeleteDispatchJobDescriptor(f.repo, f.apps),
		operations.DeleteCommand{ID: foreign.DescriptorID}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")

	all, err := f.repo.FindAll(ctx, nil)
	require.NoError(t, err)
	visible, err := dispatchjobdescriptor.NewReach(auth.FromContext(scoped), f.apps).Visible(ctx, all)
	require.NoError(t, err)
	var ids []string
	for _, d := range visible {
		ids = append(ids, d.ID)
	}
	assert.Contains(t, ids, own.DescriptorID)
	assert.NotContains(t, ids, foreign.DescriptorID)
}
