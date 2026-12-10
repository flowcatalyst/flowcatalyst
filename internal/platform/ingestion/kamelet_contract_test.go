package ingestion_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
)

func TestKameletRuntimeKindContractWithPlatformConfigAndSecrets(t *testing.T) {
	// Matches what ingestor-runtime's KameletDefinition reports for camel-kamelets kafka-source.
	reported := ingestion.RuntimeKind{
		Kind:        "kamelet-kafka-source",
		Description: "Receive data from Kafka topics.",
		Settings: json.RawMessage(`[
			{"name":"topic","label":"Topic Names","type":"TEXT","required":true},
			{"name":"bootstrapServers","label":"Bootstrap Servers","type":"TEXT","required":true},
			{"name":"saslAuthType","label":"SASL Auth Type","type":"CHOICE","required":true,"choices":["NONE","PLAIN","SCRAM_SHA_256"],"defaultValue":"PLAIN"},
			{"name":"saslUsername","label":"Username","type":"TEXT","required":false},
			{"name":"saslPassword","label":"Password","type":"SECRET","required":false},
			{"name":"autoCommitEnable","label":"Auto Commit","type":"BOOLEAN","required":false,"defaultValue":"true"},
			{"name":"pollTimeoutMs","label":"Poll Timeout","type":"INTEGER","required":false,"min":"100","max":"60000","defaultValue":"5000"},
			{"name":"schemaRegistryUrl","label":"Schema Registry URL","type":"TEXT","required":false}
		]`),
	}

	assert.True(t, ingestion.Carries([]ingestion.RuntimeKind{reported}, "kamelet-kafka-source"))

	schemaFields, ok := ingestion.ParseSettingFields(reported.Settings)
	require.True(t, ok)

	validCfg := settings(t, `{
		"topic":"orders",
		"bootstrapServers":"kafka.internal:9092",
		"saslAuthType":"SCRAM_SHA_256",
		"saslUsername":"svc-orders",
		"saslPassword":"kafka-orders-password",
		"autoCommitEnable":true,
		"pollTimeoutMs":5000,
		"schemaRegistryUrl":"https://registry.internal:8081"
	}`)
	assert.Empty(t, ingestion.CheckSettings(schemaFields, validCfg))

	// Only SECRET-typed Kamelet fields become platform secret slots (not username or URLs).
	slots := ingestion.CustomSecretSlots(schemaFields, validCfg)
	require.Len(t, slots, 1)
	assert.Equal(t, "saslPassword", slots[0].Path)
	assert.Equal(t, "kafka-orders-password", slots[0].Name)

	// Invalid CHOICE or out-of-range INTEGER fails platform validation.
	badCfg := settings(t, `{
		"topic":"orders",
		"bootstrapServers":"kafka.internal:9092",
		"saslAuthType":"INVALID_MECH",
		"pollTimeoutMs":10
	}`)
	probs := ingestion.CheckSettings(schemaFields, badCfg)
	assert.ElementsMatch(t, []string{"config.saslAuthType", "config.pollTimeoutMs"}, fields(probs))

	// Save-time outbound guard blocks loopback/metadata URLs inside Kamelet custom settings.
	def := ingestion.Definition{
		Name: "Kafka orders",
		Source: ingestion.Custom{
			Type: "kamelet-kafka-source",
			Settings: map[string]any{
				"topic":             "orders",
				"bootstrapServers":  "kafka.internal:9092",
				"schemaRegistryUrl": "http://169.254.169.254/latest/meta-data",
			},
		},
		Split: ingestion.None{},
		Target: ingestion.Target{
			Kind:      ingestion.TargetDispatchJob,
			Code:      "ingest:orders:order:received",
			TargetURL: "https://hooks.example.com/orders",
			Pool:      "orders",
			Mode:      "IMMEDIATE",
			BatchSize: 100,
		},
	}
	defProblems := def.Validate()
	assert.Contains(t, fields(defProblems), "source.settings.schemaRegistryUrl")
}
