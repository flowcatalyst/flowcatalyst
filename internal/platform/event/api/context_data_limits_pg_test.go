//go:build integration

package api

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// POST /api/events refuses context data over the limits with 400 VALIDATION
// and stores nothing; the batch (and so the outbox, which posts to it)
// refuses only the item, BAD_REQUEST in its own slot, and stores the rest.
func TestIngest_RefusesContextDataOverTheLimits(t *testing.T) {
	ctx := anchorCtx()
	pool := testpg.Pool(t)
	s := &State{Repo: event.NewRepository(pool)}

	_, err := s.create(ctx, &apicommon.In[CreateEventRequest]{Body: CreateEventRequest{
		EventType: "it:ctxcap:event:created", Source: "test://ctxcap", Data: json.RawMessage(`{}`),
		DeduplicationID: "dedup-ctxcap-single",
		ContextData:     []ContextEntryDTO{{Key: strings.Repeat("k", 101), Value: "v"}},
	}})
	var ue *usecase.Error
	require.True(t, errors.As(err, &ue), "err = %v", err)
	assert.Equal(t, usecase.KindValidation, ue.Kind)
	assert.Equal(t, "VALIDATION", ue.Code)
	assert.Contains(t, ue.Message, "contextData[0]")
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_events WHERE deduplication_id = 'dedup-ctxcap-single'`).Scan(&n))
	assert.Zero(t, n)

	out, err := s.batchIngest(ctx, &apicommon.In[BatchRequest]{Body: BatchRequest{Items: []BatchEventItem{
		{
			ID: "evctxcap00001", Type: "it:ctxcap:event:created", Source: "test://ctxcap",
			Data: json.RawMessage(`{}`), Context: entries(51),
		},
		{Type: "it:ctxcap:event:created", Source: "test://ctxcap", Data: json.RawMessage(`{}`), Context: entries(50)},
	}}})
	require.NoError(t, err)
	require.Len(t, out.Body.Results, 2)
	assert.Equal(t, BatchResultItem{
		ID: "evctxcap00001", Status: "BAD_REQUEST",
		Error: "contextData has 51 entries; at most 50 are allowed",
	}, out.Body.Results[0])
	assert.Equal(t, "SUCCESS", out.Body.Results[1].Status)
}
