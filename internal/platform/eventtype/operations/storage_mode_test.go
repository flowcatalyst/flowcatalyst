package operations_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestParseStorageMode(t *testing.T) {
	m, ok := eventtype.ParseStorageMode("DURABLE")
	require.True(t, ok)
	require.Equal(t, eventtype.StorageDurable, m)

	m, ok = eventtype.ParseStorageMode("STREAM")
	require.True(t, ok)
	require.Equal(t, eventtype.StorageStream, m)

	for _, bad := range []string{"", "stream", "durable", "EPHEMERAL"} {
		_, ok := eventtype.ParseStorageMode(bad)
		require.False(t, ok, "expected %q to be rejected", bad)
	}
}

func TestEventTypeStorageModeValidation(t *testing.T) {
	bad := "INVALID"
	good := "STREAM"

	createOp := operations.CreateEventType(nil)
	err := createOp.Validate(context.Background(), operations.CreateCommand{
		Code:        "fleet:gps:ping:recorded",
		Name:        "GPS Ping",
		StorageMode: &bad,
	})
	var uerr *usecase.Error
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, "INVALID_STORAGE_MODE", uerr.Code)

	require.NoError(t, createOp.Validate(context.Background(), operations.CreateCommand{
		Code:        "fleet:gps:ping:recorded",
		Name:        "GPS Ping",
		StorageMode: &good,
	}))

	updateOp := operations.UpdateEventType(nil)
	err = updateOp.Validate(context.Background(), operations.UpdateCommand{
		ID:          "et_1",
		Name:        "GPS Ping",
		StorageMode: &bad,
	})
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, "INVALID_STORAGE_MODE", uerr.Code)

	syncOp := operations.SyncEventTypes(nil)
	err = syncOp.Validate(context.Background(), operations.SyncEventTypesCommand{
		ApplicationCode: "fleet",
		EventTypes: []operations.SyncEventTypeInput{
			{Code: "fleet:gps:ping:recorded", Name: "GPS Ping", StorageMode: &bad},
		},
	})
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, "INVALID_STORAGE_MODE", uerr.Code)
}

func TestCheckBlockingSubscriptionsForStream(t *testing.T) {
	require.NoError(t, operations.CheckBlockingSubscriptionsForStream("fleet:gps:ping:recorded", nil))

	err := operations.CheckBlockingSubscriptionsForStream("fleet:gps:ping:recorded", []string{"sub-a", "sub-b"})
	var uerr *usecase.Error
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, "STREAM_BLOCK_ON_ERROR_NOT_SUPPORTED", uerr.Code)
	require.Contains(t, uerr.Message, "sub-a, sub-b")
}
