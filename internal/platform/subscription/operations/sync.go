package operations

import (
	"context"
	"slices"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/syncdiff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// SyncEventTypeBindingInput is one event-type binding in a synced subscription.
type SyncEventTypeBindingInput struct {
	EventTypeCode string
	Filter        *string
}

// SyncSubscriptionInput is one subscription definition in an SDK sync payload.
//
// Mode is the subscription's dispatch mode (IMMEDIATE, NEXT_ON_ERROR or
// BLOCK_ON_ERROR). Code is the source of truth (ruling 2026-11-12): when
// present it is applied on create and on update, so a console change is
// overwritten by the next sync that carries one. When absent (an older SDK) a
// new subscription takes the default mode and an existing one keeps its stored
// mode. An unrecognised value is a validation error.
type SyncSubscriptionInput struct {
	Code         string
	Name         string
	Description  *string
	Target       string
	ConnectionID *string
	// ConnectionCode names the connection by its code instead of its id — an
	// id is minted per environment, so a code-first definition can only ever
	// carry the code. The lookup is EXPLICIT about which namespace the code
	// lives in, with no silent fallback between them (ruling 2026-09-21 #4):
	// by default the code must name a connection OWNED BY THIS APPLICATION;
	// SharedConnection true looks it up among the application-less (shared)
	// connections instead. Within the chosen namespace, a client-scoped sync
	// (Command.ClientID set) prefers that client's own connection, falling
	// back to a global one; a client-less sync may only resolve a global
	// connection.
	ConnectionCode *string
	// SharedConnection resolves ConnectionCode among the shared
	// (application-less) connections rather than this application's own.
	// Requires ConnectionCode (SHARED_CONNECTION_REQUIRES_CODE without one).
	// Without this explicit switch, a bare code would have to guess which
	// namespace it named — and if it silently fell back from one to the
	// other, an application later minting its OWN connection with the same
	// code as a pre-existing shared one would silently switch which
	// credentials sign a subscription's deliveries, with nobody touching the
	// subscription itself.
	SharedConnection bool
	EventTypes       []SyncEventTypeBindingInput
	DispatchPoolCode *string
	Mode             *string
	MaxRetries       *int32
	TimeoutSeconds   *int32
	DataOnly         bool
}

// SyncSubscriptionsCommand syncs one application's API-sourced subscriptions,
// scoped to a single (application, client) pair. ApplicationID is the
// resolved application id the sync is scoped to (the controller resolves it
// from the {appCode}); the use case authorizes against it. ClientID, when
// set, is already resolved to an id by the controller (the wire accepts
// either the client's id or its identifier). ClientID nil scopes the sync to
// the application's global, client-less subscriptions — today's behaviour,
// kept unchanged for callers that never send a client.
type SyncSubscriptionsCommand struct {
	ApplicationID   string
	ApplicationCode string
	ClientID        *string
	Subscriptions   []SyncSubscriptionInput
	RemoveUnlisted  bool
}

// SyncSubscriptions bulk-upserts an application's subscription catalogue,
// scoped to (ApplicationID, ClientID), within a single transaction:
//
//   - Validates app code; each subscription needs code, name, target, and at
//     least one event-type binding.
//   - A connection is named by connectionCode (stable across environments,
//     resolved within an explicit namespace — see [SyncSubscriptionInput])
//     or connectionId; whichever is provided must resolve (404
//     CONNECTION_NOT_FOUND), and if both are, they must agree
//     (CONNECTION_MISMATCH). However it is named, the resolved connection's
//     client must be absent or equal to this sync's ClientID
//     (CONNECTION_SCOPE_MISMATCH) — a global subscription may never point at
//     a client-owned connection.
//   - Matches existing rows by code, scoped to (this application, this
//     client — NULL matches only NULL). Only API- and CODE-sourced rows are
//     updated/removed; UI-authored rows are untouched. New rows are created
//     with source=API.
//   - dispatchPoolCode is resolved to (id, code) via the global pool lookup;
//     an unresolvable code is silently left unset.
//   - maxRetries / timeoutSeconds are only overwritten when present.
//   - RemoveUnlisted hard-deletes API/CODE rows absent from the payload,
//     scoped to the same (application, client) key — never a sibling
//     client's rows, the application's global rows, or another
//     application's rows.
//
// Authorization: the coarse "may sync subscriptions" permission and the app
// resolution (code→id) are the controller's job; the use case enforces
// application access (CanAccessApplication) and, when ClientID is set,
// client access (CanAccessClient) — mirrors connection.SyncConnections; a
// client-less sync needs no anchor tier because ownership, not reach, is the
// fence (see that use case's Authorize for the fuller argument).
//
// Emits per-row [SubscriptionCreated]/[SubscriptionUpdated]/[SubscriptionDeleted]
// events plus one [SubscriptionsSynced] rollup, atomic via [usecaseop.Sync].
func SyncSubscriptions(
	subRepo *subscription.Repository,
	connRepo *connection.Repository,
	poolRepo *dispatchpool.Repository,
) usecaseop.Operation[SyncSubscriptionsCommand, SubscriptionsSynced] {
	return usecaseop.Operation[SyncSubscriptionsCommand, SubscriptionsSynced]{
		Name: "SyncSubscriptions",
		Validate: func(_ context.Context, cmd SyncSubscriptionsCommand) error {
			if strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_CODE_REQUIRED", "Application code is required")
			}
			for _, in := range cmd.Subscriptions {
				if strings.TrimSpace(in.Code) == "" {
					return usecase.Validation("CODE_REQUIRED", "Subscription code is required")
				}
				if strings.TrimSpace(in.Name) == "" {
					return usecase.Validation("NAME_REQUIRED", "Subscription name is required")
				}
				if strings.TrimSpace(in.Target) == "" {
					return usecase.Validation("TARGET_REQUIRED", "Target endpoint URL is required")
				}
				if err := netguard.Default.ValidateURL(in.Target); err != nil {
					return usecase.Validation("INVALID_ENDPOINT", "Target for '"+in.Code+"' "+err.Error())
				}
				if len(in.EventTypes) == 0 {
					return usecase.Validation("EVENT_TYPES_REQUIRED", "At least one event type is required")
				}
				// An application binds the platform's own events only by the
				// allowed codes (docs/client-lifecycle-spec.md section 4.5).
				for _, et := range in.EventTypes {
					if err := platformevents.CheckBinding(cmd.ApplicationCode, in.Code, et.EventTypeCode); err != nil {
						return err
					}
				}
				if in.Mode != nil && *in.Mode != "" && !validDispatchMode(*in.Mode) {
					return usecase.Validation("INVALID_MODE",
						"Subscription '"+in.Code+"': mode '"+*in.Mode+"' is not one of IMMEDIATE, NEXT_ON_ERROR, BLOCK_ON_ERROR")
				}
				if in.SharedConnection && (in.ConnectionCode == nil || strings.TrimSpace(*in.ConnectionCode) == "") {
					return usecase.Validation("SHARED_CONNECTION_REQUIRES_CODE",
						"Subscription '"+in.Code+"': sharedConnection requires connectionCode")
				}
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd SyncSubscriptionsCommand) error {
			ac := auth.FromContext(ctx)
			if !ac.CanAccessApplication(cmd.ApplicationID) {
				return httperror.Forbidden("Not authorised for application '" + cmd.ApplicationCode + "'")
			}
			// Ruling (2026-09-21): mirrors connection.SyncConnections — a
			// client-less (global) subscription sync needs no anchor tier. It can
			// only ever create, update, or remove rows that belong to ITS OWN
			// application AND were authored by a prior sync (source API/CODE) —
			// never a UI row or another application's row — so ownership, not
			// reach, already fences it in. See SyncConnections' Authorize for the
			// fuller argument (it contrasts with the scheduled-job sync, where a
			// client-less job genuinely has platform-wide reach).
			if cmd.ClientID != nil && !ac.CanAccessClient(*cmd.ClientID) {
				return httperror.Forbidden("No access to client: " + *cmd.ClientID)
			}
			return nil
		},
		Execute: func(ctx context.Context, cmd SyncSubscriptionsCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionsSynced], error) {
			// Resolve each subscription's connection to an id, and check that
			// wherever it came from, its scope is consistent with this
			// subscription's client (ruling 2026-09-21 #5). Work on a copy so the
			// caller's command is left as it was sent.
			subs := slices.Clone(cmd.Subscriptions)
			for i := range subs {
				in := &subs[i]
				if in.ConnectionCode != nil && strings.TrimSpace(*in.ConnectionCode) != "" {
					code := strings.TrimSpace(*in.ConnectionCode)

					// The namespace is explicit, never guessed: a bare code names a
					// connection owned by THIS application; sharedConnection switches
					// to the application-less (shared) connections. No fallback
					// between the two — see SyncSubscriptionInput.SharedConnection.
					var namespaceAppCode *string
					if !in.SharedConnection {
						appCode := cmd.ApplicationCode
						namespaceAppCode = &appCode
					}

					// Within that namespace: a client-scoped sync prefers its own
					// client's connection, falling back to a global one; a
					// client-less sync only ever resolves a global connection (the
					// fallback lookup below IS that resolution when cmd.ClientID is
					// nil, since FindByCode(..., nil) only matches a NULL client_id).
					var c *connection.Connection
					var err error
					if cmd.ClientID != nil {
						c, err = connRepo.FindByCode(ctx, code, namespaceAppCode, cmd.ClientID)
						if err != nil {
							return nil, usecase.Internal("REPO", "find_by_code(connection) failed", err)
						}
					}
					if c == nil {
						c, err = connRepo.FindByCode(ctx, code, namespaceAppCode, nil)
						if err != nil {
							return nil, usecase.Internal("REPO", "find_by_code(connection) failed", err)
						}
					}
					if c == nil {
						return nil, usecase.NotFound("CONNECTION_NOT_FOUND", "Connection with code '"+code+"' not found")
					}
					if in.ConnectionID != nil && *in.ConnectionID != c.ID {
						return nil, usecase.Validation("CONNECTION_MISMATCH",
							"Subscription '"+in.Code+"': connectionId and connectionCode name different connections")
					}
					in.ConnectionID = &c.ID
					continue
				}
				if in.ConnectionID == nil {
					continue
				}
				c, err := connRepo.FindByID(ctx, *in.ConnectionID)
				if err != nil {
					return nil, usecase.Internal("REPO", "find_by_id(connection) failed", err)
				}
				if c == nil {
					return nil, usecase.NotFound("CONNECTION_NOT_FOUND", "Connection '"+*in.ConnectionID+"' not found")
				}
				// Scope consistency applies however the connection was named
				// (ruling 2026-09-21 #5): its client must be absent, or equal to
				// this subscription's client, and its application absent
				// (shared) or this subscription's. A connectionCode lookup above
				// can never violate this (it only ever resolves this client's
				// own connection or a global one); a bare connectionId can name
				// anything, so it needs the explicit check.
				if msg := c.ScopeProblem(cmd.ApplicationCode, cmd.ClientID); msg != "" {
					return nil, usecase.Validation("CONNECTION_SCOPE_MISMATCH",
						"Subscription '"+in.Code+"': connection '"+*in.ConnectionID+"' "+msg)
				}
			}

			existing, err := subRepo.FindByApplicationAndClient(ctx, cmd.ApplicationCode, cmd.ClientID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_application_and_client failed", err)
			}
			// A subscription the sync creates stores its client's identifier, as
			// CreateSubscription does (existing rows are not backfilled).
			clientIdentifier, err := subRepo.ClientIdentifier(ctx, cmd.ClientID)
			if err != nil {
				return nil, usecase.Internal("REPO", "client identifier lookup failed", err)
			}
			existingByCode := make(map[string]*subscription.Subscription, len(existing))
			for i := range existing {
				existingByCode[existing[i].Code] = &existing[i]
			}

			var (
				saves       []usecasepgx.SyncSaveItem[subscription.Subscription]
				deletes     []usecasepgx.SyncDeleteItem[subscription.Subscription]
				syncedCodes = make([]string, 0, len(cmd.Subscriptions))
				syncedSet   = make(map[string]struct{}, len(cmd.Subscriptions))
				created     uint32
				updated     uint32
				deleted     uint32
			)

			var (
				streamCodes       []string
				streamCodesLoaded bool
			)
			checkStreamMode := func(mode common.DispatchMode, bindings []subscription.EventTypeBinding) error {
				if mode != common.DispatchBlockOnError || len(bindings) == 0 {
					return nil
				}
				if !streamCodesLoaded {
					var err error
					streamCodes, err = subRepo.StreamEventTypeCodes(ctx)
					if err != nil {
						return usecase.Internal("REPO", "stream event type lookup failed", err)
					}
					streamCodesLoaded = true
				}
				return CheckStreamBlockOnError(mode, bindings, streamCodes)
			}

			for _, in := range subs {
				syncedCodes = append(syncedCodes, in.Code)
				syncedSet[in.Code] = struct{}{}

				bindings := make([]subscription.EventTypeBinding, 0, len(in.EventTypes))
				for _, et := range in.EventTypes {
					if err := subscription.CheckBindingFilter(et.Filter); err != nil {
						return nil, usecase.Validation("FILTER_NOT_SUPPORTED",
							"Subscription '"+in.Code+"', event type '"+et.EventTypeCode+"': "+err.Error())
					}
					bindings = append(bindings, subscription.NewEventTypeBinding(et.EventTypeCode))
				}

				if cur, ok := existingByCode[in.Code]; ok {
					if cur.Source != subscription.SourceAPI && cur.Source != subscription.SourceCode {
						continue // never touch UI-authored rows
					}
					// F30: apply the definition to a copy, and leave the stored row
					// alone (not saved, not counted, no event) when nothing the sync
					// manages differs.
					next := *cur
					next.Name = in.Name
					next.Description = in.Description
					next.Endpoint = in.Target
					next.ConnectionID = in.ConnectionID
					next.EventTypes = bindings
					next.DataOnly = in.DataOnly
					if in.Mode != nil && *in.Mode != "" {
						next.Mode = common.DispatchMode(*in.Mode)
					}
					if err := checkStreamMode(next.Mode, next.EventTypes); err != nil {
						return nil, err
					}
					if in.MaxRetries != nil {
						next.MaxRetries = *in.MaxRetries
					}
					if in.TimeoutSeconds != nil {
						next.TimeoutSeconds = *in.TimeoutSeconds
					}
					archived := resolveDispatchPool(ctx, poolRepo, in.DispatchPoolCode, &next.DispatchPoolID, &next.DispatchPoolCode)
					if archived && !syncdiff.SameText(cur.DispatchPoolID, next.DispatchPoolID) {
						return nil, archivedPoolError(in.Code, next.DispatchPoolCode)
					}
					if !subscriptionChanged(cur, &next) {
						continue
					}
					*cur = next
					saves = append(saves, usecasepgx.SyncSaveItem[subscription.Subscription]{
						Aggregate: cur,
						Event: SubscriptionUpdated{
							Metadata:       usecase.NewEventMetadata(ec, SubscriptionUpdatedType, Source, subjectFor(cur.ID)),
							SubscriptionID: cur.ID,
							Name:           cur.Name,
						},
					})
					updated++
					continue
				}

				sub := subscription.New(in.Code, in.Name, in.Target)
				sub.ConnectionID = in.ConnectionID
				appCode := cmd.ApplicationCode
				sub.ApplicationCode = &appCode
				sub.ClientID = ids.PtrOf[ids.ClientID](cmd.ClientID)
				sub.ClientIdentifier = clientIdentifier
				sub.Source = subscription.SourceAPI
				sub.Description = in.Description
				sub.EventTypes = bindings
				sub.DataOnly = in.DataOnly
				if in.Mode != nil && *in.Mode != "" {
					sub.Mode = common.DispatchMode(*in.Mode)
				}
				if err := checkStreamMode(sub.Mode, sub.EventTypes); err != nil {
					return nil, err
				}
				pid := ec.PrincipalID
				sub.CreatedBy = &pid
				if in.MaxRetries != nil {
					sub.MaxRetries = *in.MaxRetries
				}
				if in.TimeoutSeconds != nil {
					sub.TimeoutSeconds = *in.TimeoutSeconds
				}
				if resolveDispatchPool(ctx, poolRepo, in.DispatchPoolCode, &sub.DispatchPoolID, &sub.DispatchPoolCode) {
					return nil, archivedPoolError(in.Code, sub.DispatchPoolCode)
				}
				saves = append(saves, usecasepgx.SyncSaveItem[subscription.Subscription]{
					Aggregate: sub,
					Event: SubscriptionCreated{
						Metadata:       usecase.NewEventMetadata(ec, SubscriptionCreatedType, Source, subjectFor(sub.ID)),
						SubscriptionID: sub.ID,
						Code:           sub.Code,
						Name:           sub.Name,
					},
				})
				created++
			}

			if cmd.RemoveUnlisted {
				for i := range existing {
					cur := &existing[i]
					if cur.Source != subscription.SourceAPI && cur.Source != subscription.SourceCode {
						continue
					}
					if _, present := syncedSet[cur.Code]; present {
						continue
					}
					deletes = append(deletes, usecasepgx.SyncDeleteItem[subscription.Subscription]{
						Aggregate: cur,
						Event: SubscriptionDeleted{
							Metadata:       usecase.NewEventMetadata(ec, SubscriptionDeletedType, Source, subjectFor(cur.ID)),
							SubscriptionID: cur.ID,
							Code:           cur.Code,
						},
					})
					deleted++
				}
			}

			rollup := SubscriptionsSynced{
				Metadata:        usecase.NewEventMetadata(ec, SubscriptionsSyncedType, Source, "platform.subscriptions."+cmd.ApplicationCode),
				ApplicationCode: cmd.ApplicationCode,
				ClientID:        cmd.ClientID,
				Created:         created,
				Updated:         updated,
				Deleted:         deleted,
				SyncedCodes:     syncedCodes,
			}
			return usecaseop.Sync(subRepo, saves, deletes, rollup), nil
		},
	}
}

