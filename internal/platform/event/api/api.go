// Package api wires the event HTTP endpoints via huma.
package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/sdk"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/streamdispatch"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// State bundles deps.
type State struct {
	Repo *event.Repository
	// Clients resolves a clientCode → client_id on ingest (client-centric
	// linkage). Nil resolves every code as unknown: an anchor's event is
	// then platform-scoped, anyone else's refused.
	Clients *client.Repository
	// Apps resolves an event type's application code → application on ingest,
	// to confine application-scoped callers to their own applications.
	// Optional only in tests: nil means every application code is unknown, so
	// an application-scoped caller is refused outright.
	Apps *application.Repository
	// Stream handles fast-path queue dispatch for STREAM-mode event types.
	// Optional: when nil, every event takes the DURABLE Postgres path.
	Stream *streamdispatch.Dispatcher
}

const tag = "events"

// Register mounts the event endpoints.
//
// The two ingest routes take the request caps the payload limits set
// (docs/payload-offload-design.md, section 8): the batch the batch cap
// (FC_INGEST_BATCH_MAX_BYTES), the single create twice the largest payload
// plus 64 KiB (payloadstore.Service.PayloadRequestMaxBytes). A larger body
// is refused 413 BODY_TOO_LARGE before the handler runs; each event's data
// is then held to the largest payload (PAYLOAD_TOO_LARGE).
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	payloads := s.Repo.Payloads()
	apiroute.Post(g, "createEvent", "/api/events", "Create a single event (SDK)", http.StatusCreated, s.create,
		apiroute.MaxBodyBytes(payloads.PayloadRequestMaxBytes()))
	apiroute.Post(g, "batchIngestEvents", "/api/events/batch", "Ingest a batch of events (SDK)", http.StatusCreated, s.batchIngest,
		apiroute.MaxBodyBytes(payloads.BatchRequestMaxBytes()))
	apiroute.Get(g, "eventFilterOptions", "/api/events/filter-options", "Distinct event types/sources/clients for filter UI", s.filterOptions)
	apiroute.Get(g, "listEventsRaw", "/api/events/list-raw", "List events with raw JSONB rows", s.listRaw)
	// SDK-compatibility alias: the SDK clients address the raw
	// collection as /api/events/raw; Go's canonical path is /list-raw. Same
	// handler.
	apiroute.Get(g, "listEventsRawAlias", "/api/events/raw", "List events raw (SDK alias of /list-raw)", s.listRaw)
	apiroute.Get(g, "listEvents", "/api/events", "List events with filters", s.list)
	apiroute.Get(g, "getEvent", "/api/events/{id}", "Get an event by id", s.getByID)

	// BFF tier — cookie-auth, SPA-facing. /bff/events mirrors the regular
	// list/detail handlers under cookie-auth.
	registerBFF(api, s, "/bff/events", "Bff", "bff-events")

	// /bff/debug/events is a SEPARATE raw-event view (write-side
	// msg_events incl. context_data). The SPA's RawEventListPage binds
	// field="eventType"/field="deduplicationId" — a different item shape
	// from the regular list — so it gets its own handler returning a bare
	// array of RawEventResponse.
	gd := apiroute.New(api, "bff-debug-events")
	apiroute.Get(gd, "listDebugEvents", "/bff/debug/events", "List raw events (debug view of msg_events)", s.listDebugRaw)
	// The list's detail counterpart: same gate, same mapper, no tenant
	// scoping — see getDebugRaw's doc comment for why.
	apiroute.Get(gd, "getDebugEvent", "/bff/debug/events/{id}", "Get a raw event by id (debug view of msg_events)", s.getDebugRaw)
}

// registerBFF mirrors Register under a different base path. Used so the
// SPA hits /bff/events with cookie-auth while SDK callers use /api/events
// with bearer-auth — the handlers are the same; the auth layer differs.
func registerBFF(api huma.API, s *State, base, opPrefix, tag string) {
	g := apiroute.New(api, tag)
	apiroute.Post(g, "batchIngestEvents"+opPrefix, base+"/batch", "Ingest a batch of events (SPA fan-out)", http.StatusCreated, s.batchIngest,
		apiroute.MaxBodyBytes(s.Repo.Payloads().BatchRequestMaxBytes()))
	apiroute.Get(g, "eventFilterOptions"+opPrefix, base+"/filter-options", "Distinct event types/sources/clients for filter UI", s.filterOptions)
	apiroute.Get(g, "listEventsRaw"+opPrefix, base+"/list-raw", "List events with raw JSONB rows", s.listRaw)
	apiroute.Get(g, "listEvents"+opPrefix, base, "List events with filters", s.list)
	apiroute.Get(g, "getEvent"+opPrefix, base+"/{id}", "Get an event by id", s.getByID)
}

