package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/outbox"
	"github.com/flowcatalyst/go-sdk/outboxpgx"
	"github.com/flowcatalyst/go-sdk/tests/internal/pgtest"
)

// A USAGE row is written in the caller's transaction (a rollback leaves none), ungrouped, with the
// payload POST /api/usage/batch takes; a record the platform would refuse is never written.
func TestWriteUsageStoresARowInTheCallersTransaction(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Schema(t)
	sink := outboxpgx.NewSink(outboxpgx.Config{ClientID: "acme-id", ClientCode: "acme"})
	at := time.Date(2026, 12, 4, 10, 15, 30, 0, time.UTC)
	usage := outbox.NewUsage("shop:fulfilment:shipment:dispatched", 2, at).WithCorrelationID("corr-1")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, sink.WriteUsage(ctx, tx, usage.WithID("use-1")))
	require.NoError(t, tx.Rollback(ctx))
	assert.Empty(t, pgtest.OutboxRows(t, pool))

	tx, err = pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, sink.WriteUsage(ctx, tx, usage.WithID("use-2").WithReference("shp_9")))
	require.NoError(t, tx.Commit(ctx))

	rows := pgtest.OutboxRows(t, pool)
	require.Len(t, rows, 1)
	r := rows[0]
	assert.Equal(t, "use-2", r.ID)
	assert.Equal(t, "USAGE", r.Type)
	assert.Nil(t, r.MessageGroup)
	require.NotNil(t, r.ClientID)
	assert.Equal(t, "acme-id", *r.ClientID)
	assert.Zero(t, r.Status)
	var p map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.Payload), &p))
	assert.Equal(t, map[string]any{
		"id": "use-2", "meter": "shop:fulfilment:shipment:dispatched", "quantity": float64(2),
		"occurredAt": "2026-12-04T10:15:30Z", "clientCode": "acme", "correlationId": "corr-1", "reference": "shp_9",
	}, p)

	tx, err = pool.Begin(ctx)
	require.NoError(t, err)
	err = sink.WriteUsage(ctx, tx, usage.WithID("use-3"))
	require.NoError(t, err)
	refused := outbox.NewUsage("shop:fulfilment:shipment:dispatched", 0, at).WithCorrelationID("c")
	err = sink.WriteUsage(ctx, tx, refused)
	ue, ok := errors.AsType[*outbox.UsageError](err)
	require.True(t, ok, "err = %v", err)
	assert.Equal(t, outbox.UsageQuantityInvalid, ue.Code)
	require.NoError(t, tx.Commit(ctx))
	assert.Len(t, pgtest.OutboxRows(t, pool), 2)
}
