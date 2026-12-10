package sqs

import (
	"testing"

	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// T14 (docs/spec/router-deferral-handback.md, R5): SQS answers true —
// Nack's ChangeMessageVisibility call (R3) genuinely holds the message back
// for its delay. Needs no AWS call: HonoursDelayedReturn touches no field.
func TestHonoursDelayedReturnIsTrue(t *testing.T) {
	q := &Queue{}
	if !q.HonoursDelayedReturn() {
		t.Fatal("SQS must answer true — see queue.Consumer.HonoursDelayedReturn's doc comment")
	}
}

func TestParseMessageLenientJSON(t *testing.T) {
	q := &Queue{}
	cases := []struct {
		name   string
		body   string
		wantID string
	}{
		{
			name:   "PascalCase keys",
			body:   `{"Id":"msg-1","MediationType":"HTTP","MediationTarget":"https://example.com/hook"}`,
			wantID: "msg-1",
		},
		{
			name:   "duplicate keys",
			body:   `{"id":"msg-old","id":"msg-2","mediationType":"HTTP","mediationTarget":"https://example.com/hook"}`,
			wantID: "msg-2",
		},
		{
			name:   "invalid UTF-8 in string field",
			body:   "{\"id\":\"msg-3\",\"poolCode\":\"P\xff\",\"mediationType\":\"HTTP\",\"mediationTarget\":\"https://example.com/hook\"}",
			wantID: "msg-3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body
			id, rh := "broker-1", "receipt-1"
			m, gotRH, gotBroker, err := q.parseMessage(sqstypes.Message{
				Body:          &body,
				MessageId:     &id,
				ReceiptHandle: &rh,
			})
			if err != nil {
				t.Fatalf("parseMessage failed on %s: %v", tc.name, err)
			}
			if m.ID != tc.wantID || m.MediationType != common.MediationTypeHTTP || gotRH != rh || gotBroker != id {
				t.Fatalf("unexpected parse result: msg=%+v rh=%q broker=%q", m, gotRH, gotBroker)
			}
		})
	}
}