// resolveDispatchPool resolves a pool code to (id, code) via the global pool
// lookup and writes them through the supplied pointers. An empty/nil code or
// an unresolvable code leaves the targets untouched (a missing pool is
// silently ignored). Reports whether the resolved pool is ARCHIVED: the caller
// refuses a NEW binding to it (an archived pool takes no new jobs) and keeps
// an unchanged one.
func resolveDispatchPool(ctx context.Context, poolRepo *dispatchpool.Repository, code *string, idOut, codeOut **string) (archived bool) {
	if code == nil || strings.TrimSpace(*code) == "" {
		return false
	}
	pool, err := poolRepo.FindByCode(ctx, *code, nil)
	if err != nil || pool == nil {
		return false
	}
	id := pool.ID
	c := pool.Code
	*idOut = &id
	*codeOut = &c
	return pool.Status == dispatchpool.StatusArchived
}

// archivedPoolError is the sync's refusal of a new binding to an archived pool.
func archivedPoolError(subCode string, poolCode *string) error {
	pc := ""
	if poolCode != nil {
		pc = *poolCode
	}
	return usecase.Conflict("POOL_ARCHIVED",
		"Subscription '"+subCode+"': dispatch pool '"+pc+"' is archived and takes no new jobs")
}

// subscriptionChanged reports whether applying a definition changed anything
// the sync manages: the stored row and its updated copy differ in a name,
// description, endpoint, connection, event-type binding code (as a set: the
// stored order is not the sent order), data-only flag, retry or timeout
// limit, or dispatch pool link.
//
// A binding's filter is NOT compared: msg_subscription_event_types has no
// filter column, so a stored binding never carries one and comparing it would
// call every subscription with a filter changed on every sync (the bug this
// removes). The filter is therefore neither persisted nor detectable here;
// see the F30 ledger entry.
func subscriptionChanged(cur, next *subscription.Subscription) bool {
	if cur.Mode != next.Mode || cur.Name != next.Name || cur.Endpoint != next.Endpoint || cur.DataOnly != next.DataOnly ||
		cur.MaxRetries != next.MaxRetries || cur.TimeoutSeconds != next.TimeoutSeconds ||
		!syncdiff.SameText(cur.Description, next.Description) ||
		!syncdiff.SameText(cur.ConnectionID, next.ConnectionID) ||
		!syncdiff.SameText(cur.DispatchPoolID, next.DispatchPoolID) ||
		!syncdiff.SameText(cur.DispatchPoolCode, next.DispatchPoolCode) {
		return true
	}
	return !syncdiff.SameSet(bindingCodes(cur.EventTypes), bindingCodes(next.EventTypes))
}

// validDispatchMode reports whether s is exactly one of the three dispatch
// modes. common.ParseDispatchMode is deliberately lenient (an unknown value
// falls back to the default), which is the wrong answer for a definition that
// is the source of truth: a typo must be refused, not quietly replaced.
func validDispatchMode(s string) bool {
	switch common.DispatchMode(s) {
	case common.DispatchImmediate, common.DispatchNextOnError, common.DispatchBlockOnError:
		return true
	}
	return false
}

func bindingCodes(bs []subscription.EventTypeBinding) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, b.EventTypeCode)
	}
	return out
}
