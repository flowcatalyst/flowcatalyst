package seed

import (
	"encoding/json"
	"testing"
	"time"

	jsonschema "github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	ingops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/operations"
	mailtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype/operations"
	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	resourceops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource/operations"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// seededSchema is the catalogued schema of code, resolved.
func seededSchema(t *testing.T, code string) *jsonschema.Resolved {
	t.Helper()
	var schema jsonschema.Schema
	require.NoError(t, json.Unmarshal(platformEventSchemas()[code], &schema))
	resolved, err := schema.Resolve(nil)
	require.NoError(t, err)
	return resolved
}

// dataOf is e's data as a subscriber decodes it.
func dataOf(t *testing.T, e interface{ ToDataJSON() ([]byte, error) }) map[string]any {
	t.Helper()
	raw, err := e.ToDataJSON()
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(raw, &data))
	return data
}

// Owner's decision D7 (2026-11-22): the two events whose data their seeded
// schemas refused validate in every shape their use cases emit, and in the
// shape an older instance emitted without the new fields; the schemas stay
// closed. (The Postgres-backed tests of the two use cases validate the data
// they store: application/operations event_schema_pg_test.go and
// ingestion/api config_event_schema_pg_test.go.)
func TestEmittedFieldsValidateAgainstTheSeededSchemas(t *testing.T) {
	t.Run("application updated", func(t *testing.T) {
		schema := seededSchema(t, appops.ApplicationUpdatedType)
		for name, e := range map[string]appops.ApplicationUpdated{
			"the type unchanged": {ApplicationID: "app_1", Name: "A", Type: "APPLICATION"},
			"the type changed":   {ApplicationID: "app_1", Name: "A", Type: "INTEGRATION", PreviousType: "APPLICATION"},
			"an older instance":  {ApplicationID: "app_1", Name: "A"},
		} {
			data := dataOf(t, e)
			assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
		}
		data := dataOf(t, appops.ApplicationUpdated{ApplicationID: "app_1", Name: "A", Type: "APPLICATION"})
		data["description"] = "x"
		assert.Error(t, schema.Validate(data), "the schema stays closed")
	})
	t.Run("ingestion config set", func(t *testing.T) {
		schema := seededSchema(t, ingops.IngestionConfigSetType)
		for name, e := range map[string]ingops.IngestionConfigSet{
			"no secret set": {Code: "c", Key: "k", Settings: []string{"host"}, Ingestions: []string{"c"}},
			"secrets set":   {Code: "c", Key: "k", Settings: []string{"host"}, SecretsSet: []string{"k-credential"}, Ingestions: []string{"c"}},
		} {
			data := dataOf(t, e)
			assert.Contains(t, data, "secretsSet", name)
			assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
		}
		data := dataOf(t, ingops.IngestionConfigSet{Code: "c", Key: "k", Settings: []string{"host"}, Ingestions: []string{"c"}})
		delete(data, "secretsSet")
		assert.NoError(t, schema.Validate(data), "an older instance's data without secretsSet")
		data["secretsSet"] = "k-credential"
		assert.Error(t, schema.Validate(data), "secretsSet is a list")
		data["secretsSet"] = nil
		data["warnings"] = []any{"SCHEMA_UNCHECKED"}
		assert.Error(t, schema.Validate(data), "the schema stays closed")
	})
}

// The metering events validate against their seeded schemas (docs/metering-spec.md).
func TestMeteringEventsValidateAgainstTheSeededSchemas(t *testing.T) {
	schema := seededSchema(t, meterops.MetersSyncedType)
	for name, e := range map[string]meterops.MetersSynced{
		"codes":    {ApplicationCode: "shop", Created: 1, Retired: 2, SyncedCodes: []string{"shop:a:b:c"}},
		"no codes": {ApplicationCode: "shop"},
	} {
		data := dataOf(t, e)
		assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
	}
	n := int64(10)
	for name, e := range map[string]interface{ ToDataJSON() ([]byte, error) }{
		usageops.QuotaSetType:     usageops.QuotaSet{PerHour: &n},
		usageops.QuotaRemovedType: usageops.QuotaRemoved{},
		usageops.StatementClosedType: usageops.StatementClosed{
			StatementID: "ust_1", ClientIdentifier: "acme", Period: "2026-11", ClosedAt: time.Now(), Lines: 2,
		},
		usageops.AdjustmentRecordedType: usageops.AdjustmentRecorded{AdjustmentID: "uad_1", MeterCode: "a:b:c:d", Quantity: -5, Period: "2026-12"},
	} {
		data := dataOf(t, e)
		assert.NoError(t, seededSchema(t, name).Validate(data), "%s: %v", name, data)
	}
}

