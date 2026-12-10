package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
)

func entries(n int) []ContextEntryDTO {
	out := make([]ContextEntryDTO, n)
	for i := range out {
		out[i] = ContextEntryDTO{Key: "k", Value: "v"}
	}
	return out
}

// An event's context data holds a job's metadata limits (owner ruling
// 2026-12-10): 50 entries, keys of 100 characters, values of 1000. A key may
// repeat and an empty list is fine.
func TestContextDataProblem(t *testing.T) {
	assert.Empty(t, contextDataProblem(nil))
	assert.Empty(t, contextDataProblem([]ContextEntryDTO{}))
	assert.Empty(t, contextDataProblem(entries(dispatchjob.MaxMetadataEntries)))
	assert.Empty(t, contextDataProblem([]ContextEntryDTO{{Key: "a", Value: "1"}, {Key: "a", Value: "2"}}))
	assert.Empty(t, contextDataProblem([]ContextEntryDTO{{
		Key:   strings.Repeat("k", dispatchjob.MaxMetadataKeyLen),
		Value: strings.Repeat("v", dispatchjob.MaxMetadataValueLen),
	}}))
	// Counted in characters: 100 two-byte characters are within the key's limit.
	assert.Empty(t, contextDataProblem([]ContextEntryDTO{{Key: strings.Repeat("é", 100), Value: "v"}}))

	assert.Equal(t, "contextData has 51 entries; at most 50 are allowed",
		contextDataProblem(entries(dispatchjob.MaxMetadataEntries+1)))
	long := "contextData[1]: a key may have at most 100 characters and a value at most 1000"
	assert.Equal(t, long, contextDataProblem([]ContextEntryDTO{
		{Key: "ok", Value: "v"}, {Key: strings.Repeat("k", 101), Value: "v"},
	}))
	assert.Equal(t, long, contextDataProblem([]ContextEntryDTO{
		{Key: "ok", Value: "v"}, {Key: "k", Value: strings.Repeat("v", 1001)},
	}))
}

func TestValidateBatchItem_ContextData(t *testing.T) {
	it := BatchEventItem{Type: "app:sub:agg:created", Data: json.RawMessage(`{}`), Context: entries(51)}
	assert.Equal(t, "contextData has 51 entries; at most 50 are allowed", validateBatchItem(&it))
	it.Context = entries(50)
	assert.Empty(t, validateBatchItem(&it))
}
