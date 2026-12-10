package webhook_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/webhook"
)

type orderPlaced struct {
	OrderID string  `json:"orderId"`
	Total   float64 `json:"total"`
	Lines   []struct {
		SKU      string `json:"sku"`
		Quantity int    `json:"quantity"`
	} `json:"lines"`
}

const fullBody = `{
  "attemptNumber": 2,
  "clientCode": "acme",
  "clientId": "clt_0HZXEQ5Y8JY5Z",
  "data": {"orderId":"ord_1","total":129.95,"lines":[{"sku":"SKU-42","quantity":2}],"extra":true},
  "dataContentType": "application/json",
  "id": "0J0QNBQ5D4XKA",
  "messageGroup": "sales:order:ord_1",
  "correlationId": "corr-1",
  "source": "orders:sales",
  "subject": "sales.order.ord_1",
  "time": "2026-03-14T09:30:00.123Z",
  "type": "orders:sales:order:placed",
  "someFutureMember": {"x":1}
}`

func TestParseDeliveryFull(t *testing.T) {
	d, err := webhook.ParseDelivery[orderPlaced]([]byte(fullBody))
	require.NoError(t, err)
	assert.Equal(t, "0J0QNBQ5D4XKA", d.ID)
	assert.Equal(t, "orders:sales:order:placed", d.Type)
	assert.Equal(t, 2, d.AttemptNumber)
	assert.True(t, d.Time.Equal(time.Date(2026, 3, 14, 9, 30, 0, 123_000_000, time.UTC)))
	assert.Equal(t, "application/json", d.DataContentType)
	assert.Equal(t, "orders:sales", d.Source)
	assert.Equal(t, "sales.order.ord_1", d.Subject)
	assert.Equal(t, "corr-1", d.CorrelationID)
	assert.Equal(t, "sales:order:ord_1", d.MessageGroup)
	assert.Equal(t, "clt_0HZXEQ5Y8JY5Z", d.ClientID)
	assert.Equal(t, "acme", d.ClientCode)
	assert.Equal(t, "ord_1", d.Data.OrderID)
	assert.InDelta(t, 129.95, d.Data.Total, 1e-9)
	require.Len(t, d.Data.Lines, 1)
	assert.Equal(t, 2, d.Data.Lines[0].Quantity)
}

func TestParseDeliveryRawKeepsPayload(t *testing.T) {
	var d webhook.RawDelivery
	d, err := webhook.ParseDelivery[json.RawMessage]([]byte(fullBody))
	require.NoError(t, err)
	assert.JSONEq(t, `{"orderId":"ord_1","total":129.95,"lines":[{"sku":"SKU-42","quantity":2}],"extra":true}`, string(d.Data))
}

func TestParseDeliveryMinimal(t *testing.T) {
	d, err := webhook.ParseDelivery[orderPlaced]([]byte(`{"id":"j1","type":"a:b:c:d","attemptNumber":1}`))
	require.NoError(t, err)
	assert.Equal(t, "j1", d.ID)
	assert.True(t, d.Time.IsZero())
	assert.Empty(t, d.ClientID)
	assert.Equal(t, orderPlaced{}, d.Data)
}

func TestParseDeliveryNullsAreAbsent(t *testing.T) {
	body := `{"id":"j1","type":"t","attemptNumber":3,"time":null,"dataContentType":null,"source":null,
	"subject":null,"correlationId":null,"messageGroup":null,"clientId":null,"clientCode":null,"data":null}`
	d, err := webhook.ParseDelivery[json.RawMessage]([]byte(body))
	require.NoError(t, err)
	assert.True(t, d.Time.IsZero())
	assert.Empty(t, d.Source)
	assert.Nil(t, d.Data)
}

func TestParseDeliveryDataAsStringForNonJSONPayload(t *testing.T) {
	d, err := webhook.ParseDelivery[string]([]byte(`{"id":"j","type":"t","attemptNumber":1,"data":"plain text"}`))
	require.NoError(t, err)
	assert.Equal(t, "plain text", d.Data)
}

func TestParseDeliveryMarshalRoundTrip(t *testing.T) {
	d, err := webhook.ParseDelivery[json.RawMessage]([]byte(fullBody))
	require.NoError(t, err)
	out, err := json.Marshal(d)
	require.NoError(t, err)
	d2, err := webhook.ParseDelivery[json.RawMessage](out)
	require.NoError(t, err)
	assert.Equal(t, d.ID, d2.ID)
	assert.True(t, d.Time.Equal(d2.Time))
	assert.JSONEq(t, string(d.Data), string(d2.Data))

	min, _ := json.Marshal(webhook.RawDelivery{ID: "a", Type: "b", AttemptNumber: 1})
	assert.NotContains(t, string(min), "time")
	assert.NotContains(t, string(min), "clientId")
}

