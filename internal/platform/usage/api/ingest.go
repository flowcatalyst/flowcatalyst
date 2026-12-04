package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// PermIngest is the permission of POST /api/usage/batch: the counterpart of
// platform:messaging:batch:events-write, held by platform:application-service.
const PermIngest = "platform:messaging:batch:usage-write"

// IngestPath is the ingest endpoint, the API path of the USAGE outbox item type.
const IngestPath = "/api/usage/batch"

// The bounds of an item (docs/metering-spec.md section 3.2).
const (
	MaxBatchItems          = 1000
	MinQuantity      int64 = 1
	MaxQuantity      int64 = 1_000_000_000_000
	MaxReference           = 200
	MaxCorrelationID       = 100
)

var entryIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

// UsageItem is one item: a USAGE row's payload. Every member is optional to the schema, and other
// members are allowed (a later writer may add one), so that an item is refused alone
// (INVALID_ITEM), never the whole request: a whole-request refusal would be retried by the outbox
// processor forever.
type UsageItem struct {
	_             struct{}        `additionalProperties:"true"`
	ID            string          `json:"id,omitempty" doc:"The entry's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id and occurredAt the application already sent is answered DUPLICATE and counted once"`
	Meter         string          `json:"meter,omitempty" doc:"A synced meter of the caller's application, {application}:{subdomain}:{aggregate}:{meter}"`
	Quantity      json.RawMessage `json:"quantity,omitempty" doc:"A JSON integer from 1 to 1000000000000"`
	OccurredAt    string          `json:"occurredAt,omitempty" doc:"RFC 3339; decides the UTC hour, day and month the usage is counted in"`
	ClientCode    string          `json:"clientCode,omitempty" doc:"The client's identifier (or its clt_ id); the caller must reach it and the meter's application serve it"`
	CorrelationID string          `json:"correlationId,omitempty" doc:"1 to 100 characters"`
	Reference     string          `json:"reference,omitempty" doc:"Optional, at most 200 characters: the id of the thing the usage is for, never personal data"`
}

// UsageBatchRequest is the body of POST /api/usage/batch.
type UsageBatchRequest struct {
	Items []UsageItem `json:"items"`
}

// UsageResult is one item's outcome, positional. Status is the outbox processor's (SUCCESS,
// BAD_REQUEST, FORBIDDEN); Code is the contract's (ACCEPTED, DUPLICATE or the refusal); Error
// starts with the code.
type UsageResult struct {
	ID     string `json:"id"`
	Status string `json:"status" enum:"SUCCESS,BAD_REQUEST,FORBIDDEN"`
	Code   string `json:"code" enum:"ACCEPTED,DUPLICATE,METER_NOT_FOUND,METER_NOT_OWNED,CLIENT_NOT_FOUND,CLIENT_FORBIDDEN,INVALID_ITEM"`
	Error  string `json:"error,omitempty"`
}

// UsageBatchResponse is the answer of POST /api/usage/batch.
type UsageBatchResponse struct {
	Results []UsageResult `json:"results"`
}

func (s *State) ingest(ctx context.Context, req *apicommon.In[UsageBatchRequest]) (*apicommon.Out[UsageBatchResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, PermIngest); err != nil {
		return nil, err
	}
	items := req.Body.Items
	if len(items) > MaxBatchItems {
		return nil, httperror.BadRequest("BATCH_TOO_LARGE", fmt.Sprintf("max %d items per batch", MaxBatchItems))
	}
	now := s.now()
	results := make([]UsageResult, len(items))
	conf := s.confine(ac)
	var entries []usage.Entry
	var slots []int
	for i := range items {
		e, ref, err := s.prepare(ctx, conf, ac, now, &items[i])
		if err != nil {
			return nil, err
		}
		if ref != nil {
			results[i] = refused(items[i].ID, ref)
			continue
		}
		entries = append(entries, e)
		slots = append(slots, i)
	}
	if len(entries) > 0 {
		var recorded []usage.Recorded
		err := pgx.BeginTxFunc(ctx, s.UoW.Pool(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			var err error
			recorded, err = s.Ledger.Record(ctx, tx, now, entries)
			return err
		})
		if err != nil {
			return nil, usecase.Internal("USAGE", "recording the usage failed", err)
		}
		for j, i := range slots {
			code := CodeAccepted
			if !recorded[j].Accepted {
				code = CodeDuplicate
			}
			results[i] = UsageResult{ID: items[i].ID, Status: "SUCCESS", Code: code}
		}
	}
	return &apicommon.Out[UsageBatchResponse]{Body: UsageBatchResponse{Results: results}}, nil
}

