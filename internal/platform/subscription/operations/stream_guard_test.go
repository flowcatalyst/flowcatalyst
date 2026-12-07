package operations_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestCheckStreamBlockOnError(t *testing.T) {
	streamCodes := []string{"fleet:gps:ping:recorded", "iot:sensor:temp:sampled"}

	cases := []struct {
		name     string
		mode     common.DispatchMode
		patterns []string
		wantErr  bool
		contains string
	}{
		{
			name:     "IMMEDIATE allowed on exact STREAM match",
			mode:     common.DispatchImmediate,
			patterns: []string{"fleet:gps:ping:recorded"},
			wantErr:  false,
		},
		{
			name:     "NEXT_ON_ERROR allowed on wildcard STREAM match",
			mode:     common.DispatchNextOnError,
			patterns: []string{"fleet:gps:*:*"},
			wantErr:  false,
		},
		{
			name:     "BLOCK_ON_ERROR allowed on DURABLE event type",
			mode:     common.DispatchBlockOnError,
			patterns: []string{"orders:checkout:order:created"},
			wantErr:  false,
		},
		{
			name:     "BLOCK_ON_ERROR refused on exact STREAM match",
			mode:     common.DispatchBlockOnError,
			patterns: []string{"fleet:gps:ping:recorded"},
			wantErr:  true,
			contains: "fleet:gps:ping:recorded",
		},
		{
			name:     "BLOCK_ON_ERROR refused on wildcard STREAM match",
			mode:     common.DispatchBlockOnError,
			patterns: []string{"fleet:gps:*:recorded"},
			wantErr:  true,
			contains: "fleet:gps:ping:recorded",
		},
		{
			name:     "BLOCK_ON_ERROR refused on broad wildcard matching multiple STREAM types",
			mode:     common.DispatchBlockOnError,
			patterns: []string{"*:*:*:*"},
			wantErr:  true,
			contains: "iot:sensor:temp:sampled",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bindings []subscription.EventTypeBinding
			for _, p := range tc.patterns {
				bindings = append(bindings, subscription.NewEventTypeBinding(p))
			}
			err := operations.CheckStreamBlockOnError(tc.mode, bindings, streamCodes)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			var uerr *usecase.Error
			require.ErrorAs(t, err, &uerr)
			require.Equal(t, "STREAM_BLOCK_ON_ERROR_NOT_SUPPORTED", uerr.Code)
			require.Contains(t, uerr.Message, tc.contains)
		})
	}
}