// ── singular create ──────────────────────────────────────────────────────

// create is POST /api/events — the singular SDK ingest.
// Validation/normalization happens here; the
// row goes through the SAME repository insert path as the batch endpoint
// (InsertBatch with one item — event ingest bypasses the UoW per
// docs/conventions.md §3).
//
// Known divergence from the historical contract: the event repository
// deliberately has no find_by_deduplication_id, so the idempotent dedup-hit path (200 +
// isDuplicate=true returning the existing event) is not implemented —
// every accepted request inserts and responds 201 with isDuplicate=false.
// The Laravel SDK decodes CreateEventResponse on both 200 and 201, so the
// contract holds either way. dispatchJobCount is always 0
// (jobs are fanned out by the stream processor, not inline).
func (s *State) create(ctx context.Context, in *apicommon.In[CreateEventRequest]) (*apicommon.Out[CreateEventResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:batch:events-write"); err != nil {
		return nil, err
	}
	req := in.Body
	// eventType/data are schema-required; huma rejects absent fields
	// before the handler runs. Guard data here too so an explicit JSON
	// `null` doesn't slip an empty payload through.
	if len(req.Data) == 0 || string(req.Data) == "null" {
		return nil, httperror.BadRequest("VALIDATION", "data is required")
	}
	// An absent or blank source defaults to the type's application and
	// subdomain (F14, eventSource).
	if req.Source = eventSource(req.Source, req.EventType); req.Source == "" {
		return nil, httperror.BadRequest("VALIDATION", "source is required")
	}
	if msg := contextDataProblem(req.ContextData); msg != "" {
		return nil, httperror.BadRequest("VALIDATION", msg)
	}

	// Application confinement: an application-scoped caller may only ingest
	// events of its own applications (first segment of the event type).
	if ok, err := sdk.NewAppScope(s.Apps).CanAccessCode(ctx, ac, sdk.FirstSegment(req.EventType)); err != nil {
		return nil, err
	} else if !ok {
		return nil, httperror.Forbidden(eventTypeAppRefused)
	}

	// Client ID: explicit value wins; otherwise non-anchor callers default
	// to their first accessible client (the singular route only, as Java).
	// Then the ingest client guard: a non-anchor with no client is refused
	// rather than writing a platform-scoped event (F14).
	clientID := sdk.NonBlank(req.ClientID)
	if clientID == nil && !ac.IsAnchor() && len(ac.Clients) > 0 {
		clientID = &ac.Clients[0]
	}
	clientID, err := sdk.RequireWritableClient(ac, clientID)
	if err != nil {
		return nil, err
	}

	ev := event.New(req.EventType, req.Source, req.Subject, req.Data)
	if req.DeduplicationID != "" {
		ev.DeduplicationID = req.DeduplicationID
	}
	ev.ClientID = clientID
	ev.MessageGroup = req.MessageGroup
	ev.CorrelationID = req.CorrelationID
	ev.CausationID = req.CausationID
	for _, c := range req.ContextData {
		ev.Context = append(ev.Context, event.ContextEntry{Key: c.Key, Value: c.Value})
	}

	// The largest payload holds whether or not the payload table is written
	// (400 PAYLOAD_TOO_LARGE): the request cap is twice it.
	if err := s.Repo.Payloads().CheckSize(len(ev.Data)); err != nil {
		return nil, sdk.PayloadError(err)
	}
	if s.Stream != nil {
		isStream, err := s.Stream.IsStreamEvent(ctx, ev.Type)
		if err != nil {
			return nil, usecase.Internal("STREAM", "event type storage mode lookup failed", err)
		}
		if isStream {
			sres, err := s.Stream.Dispatch(ctx, []event.Event{*ev})
			if err != nil {
				return nil, usecase.Internal("STREAM", "stream dispatch failed", err)
			}
			if ferr := sres.Failed[0]; ferr != nil {
				return nil, usecase.Internal("STREAM", "stream dispatch failed", ferr)
			}
			if len(sres.DurableFallback) == 0 {
				return &apicommon.Out[CreateEventResponse]{Body: CreateEventResponse{
					Event:            createdFromEntity(ev),
					DispatchJobCount: sres.DispatchedCount + sres.MaterializedCount,
					IsDuplicate:      false,
				}}, nil
			}
		}
	}
	if _, err := s.Repo.InsertBatch(ctx, []event.Event{*ev}); err != nil {
		// The payload table refused the data (FC_PAYLOAD_TABLE_WRITES): 400
		// PAYLOAD_TOO_LARGE / PAYLOAD_NOT_TEXT, 503 PAYLOAD_STORE_UNAVAILABLE.
		if pe := sdk.PayloadError(err); pe != nil {
			return nil, pe
		}
		return nil, usecase.Internal("REPO", "insert failed", err)
	}
	return &apicommon.Out[CreateEventResponse]{Body: CreateEventResponse{
		Event:            createdFromEntity(ev),
		DispatchJobCount: 0,
		IsDuplicate:      false,
	}}, nil
}