// prepare checks one item, in the order: shape, meter (ownership before existence), client. A
// refusal is the item's alone; an error fails the request.
func (s *State) prepare(ctx context.Context, conf *confinement, ac *auth.AuthContext, now time.Time, it *UsageItem) (usage.Entry, *refusal, error) {
	invalid := func(format string, args ...any) (usage.Entry, *refusal, error) {
		return usage.Entry{}, &refusal{CodeInvalidItem, fmt.Sprintf(format, args...)}, nil
	}
	if !entryIDPattern.MatchString(it.ID) {
		return invalid("id is 1 to 64 characters [0-9A-Za-z_-]")
	}
	if _, err := meter.ParseCode(it.Meter); err != nil {
		return invalid("%s", err.Error())
	}
	qty, ok := parseQuantity(it.Quantity)
	if !ok {
		return invalid("quantity is a JSON integer from %d to %d", MinQuantity, MaxQuantity)
	}
	at, err := time.Parse(time.RFC3339Nano, it.OccurredAt)
	if err != nil {
		return invalid("occurredAt is an RFC 3339 instant")
	}
	at = at.UTC()
	if at.Before(s.Config.OldestAccepted(now)) || at.After(now.Add(usage.MaxAhead)) {
		return invalid("occurredAt %s is outside what the ledger holds (%d days back, %d days ahead)",
			it.OccurredAt, s.Config.WithDefaults().RetentionDays, int(usage.MaxAhead/(24*time.Hour)))
	}
	if n := len(it.CorrelationID); n == 0 || n > MaxCorrelationID || strings.TrimSpace(it.CorrelationID) == "" {
		return invalid("correlationId is 1 to %d characters", MaxCorrelationID)
	}
	if len([]rune(it.Reference)) > MaxReference {
		return invalid("reference is at most %d characters", MaxReference)
	}
	m, ref, err := conf.meter(ctx, it.Meter)
	if m == nil || err != nil {
		return usage.Entry{}, ref, err
	}
	cl, ref, err := conf.client(ctx, it.ClientCode, m)
	if cl == nil || err != nil {
		return usage.Entry{}, ref, err
	}
	return usage.Entry{
		ID: it.ID, ApplicationID: m.ApplicationID, ClientID: string(cl.ID), MeterID: m.ID, Quantity: qty,
		OccurredAt: at, CorrelationID: it.CorrelationID, Reference: it.Reference, RecordedBy: ac.PrincipalID,
	}, nil, nil
}

// parseQuantity reads a JSON integer (no fraction, no exponent) within the bounds.
func parseQuantity(raw json.RawMessage) (int64, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.ContainsAny(t, ".eE\"") {
		return 0, false
	}
	n, err := strconv.ParseInt(string(t), 10, 64)
	if err != nil || n < MinQuantity || n > MaxQuantity {
		return 0, false
	}
	return n, true
}

func refused(id string, r *refusal) UsageResult {
	status := "BAD_REQUEST"
	if r.code == CodeMeterNotOwned || r.code == CodeClientForbidden {
		status = "FORBIDDEN"
	}
	return UsageResult{ID: id, Status: status, Code: r.code, Error: r.code + ": " + r.message}
}
