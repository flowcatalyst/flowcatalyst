//go:build integration

package operations_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// An application's sync binds the platform's own events only by the allowed
// codes (docs/client-lifecycle-spec.md section 4.5): a binding to any other
// platform type, a wildcard included, is a 400
// PLATFORM_EVENT_TYPE_NOT_SUBSCRIBABLE and the sync writes nothing.
//
// Mutant: drop the CheckBinding loop from SyncSubscriptions' Validate; the
// refusal assertions fail.
func TestSyncSubscriptions_RefusesThePlatformsEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.Pool(t)
	subRepo := subscription.NewRepository(pool)
	uow := testpg.NewUoW(t)
	appCode := "platevtsubapp"

	run := func(code string, eventTypes ...string) error {
		t.Helper()
		bindings := make([]operations.SyncEventTypeBindingInput, 0, len(eventTypes))
		for _, et := range eventTypes {
			bindings = append(bindings, operations.SyncEventTypeBindingInput{EventTypeCode: et})
		}
		_, err := usecaseop.Run(appAccessCtx(), uow,
			operations.SyncSubscriptions(subRepo, connection.NewRepository(pool), dispatchpool.NewRepository(pool)),
			operations.SyncSubscriptionsCommand{ApplicationCode: appCode, Subscriptions: []operations.SyncSubscriptionInput{{
				Code: code, Name: code, Target: "https://platevt.example.test/hook", EventTypes: bindings,
			}}},
			testpg.TestEC())
		return err
	}
	stored := func(code string) bool {
		t.Helper()
		s, err := subRepo.FindByCode(ctx, code, &appCode, nil)
		require.NoError(t, err)
		return s != nil
	}

	for _, refused := range []string{"platform:admin:client:*", "platform:admin:client:suspended", "platform:*:*:*"} {
		err := run("refused-sub", "platevtsubapp:orders:order:created", refused)
		require.Error(t, err, refused)
		ue := usecase.AsError(err)
		require.NotNil(t, ue)
		assert.Equal(t, usecase.KindValidation, ue.Kind, "a 400")
		assert.Equal(t, platformevents.NotSubscribableCode, ue.Code)
		assert.False(t, stored("refused-sub"), "nothing written")
	}

	require.NoError(t, run("allowed-sub",
		"platform:lifecycle:client:changed", "platform:iam:field-worker:suspended", "platevtsubapp:orders:order:created"))
	assert.True(t, stored("allowed-sub"))
}
