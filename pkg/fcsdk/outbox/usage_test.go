package outbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type usageVectors struct {
	Cases []struct {
		Name             string     `json:"name"`
		Now              time.Time  `json:"now"`
		WriterClientCode string     `json:"writerClientCode"`
		Usage            usageInput `json:"usage"`
		Row              struct {
			ID           string  `json:"id"`
			Type         string  `json:"type"`
			MessageGroup *string `json:"messageGroup"`
			Payload      string  `json:"payload"`
		} `json:"row"`
	} `json:"cases"`
	Invalid []struct {
		Name             string     `json:"name"`
		WriterClientCode string     `json:"writerClientCode"`
		Usage            usageInput `json:"usage"`
		Code             string     `json:"code"`
	} `json:"invalid"`
}

type usageInput struct {
	ID            string     `json:"id"`
	Meter         string     `json:"meter"`
	Quantity      int64      `json:"quantity"`
	OccurredAt    *time.Time `json:"occurredAt"`
	ClientCode    string     `json:"clientCode"`
	CorrelationID string     `json:"correlationId"`
	Reference     string     `json:"reference"`
	MessageGroup  string     `json:"messageGroup"`
}

func (in usageInput) build() Usage {
	var at time.Time
	if in.OccurredAt != nil {
		at = *in.OccurredAt
	}
	return NewUsage(in.Meter, in.Quantity, at).WithID(in.ID).WithClientCode(in.ClientCode).
		WithCorrelationID(in.CorrelationID).WithReference(in.Reference).WithMessageGroup(in.MessageGroup)
}

func loadUsageVectors(t *testing.T) usageVectors {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(vectorDir, "outbox-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v usageVectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) == 0 || len(v.Invalid) == 0 {
		t.Fatal("outbox-usage.json has no cases")
	}
	return v
}

func TestUsageRowsMatchTheVectors(t *testing.T) {
	for _, c := range loadUsageVectors(t).Cases {
		t.Run(c.Name, func(t *testing.T) {
			now := c.Now
			cfg := Config{ClientID: "clt_writer", ClientCode: c.WriterClientCode, Now: func() time.Time { return now }}
			row, err := UsageRow(cfg, c.Usage.build())
			if err != nil {
				t.Fatal(err)
			}
			if row.ID != c.Row.ID || row.Type != c.Row.Type || row.Type != TypeUsage {
				t.Fatalf("row id/type = %s/%s, want %s/%s", row.ID, row.Type, c.Row.ID, c.Row.Type)
			}
			wantGroup := ""
			if c.Row.MessageGroup != nil {
				wantGroup = *c.Row.MessageGroup
			}
			if row.MessageGroup != wantGroup {
				t.Fatalf("message group = %q, want %q", row.MessageGroup, wantGroup)
			}
			if !bytes.Equal(row.Payload, []byte(c.Row.Payload)) {
				t.Fatalf("payload\n got %s\nwant %s", row.Payload, c.Row.Payload)
			}
			if !row.CreatedAt.Equal(now) || row.ClientID != "clt_writer" {
				t.Fatalf("created_at/client_id = %v/%s", row.CreatedAt, row.ClientID)
			}
		})
	}
}

func TestUsageRefusalsMatchTheVectors(t *testing.T) {
	for _, c := range loadUsageVectors(t).Invalid {
		t.Run(c.Name, func(t *testing.T) {
			_, err := UsageRow(Config{ClientCode: c.WriterClientCode}, c.Usage.build())
			ue, ok := errors.AsType[*UsageError](err)
			if !ok {
				t.Fatalf("err = %v, want a *UsageError %s", err, c.Code)
			}
			if ue.Code != c.Code {
				t.Fatalf("code = %s, want %s (%s)", ue.Code, c.Code, ue.Message)
			}
		})
	}
}

func TestUsageRowGeneratesAnID(t *testing.T) {
	u := NewUsage("shop:sales:order:placed", 3, time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)).WithCorrelationID("c")
	row, err := UsageRow(Config{ClientCode: "acme"}, u)
	if err != nil {
		t.Fatal(err)
	}
	if len(row.ID) != 13 {
		t.Fatalf("generated id %q, want a 13-character TSID", row.ID)
	}
	var p map[string]any
	if err := json.Unmarshal(row.Payload, &p); err != nil || p["id"] != row.ID {
		t.Fatalf("the payload's id is not the row id: %s", row.Payload)
	}
}

// outbox-usage.json is the SDK's own until the framework adopts it: compared with the framework's
// copy only when the framework has one.
func TestConformanceUsageVectorIsTheFrameworkCopyWhenItHasOne(t *testing.T) {
	theirs := filepath.Join(frameworkConformanceDir(), "outbox", "outbox-usage.json")
	b, err := os.ReadFile(theirs)
	if err != nil {
		t.Skipf("the framework has no %s yet; outbox-usage.json is the SDK's own", theirs)
	}
	a, err := os.ReadFile(filepath.Join(vectorDir, "outbox-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("testdata/conformance/outbox-usage.json differs from %s: copy the framework's file again and re-run", theirs)
	}
}