// ── batch ingest ─────────────────────────────────────────────────────────

func (s *State) batchIngest(ctx context.Context, in *apicommon.In[BatchRequest]) (*apicommon.Out[BatchResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:batch:events-write"); err != nil {
		return nil, err
	}
	if len(in.Body.Items) > 1000 {
		return nil, httperror.BadRequest("BATCH_TOO_LARGE", "max 1000 items per batch")
	}
	// Partial success with honest per-item results (ruling 2026-09-06 #10a):
	// an invalid item reports BAD_REQUEST in its own results[] slot and the
	// valid items are still persisted. results is positional, one per item.
	results := make([]BatchResultItem, len(in.Body.Items))
	events := make([]event.Event, 0, len(in.Body.Items))
	eventSlot := make([]int, 0, len(in.Body.Items)) // events[i] → results index
	// Per-batch cache of clientCode → client_id (a batch usually shares one
	// client).
	codes := sdk.NewClientCodes(s.Clients)
	appScope := sdk.NewAppScope(s.Apps)
	now := time.Now().UTC()
	for i, it := range in.Body.Items {
		if msg := validateBatchItem(&it); msg != "" {
			results[i] = BatchResultItem{ID: it.ID, Status: "BAD_REQUEST", Error: msg}
			continue
		}
		// Application confinement (application-scoped callers only): the
		// event's application is the first segment of its type. Refused per
		// item; the rest of the batch still lands.
		ok, err := appScope.CanAccessCode(ctx, ac, sdk.FirstSegment(it.Type))
		if err != nil {
			return nil, err
		}
		if !ok {
			results[i] = BatchResultItem{ID: it.ID, Status: "BAD_REQUEST", Error: eventTypeAppRefused}
			continue
		}
		// The SDK outbox writers send data as a JSON string holding the
		// encoded object; store the object (F13, sdk.UnwrapEncodedJSON for
		// the exact rule). The singular POST /api/events is not changed.
		ev := event.New(it.Type, it.Source, it.Subject, sdk.UnwrapEncodedJSON(it.Data))
		// The producer's own time, when it sent one; createdAt (ingest
		// time, the partition key and every ordering's clock) is not moved.
		occurred, msg := batchItemTime(it.Time, now)
		if msg != "" {
			results[i] = BatchResultItem{ID: it.ID, Status: "BAD_REQUEST", Error: msg}
			continue
		}
		if occurred != nil {
			ev.Time = *occurred
		}
		if it.ID != "" {
			ev.ID = it.ID
		}
		if it.SpecVersion != "" {
			ev.SpecVersion = it.SpecVersion
		}
		if it.DeduplicationID != "" {
			ev.DeduplicationID = it.DeduplicationID
		}
		// The client: an explicit clientId wins, else clientCode resolves;
		// the caller must reach it, and only an anchor writes a
		// platform-scoped event (sdk.ResolveEventClient for the rule). A
		// refusal rejects the whole batch before anything is written; an
		// anchor's unknown code leaves the event unscoped (a fact; kept).
		clientID, err := sdk.ResolveEventClient(ctx, ac, codes, it.ClientID, it.ClientCode)
		if err != nil {
			return nil, err
		}
		ev.ClientID = clientID
		ev.MessageGroup = it.MessageGroup
		ev.CorrelationID = it.CorrelationID
		ev.CausationID = it.CausationID
		for _, c := range it.Context {
			ev.Context = append(ev.Context, event.ContextEntry{Key: c.Key, Value: c.Value})
		}
		// The largest payload holds whether or not the payload table is
		// written: the batch cap lets a request carry many payloads, never one
		// larger than the deployment accepts (BAD_REQUEST PAYLOAD_TOO_LARGE in
		// its own slot; the rest of the batch is stored).
		if err := s.Repo.Payloads().CheckSize(len(ev.Data)); err != nil {
			status, msg := sdk.PayloadItemResult(err)
			results[i] = BatchResultItem{ID: ev.ID, Status: status, Error: msg}
			continue
		}
		events = append(events, *ev)
		eventSlot = append(eventSlot, i)
	}
	durableEvents := events
	durableSlots := eventSlot
	if s.Stream != nil && len(events) > 0 {
		durableEvents = make([]event.Event, 0, len(events))
		durableSlots = make([]int, 0, len(events))
		streamEvents := make([]event.Event, 0)
		streamSlots := make([]int, 0)

		for j := range events {
			isStream, err := s.Stream.IsStreamEvent(ctx, events[j].Type)
			if err != nil {
				return nil, usecase.Internal("STREAM", "event type storage mode lookup failed", err)
			}
			if isStream {
				streamEvents = append(streamEvents, events[j])
				streamSlots = append(streamSlots, eventSlot[j])
			} else {
				durableEvents = append(durableEvents, events[j])
				durableSlots = append(durableSlots, eventSlot[j])
			}
		}

		if len(streamEvents) > 0 {
			sres, err := s.Stream.Dispatch(ctx, streamEvents)
			if err != nil {
				return nil, usecase.Internal("STREAM", "stream dispatch failed", err)
			}
			fallback := make(map[int]struct{}, len(sres.DurableFallback))
			for _, idx := range sres.DurableFallback {
				fallback[idx] = struct{}{}
			}
			for k := range streamEvents {
				if _, ok := fallback[k]; ok {
					durableEvents = append(durableEvents, streamEvents[k])
					durableSlots = append(durableSlots, streamSlots[k])
					continue
				}
				if ferr := sres.Failed[k]; ferr != nil {
					results[streamSlots[k]] = BatchResultItem{
						ID:     streamEvents[k].ID,
						Status: "INTERNAL_ERROR",
						Error:  ferr.Error(),
					}
					continue
				}
				results[streamSlots[k]] = BatchResultItem{ID: streamEvents[k].ID, Status: "SUCCESS"}
			}
		}
	}

	var refused []error
	if len(durableEvents) > 0 {
		res, err := s.Repo.Ingest(ctx, durableEvents)
		if err != nil {
			return nil, usecase.Internal("REPO", "insert batch failed", err)
		}
		refused = res.Refused
	}
	// Insert is all-or-nothing for the valid items, so each reports SUCCESS —
	// including one dropped as a deduplication repeat, which is the
	// idempotent outcome the sender wants acknowledged — except one whose
	// data the payload table refused (FC_PAYLOAD_TABLE_WRITES,
	// docs/payload-offload-design.md, sections 7 and 8): BAD_REQUEST
	// PAYLOAD_TOO_LARGE or PAYLOAD_NOT_TEXT for good, INTERNAL_ERROR
	// PAYLOAD_STORE_UNAVAILABLE to be sent again.
	for j := range durableEvents {
		if refused[j] != nil {
			status, msg := sdk.PayloadItemResult(refused[j])
			results[durableSlots[j]] = BatchResultItem{ID: durableEvents[j].ID, Status: status, Error: msg}
			continue
		}
		results[durableSlots[j]] = BatchResultItem{ID: durableEvents[j].ID, Status: "SUCCESS"}
	}
	return &apicommon.Out[BatchResponse]{Body: BatchResponse{Results: results}}, nil
}

