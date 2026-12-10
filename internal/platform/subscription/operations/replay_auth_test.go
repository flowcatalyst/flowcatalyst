package operations_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestReplayOperations_AuthorizeEnforcesSubscriptionUpdatePermission(t *testing.T) {
	reqOp := operations.RequestSubscriptionReplay(nil, nil, nil)
	cancelOp := operations.CancelSubscriptionReplay(nil)

	cases := []struct {
		name    string
		ctx     context.Context
		wantErr bool
	}{
		{name: "no auth context", ctx: context.Background(), wantErr: true},
		{
			name: "view-only permission",
			ctx: auth.WithContext(context.Background(), &auth.AuthContext{
				PrincipalID: "prn_viewer", Scope: auth.ScopeAnchor,
				Permissions: []string{"platform:messaging:subscription:view"},
			}),
			wantErr: true,
		},
		{
			name: "subscription update permission",
			ctx: auth.WithContext(context.Background(), &auth.AuthContext{
				PrincipalID: "prn_editor", Scope: auth.ScopeAnchor,
				Permissions: []string{"platform:messaging:subscription:update"},
			}),
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqErr := reqOp.Authorize(tc.ctx, operations.RequestReplayCommand{})
			cancelErr := cancelOp.Authorize(tc.ctx, operations.CancelReplayCommand{})
			if tc.wantErr {
				var uc *usecase.Error
				require.ErrorAs(t, reqErr, &uc)
				assert.Equal(t, usecase.KindAuthorization, uc.Kind)
				require.ErrorAs(t, cancelErr, &uc)
				assert.Equal(t, usecase.KindAuthorization, uc.Kind)
			} else {
				assert.NoError(t, reqErr)
				assert.NoError(t, cancelErr)
			}
		})
	}
}
