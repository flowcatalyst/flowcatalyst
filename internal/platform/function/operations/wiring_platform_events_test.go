package operations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/abi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// A function belongs to its application, so its wiring binds the platform's
// own events only by the allowed codes, as the subscription sync does
// (docs/client-lifecycle-spec.md section 4.5): a describe that subscribes to
// platform:admin:client:* is refused before anything is read or written (the
// zero WiringDeps would panic if the wiring went on).
//
// Mutant: drop the CheckBinding loop from reconcileSubscriptions; this panics
// on the nil repository instead of answering the 400.
func TestReconcileSubscriptions_RefusesThePlatformsEvents(t *testing.T) {
	f := &function.Function{ID: "fun_platevt00001", ApplicationCode: "orders", Address: "orders/notify"}
	d := &abi.Describe{Subscriptions: []abi.Subscription{
		{EventType: "orders:sales:order:created", Path: "/a"},
		{EventType: "platform:admin:client:*", Path: "/b"},
	}}

	_, _, _, err := reconcileSubscriptions(context.Background(), nil, WiringDeps{}, f, d,
		dispatchPoolRef{}, nil, usecase.ExecutionContext{}, nil)
	require.Error(t, err)
	ue := usecase.AsError(err)
	require.NotNil(t, ue)
	assert.Equal(t, usecase.KindValidation, ue.Kind)
	assert.Equal(t, platformevents.NotSubscribableCode, ue.Code)
}