// maxEventTimeSkew is how far ahead of the platform's clock a batch item's
// time may be: clock skew, not a future-dated event.
const maxEventTimeSkew = 5 * time.Minute

// batchItemTime parses an item's optional time. nil, "" = absent (the event
// keeps the ingest time). A value that is not RFC 3339, or that lies more
// than maxEventTimeSkew after now, is the item's error message.
func batchItemTime(v *string, now time.Time) (*time.Time, string) {
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, ""
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*v))
	if err != nil {
		return nil, "time must be an RFC 3339 timestamp (e.g. 2026-11-09T10:15:02.481Z)"
	}
	if t.After(now.Add(maxEventTimeSkew)) {
		return nil, "time is in the future (more than 5 minutes ahead of the platform's clock)"
	}
	t = t.UTC()
	return &t, ""
}

// eventTypeAppRefused is the message for an event whose application the
// (application-scoped) caller may not ingest for — unknown application code
// and inaccessible application are deliberately indistinguishable.
const eventTypeAppRefused = "event type belongs to an application this credential cannot ingest for"

// validateBatchItem mirrors the singular create's required fields (type,
// data; source defaulted by eventSource) for a batch item, whose wire type
// keeps every field optional so the SDK's snake_case aliases can coalesce.
// It stores the defaulted source on it. Returns the per-item error message,
// or "" when the item is acceptable.
func validateBatchItem(it *BatchEventItem) string {
	if strings.TrimSpace(it.Type) == "" {
		return "type is required"
	}
	if it.Source = eventSource(it.Source, it.Type); it.Source == "" {
		return "source is required"
	}
	if len(it.Data) == 0 || string(it.Data) == "null" {
		return "data is required"
	}
	return contextDataProblem(it.Context)
}

