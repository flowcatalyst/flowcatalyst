package common_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// TestMessageJSONv2WireParity pins that encoding/json/v2 marshals Message (both
// durable and STREAM payloads) byte-for-byte identically to encoding/json v1 so
// adopting json/v2 in queues, scheduler, and router never drifts the wire shape.
func TestMessageJSONv2WireParity(t *testing.T) {
	str := func(s string) *string { return &s }
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		msg  common.Message
	}{
		{
			name: "minimal durable",
			msg: common.Message{
				ID:              "djb_01",
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: "http://localhost:8080/api/dispatch/process",
			},
		},
		{
			name: "populated durable",
			msg: common.Message{
				ID:              "djb_02",
				PoolCode:        "DEFAULT",
				AuthToken:       str("tok"),
				SigningSecret:   str("sec"),
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: "http://localhost:8080/api/dispatch/process",
				MessageGroupID:  str("grp-1"),
				HighPriority:    true,
				DispatchMode:    common.DispatchBlockOnError,
			},
		},
		{
			name: "stream payload sparse",
			msg: common.Message{
				ID:              "djb_03",
				PoolCode:        "DEFAULT",
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: "http://localhost:8080/api/dispatch/stream-process",
				StreamPayload: &common.StreamPayload{
					EventID:        "evn_01",
					Code:           "app:dom:agg:ev",
					Source:         "app",
					SubscriptionID: "sub_01",
					TargetURL:      "https://example.com/hook",
					CreatedAt:      now,
					PayloadZstd:    "KLUv/QBYAA==",
				},
			},
		},
		{
			name: "stream payload populated",
			msg: common.Message{
				ID:              "djb_04",
				PoolCode:        "DEFAULT",
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: "http://localhost:8080/api/dispatch/stream-process",
				StreamPayload: &common.StreamPayload{
					EventID:          "evn_02",
					Code:             "app:dom:agg:ev",
					Source:           "app",
					Subject:          str("subj"),
					CorrelationID:    str("corr"),
					ClientID:         str("clt_1"),
					SubscriptionID:   "sub_02",
					ConnectionID:     str("con_1"),
					ServiceAccountID: str("sac_1"),
					DispatchPoolID:   str("dpl_1"),
					Queue:            str("default"),
					TargetURL:        "https://example.com/hook",
					DataOnly:         true,
					TimeoutSeconds:   30,
					MaxRetries:       3,
					Sequence:         2,
					Mode:             common.DispatchNextOnError,
					MessageGroup:     str("mg-1"),
					EventGroup:       str("eg-1"),
					IdempotencyKey:   str("idem-1"),
					CreatedAt:        now,
					NotBefore:        &now,
					ExpiresAt:        &now,
					Metadata:         []common.StreamMetadata{{Key: "k", Value: "v"}},
					PayloadZstd:      "KLUv/QBYAA==",
					ContentType:      "application/json",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v1, err := json.Marshal(tc.msg)
			require.NoError(t, err)
			v2, err := jsonv2.Marshal(tc.msg)
			require.NoError(t, err)
			assert.Equal(t, string(v1), string(v2))

			var roundTrip common.Message
			require.NoError(t, jsonv2.Unmarshal(v2, &roundTrip))
			assert.Equal(t, tc.msg, roundTrip)
		})
	}
}