func TestParseDeliveryErrors(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		code  webhook.DeliveryErrorCode
		field string
		sent  error
	}{
		{"invalid json", `{"id":`, webhook.DeliveryInvalidJSON, "", webhook.ErrDeliveryInvalidJSON},
		{"empty body", ``, webhook.DeliveryInvalidJSON, "", webhook.ErrDeliveryInvalidJSON},
		{"array", `[1]`, webhook.DeliveryNotObject, "", webhook.ErrDeliveryNotObject},
		{"data-only scalar", `"x"`, webhook.DeliveryNotObject, "", webhook.ErrDeliveryNotObject},
		{"missing id", `{"type":"t","attemptNumber":1}`, webhook.DeliveryMissingField, "id", webhook.ErrDeliveryMissingField},
		{"null id", `{"id":null,"type":"t","attemptNumber":1}`, webhook.DeliveryMissingField, "id", webhook.ErrDeliveryMissingField},
		{"empty id", `{"id":"","type":"t","attemptNumber":1}`, webhook.DeliveryMissingField, "id", webhook.ErrDeliveryMissingField},
		{"numeric id", `{"id":5,"type":"t","attemptNumber":1}`, webhook.DeliveryInvalidField, "id", webhook.ErrDeliveryInvalidField},
		{"missing type", `{"id":"i","attemptNumber":1}`, webhook.DeliveryMissingField, "type", webhook.ErrDeliveryMissingField},
		{"missing attempt", `{"id":"i","type":"t"}`, webhook.DeliveryMissingField, "attemptNumber", webhook.ErrDeliveryMissingField},
		{"attempt zero", `{"id":"i","type":"t","attemptNumber":0}`, webhook.DeliveryInvalidField, "attemptNumber", webhook.ErrDeliveryInvalidField},
		{"attempt negative", `{"id":"i","type":"t","attemptNumber":-2}`, webhook.DeliveryInvalidField, "attemptNumber", webhook.ErrDeliveryInvalidField},
		{"attempt fractional", `{"id":"i","type":"t","attemptNumber":1.5}`, webhook.DeliveryInvalidField, "attemptNumber", webhook.ErrDeliveryInvalidField},
		{"attempt string", `{"id":"i","type":"t","attemptNumber":"1"}`, webhook.DeliveryInvalidField, "attemptNumber", webhook.ErrDeliveryInvalidField},
		{"bad time", `{"id":"i","type":"t","attemptNumber":1,"time":"yesterday"}`, webhook.DeliveryInvalidField, "time", webhook.ErrDeliveryInvalidField},
		{"non-string source", `{"id":"i","type":"t","attemptNumber":1,"source":7}`, webhook.DeliveryInvalidField, "source", webhook.ErrDeliveryInvalidField},
		{"contextData object", `{"id":"i","type":"t","attemptNumber":1,"contextData":{"key":"a","value":"b"}}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
		{"contextData string element", `{"id":"i","type":"t","attemptNumber":1,"contextData":["a"]}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
		{"contextData null element", `{"id":"i","type":"t","attemptNumber":1,"contextData":[null]}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
		{"contextData missing value", `{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":"a"}]}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
		{"contextData numeric value", `{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":"a","value":1}]}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
		{"contextData null key", `{"id":"i","type":"t","attemptNumber":1,"contextData":[{"key":null,"value":"b"}]}`, webhook.DeliveryInvalidField, "contextData", webhook.ErrDeliveryInvalidField},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := webhook.ParseDelivery[json.RawMessage]([]byte(tc.body))
			require.Error(t, err)
			var de *webhook.DeliveryError
			require.True(t, errors.As(err, &de))
			assert.Equal(t, tc.code, de.Code)
			assert.Equal(t, tc.field, de.Field)
			assert.ErrorIs(t, err, tc.sent)
		})
	}
}

func TestParseDeliveryDataTypeMismatch(t *testing.T) {
	_, err := webhook.ParseDelivery[orderPlaced]([]byte(`{"id":"i","type":"t","attemptNumber":1,"data":"not an object"}`))
	require.ErrorIs(t, err, webhook.ErrDeliveryInvalidData)
	assert.NotErrorIs(t, err, webhook.ErrDeliveryInvalidField)
}

func TestParseDeliveryContextData(t *testing.T) {
	body := `{"id":"j1","type":"t","attemptNumber":1,"data":{},
	"contextData":[{"key":"sourceEventId","value":"legacy-42"},{"key":"tenant","value":"acme"},{"key":"sourceEventId","value":"legacy-43"},{"key":"empty","value":"","extra":1}]}`
	d, err := webhook.ParseDelivery[json.RawMessage]([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, []webhook.ContextEntry{
		{Key: "sourceEventId", Value: "legacy-42"},
		{Key: "tenant", Value: "acme"},
		{Key: "sourceEventId", Value: "legacy-43"},
		{Key: "empty", Value: ""},
	}, d.ContextData, "in the order sent, duplicates kept, unknown members ignored")

	v, ok := d.ContextValue("sourceEventId")
	assert.True(t, ok)
	assert.Equal(t, "legacy-42", v, "the first entry of a repeated key")
	v, ok = d.ContextValue("empty")
	assert.True(t, ok)
	assert.Empty(t, v)
	_, ok = d.ContextValue("missing")
	assert.False(t, ok)

	// Round trip.
	out, err := json.Marshal(d)
	require.NoError(t, err)
	d2, err := webhook.ParseDelivery[json.RawMessage](out)
	require.NoError(t, err)
	assert.Equal(t, d.ContextData, d2.ContextData)
}

func TestParseDeliveryWithoutContextData(t *testing.T) {
	// An envelope without it (an older platform), with null, and with an
	// empty list: no entries, and a lookup finds nothing.
	for _, body := range []string{
		`{"id":"j1","type":"t","attemptNumber":1}`,
		`{"id":"j1","type":"t","attemptNumber":1,"contextData":null}`,
		`{"id":"j1","type":"t","attemptNumber":1,"contextData":[]}`,
	} {
		d, err := webhook.ParseDelivery[json.RawMessage]([]byte(body))
		require.NoError(t, err, body)
		assert.Empty(t, d.ContextData, body)
		_, ok := d.ContextValue("sourceEventId")
		assert.False(t, ok, body)
	}

	min, _ := json.Marshal(webhook.RawDelivery{ID: "a", Type: "b", AttemptNumber: 1})
	assert.NotContains(t, string(min), "contextData")
}