// contextDataProblem refuses an event's context data over the limits a job's
// metadata holds (owner ruling 2026-12-10): fan-out copies it onto every job
// the event raises and the delivery envelope carries it as contextData. ""
// when it is within them.
func contextDataProblem(entries []ContextEntryDTO) string {
	if len(entries) > dispatchjob.MaxMetadataEntries {
		return "contextData has " + strconv.Itoa(len(entries)) + " entries; at most " +
			strconv.Itoa(dispatchjob.MaxMetadataEntries) + " are allowed"
	}
	for i, c := range entries {
		if dispatchjob.MetadataEntryTooLong(c.Key, c.Value) {
			return "contextData[" + strconv.Itoa(i) + "]: a key may have at most " +
				strconv.Itoa(dispatchjob.MaxMetadataKeyLen) + " characters and a value at most " +
				strconv.Itoa(dispatchjob.MaxMetadataValueLen)
		}
	}
	return ""
}

// eventSource answers an event's source: the one given when it is not blank,
// else the type's `{application}:{subdomain}` (its first two segments, the
// source every platform and SDK domain event carries, e.g. "platform:admin"
// for "platform:admin:client:created"; the first segment alone when there is
// no second). Owner ruling 2026-10-12 (F14): the Java, TypeScript and
// Laravel SDKs omit an unset source. "" when the type has no application
// segment either, which the caller refuses as "source is required".
func eventSource(source, eventType string) string {
	if strings.TrimSpace(source) != "" {
		return source
	}
	app, rest, _ := strings.Cut(strings.TrimSpace(eventType), ":")
	if strings.TrimSpace(app) == "" {
		return ""
	}
	subdomain, _, _ := strings.Cut(rest, ":")
	if strings.TrimSpace(subdomain) == "" {
		return app
	}
	return app + ":" + subdomain
}

// ── list / detail ────────────────────────────────────────────────────────

type listInput struct {
	Type          string `query:"type"`
	Source        string `query:"source"`
	Subject       string `query:"subject"`
	ClientID      string `query:"clientId"`
	PrincipalID   string `query:"principalId"`
	CorrelationID string `query:"correlationId"`
	Since         string `query:"since" doc:"RFC3339 timestamp"`
	Until         string `query:"until" doc:"RFC3339 timestamp"`
	Limit         int    `query:"limit"`
	Offset        int    `query:"offset"`

	// SPA params (events.ts:50-61). `size` caps the row count; the
	// plural params are comma-separated multi-filters.
	Size         int    `query:"size" doc:"Max rows (default 50, max 1000)"`
	ClientIDs    string `query:"clientIds" doc:"CSV of client ids"`
	Applications string `query:"applications" doc:"CSV of application codes"`
	Subdomains   string `query:"subdomains" doc:"CSV of subdomains"`
	Aggregates   string `query:"aggregates" doc:"CSV of aggregates"`
	Types        string `query:"types" doc:"CSV of event types"`
}