// The mail type events validate against their seeded schemas (docs/mail-spec.md section 2).
func TestMailTypeEventsValidateAgainstTheSeededSchemas(t *testing.T) {
	schema := seededSchema(t, mailtypeops.MailTypesSyncedType)
	for name, e := range map[string]mailtypeops.MailTypesSynced{
		"codes":    {ApplicationCode: "shop", Created: 1, Updated: 2, SyncedCodes: []string{"shop:a:b:c"}},
		"no codes": {ApplicationCode: "shop"},
	} {
		data := dataOf(t, e)
		assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
	}
	schema = seededSchema(t, mailtypeops.MailTypeUpdatedType)
	off := int32(0)
	for name, e := range map[string]mailtypeops.MailTypeUpdated{
		"declared window": {TypeID: "mlt_1", Code: "shop:a:b:c", Essential: true},
		"window off":      {TypeID: "mlt_1", Code: "shop:a:b:c", RepeatWindowSeconds: &off},
	} {
		data := dataOf(t, e)
		assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
	}
}

// The protected-resources event validates against its seeded schema (docs/mcp-auth-spec.md).
func TestResourcesSyncedValidatesAgainstTheSeededSchema(t *testing.T) {
	schema := seededSchema(t, resourceops.ResourcesSyncedType)
	for name, e := range map[string]resourceops.ResourcesSynced{
		"uris":    {ApplicationCode: "shop", Created: 1, Deleted: 2, SyncedURIs: []string{"https://shop.example/mcp"}},
		"no uris": {ApplicationCode: "shop"},
	} {
		data := dataOf(t, e)
		assert.NoError(t, schema.Validate(data), "%s: %v", name, data)
	}
}

// The mail outcomes and the operator's mail events validate against their seeded schemas
// (docs/mail-spec.md section 9), in every shape the platform writes them, with the framework's
// member names.
func TestMailEventsValidateAgainstTheSeededSchemas(t *testing.T) {
	meta := func(ty string) usecase.EventMetadata { return usecase.EventMetadata{Type: ty} }
	full := mail.DeliveryEvent{
		MessageID: "0ABC", TypeCode: "shop:billing:invoice:issued", Reference: "invoice:1",
		ClientID: "clt_1", ClientCode: "acme", Recipient: "zoe@example.com",
	}
	bare := mail.DeliveryEvent{MessageID: "0ABC", TypeCode: "shop:billing:invoice:issued", Recipient: "zoe@example.com"}
	for _, ty := range []string{mail.DeliverySentType, mail.DeliveryDeliveredType, mail.DeliveryBouncedType, mail.DeliveryComplainedType, mail.DeliveryDroppedType} {
		schema := seededSchema(t, ty)
		for name, e := range map[string]mail.DeliveryEvent{"every member": full, "no reference, no client": bare} {
			e.Metadata = meta(ty)
			e.Permanent, e.Reason = true, "REPEAT"
			data := dataOf(t, e)
			assert.NoError(t, schema.Validate(data), "%s %s: %v", ty, name, data)
			if ty == mail.DeliveryDroppedType {
				data["reason"] = "OTHER"
				assert.Error(t, schema.Validate(data), "the drop reasons are closed")
			}
		}
	}
	for _, ty := range []string{mail.TypePausedType, mail.TypeResumedType} {
		schema := seededSchema(t, ty)
		for _, e := range []mail.TypePauseEvent{{TypeCode: "shop:a:b:c"}, {TypeCode: "shop:a:b:c", ClientID: "clt_1", ClientCode: "acme"}} {
			e.Metadata = meta(ty)
			data := dataOf(t, e)
			assert.NoError(t, schema.Validate(data), "%s: %v", ty, data)
		}
	}
	client, app, n := "clt_1", "shop", int64(5)
	for ty, e := range map[string]interface{ ToDataJSON() ([]byte, error) }{
		mailops.LimitSetType:           mailops.LimitSet{LimitID: "mlm_1", Level: "TYPE", ClientID: &client, ApplicationCode: &app, TypeCode: &app, PerDay: &n, Action: "HOLD"},
		mailops.LimitRemovedType:       mailops.LimitRemoved{LimitID: "mlm_1", Level: "CLIENT"},
		mailops.ApplicationPausedType:  mailops.ApplicationPause{PauseID: "mps_1", ApplicationCode: "shop"},
		mailops.ApplicationResumedType: mailops.ApplicationPause{PauseID: "mps_1", ApplicationCode: "shop", ClientID: &client},
		mailops.SuppressionRemovedType: mailops.SuppressionRemoved{SuppressionID: "msp_1", Reason: "BOUNCE"},
		mailops.DomainCreatedType:      mailops.DomainEvent{DomainID: "mdm_1", Domain: "mail.example.com", ClientID: &client},
		mailops.DomainVerifiedType:     mailops.DomainEvent{DomainID: "mdm_1", Domain: "mail.example.com"},
		mailops.DomainRemovedType:      mailops.DomainEvent{DomainID: "mdm_1", Domain: "mail.example.com"},
		mailops.SenderSetType:          mailops.SenderSet{SenderID: "msn_1", ApplicationCode: "shop", Code: "default", Address: "shop@mail.example.com"},
		mailops.SenderRemovedType:      mailops.SenderRemoved{SenderID: "msn_1", ApplicationCode: "shop", ClientID: &client, Code: "billing"},
		mailops.SettingsUpdatedType:    mailops.SettingsUpdated{ApplicationCode: "shop", IngestPaused: true},
	} {
		data := dataOf(t, e)
		assert.NoError(t, seededSchema(t, ty).Validate(data), "%s: %v", ty, data)
	}
}