// splitCSV splits a comma-separated value: trim, drop empties.
func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (in *listInput) toFilters() event.FilterParams {
	ts := func(v string) *time.Time {
		if v == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return &t
		}
		return nil
	}
	// `size` (SPA) and `limit` (SDK) both cap rows; size wins when set.
	limit := in.Limit
	if in.Size > 0 {
		limit = in.Size
	}
	return event.FilterParams{
		Type:          apicommon.OptStr(in.Type),
		Source:        apicommon.OptStr(in.Source),
		Subject:       apicommon.OptStr(in.Subject),
		ClientID:      apicommon.OptStr(in.ClientID),
		PrincipalID:   apicommon.OptStr(in.PrincipalID),
		CorrelationID: apicommon.OptStr(in.CorrelationID),
		Since:         ts(in.Since),
		Until:         ts(in.Until),
		Limit:         limit,
		Offset:        in.Offset,
		ClientIDs:     splitCSV(in.ClientIDs),
		Applications:  splitCSV(in.Applications),
		Subdomains:    splitCSV(in.Subdomains),
		Aggregates:    splitCSV(in.Aggregates),
		Types:         splitCSV(in.Types),
	}
}

// The list endpoints' Body is a bare JSON array — the SPA's EventListPage
// binds the returned array directly to its DataTable, so {items:[...]} would
// render zero rows.

// scopeFilters applies SQL-side tenant scoping (anchor sees all → no
// scoping); a non-anchor reads its own clients' events and the client-less
// events of ordinary applications, not the platform's own client-less
// control-plane events. Without it a non-anchor holding event:view could read any
// tenant's events by passing arbitrary clientId/clientIds filters — the
// caller-controlled filters must only narrow within the principal's own
// tenants. Same pattern as scheduledjob's list.
func scopeFilters(ac *auth.AuthContext, f event.FilterParams) event.FilterParams {
	if !ac.IsAnchor() {
		clients := ac.Clients
		f.AccessibleClientIDs = &clients
	}
	return f
}

// readConfinement answers the application codes a read endpoint is confined to
// for ac (F20): none for a caller holding the messaging view permission (as
// before) or reaching every application; for a caller admitted only by the
// application-service event:view, the codes of the applications it is bound to
// (403 for a caller bound to none).
func (s *State) readConfinement(ctx context.Context, ac *auth.AuthContext) (*[]string, error) {
	if auth.CanReadAllEvents(ac) {
		return nil, nil
	}
	codes, confined, err := sdk.NewAppScope(s.Apps).ConfinedCodes(ctx, ac)
	if err != nil || !confined {
		return nil, err
	}
	return &codes, nil
}

func (s *State) list(ctx context.Context, in *listInput) (*apicommon.Out[[]EventRead], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadEvents(ac); err != nil {
		return nil, err
	}
	apps, err := s.readConfinement(ctx, ac)
	if err != nil {
		return nil, err
	}
	f := scopeFilters(ac, in.toFilters())
	f.AccessibleApplications = apps
	rows, err := s.Repo.FindWithFilters(ctx, f)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_with_filters failed", err)
	}
	out := apicommon.MapSlice(rows, readFromEntity)
	return &apicommon.Out[[]EventRead]{Body: out}, nil
}

func (s *State) listRaw(ctx context.Context, in *listInput) (*apicommon.Out[[]EventRead], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:event:view-raw"); err != nil {
		return nil, err
	}
	rows, err := s.Repo.FindWithFilters(ctx, scopeFilters(ac, in.toFilters()))
	if err != nil {
		return nil, usecase.Internal("REPO", "find_raw failed", err)
	}
	out := apicommon.MapSlice(rows, readFromEntity)
	return &apicommon.Out[[]EventRead]{Body: out}, nil
}

// ── debug raw events ─────────────────────────────────────────────────────

type rawListInput struct {
	Size int `query:"size" doc:"Max rows (default 50, max 1000)"`
}

// listDebugRaw's Body is a bare array of RawEventResponse — the SPA's
// RawEventListPage binds it directly and its Type column reads
// field="eventType".
func (s *State) listDebugRaw(ctx context.Context, in *rawListInput) (*apicommon.Out[[]RawEventResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:event:view-raw"); err != nil {
		return nil, err
	}
	limit := in.Size
	if limit <= 0 {
		limit = 50
	}
	// Confined as listRaw is (scopeFilters): a non-anchor sees its own clients'
	// rows and the client-less rows of ordinary applications.
	rows, err := s.Repo.FindRecentRaw(ctx, limit, scopeFilters(ac, event.FilterParams{}).AccessibleClientIDs)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_recent_raw failed", err)
	}
	out := apicommon.MapSlice(rows, rawFromEntity)
	return &apicommon.Out[[]RawEventResponse]{Body: out}, nil
}

// getDebugRaw is the detail counterpart of listDebugRaw (GET
// /bff/debug/events/{id}): same permission gate (event:view-raw, NOT the
// regular event:view that getByID uses) and the same RawEventResponse
// mapper as one row of the list.
//
// Client-scoped as the list it mirrors and the sibling listRaw are
// (scopeFilters): a row outside the caller's scope answers the same 404 a
// missing id would, so the answer cannot be used to learn whether an id is
// real.
func (s *State) getDebugRaw(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[RawEventResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:event:view-raw"); err != nil {
		return nil, err
	}
	ev, err := s.Repo.FindRawByIDScoped(ctx, in.ID, scopeFilters(ac, event.FilterParams{}).AccessibleClientIDs)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_raw_by_id failed", err)
	}
	if ev == nil {
		return nil, httperror.NotFound("Event", in.ID)
	}
	return &apicommon.Out[RawEventResponse]{Body: rawFromEntity(ev)}, nil
}

func (s *State) getByID(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[EventResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadEvents(ac); err != nil {
		return nil, err
	}
	apps, err := s.readConfinement(ctx, ac)
	if err != nil {
		return nil, err
	}
	ev, err := s.Repo.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if ev == nil {
		return nil, httperror.NotFound("Event", in.ID)
	}
	// An event of another application answers the same not-found a missing id
	// would, so the response cannot be used to learn whether an id is real
	// (F20).
	if apps != nil && (ev.Application == nil || !slices.Contains(*apps, *ev.Application)) {
		return nil, httperror.NotFound("Event", in.ID)
	}
	// Per-resource tenant scoping, matching the list semantics: a
	// client-scoped event is only visible to principals with access to that
	// client; platform-scoped events (nil ClientID) stay visible to any
	// holder of event:view.
	if ev.ClientID != nil && !ac.CanAccessClient(string(*ev.ClientID)) {
		return nil, httperror.Forbidden("No access to this event")
	}
	// The platform's own client-less control-plane events are about every
	// tenant: only an anchor reads them (the list excludes them likewise).
	if !ac.IsAnchor() && event.IsPlatformControlPlane(ev) {
		return nil, httperror.NotFound("Event", in.ID)
	}
	// The projection has no context column; the write table has it.
	if len(ev.Context) == 0 {
		if ev.Context, err = s.Repo.ContextByID(ctx, ev.ID); err != nil {
			return nil, usecase.Internal("REPO", "context_by_id failed", err)
		}
	}
	return &apicommon.Out[EventResponse]{Body: fromEntity(ev)}, nil
}

// ── filter-options ───────────────────────────────────────────────────────

func (s *State) filterOptions(ctx context.Context, _ *apicommon.Empty) (*apicommon.Out[EventFilterOptionsResponse], error) {
	// Same gate as list: the option values (application codes, subdomains,
	// event types) are derived from event rows — without this check the
	// endpoint leaked them to unauthenticated callers.
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, "platform:messaging:event:view"); err != nil {
		return nil, err
	}
	// Scoped as the list is: platform events plus the caller's own tenants.
	scope := scopeFilters(ac, event.FilterParams{}).AccessibleClientIDs
	q := func(col string) []EventFilterOption {
		out, _ := s.Repo.DistinctValues(ctx, col, 200, scope)
		return toFilterOptions(out)
	}
	return &apicommon.Out[EventFilterOptionsResponse]{Body: EventFilterOptionsResponse{
		Applications: q("application"),
		Subdomains:   q("subdomain"),
		EventTypes:   q("type"),
	}}, nil
}
