package subscription

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed repository. Tables: msg_subscriptions
// + msg_subscription_event_types + msg_subscription_custom_configs.
// EventTypeBinding.Filter is in-memory only — there's no column for it.
type Repository struct {
	pool *pgxpool.Pool // retained for FindWithFilters
	q    *dbq.Queries
}

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, q: dbq.New(pool)}
}

// ClientIdentifier is the identifier of the client with this id (nil for no
// client, or an id that names no client); create stores it beside the id.
func (r *Repository) ClientIdentifier(ctx context.Context, clientID *string) (*string, error) {
	return repocommon.ClientIdentifier(ctx, r.pool, clientID)
}

// StreamEventTypeCodes returns the codes of all CURRENT event types configured
// with storage_mode = 'STREAM'. Used to refuse BLOCK_ON_ERROR subscriptions
// whose bindings match a STREAM event type.
func (r *Repository) StreamEventTypeCodes(ctx context.Context) ([]string, error) {
	if r.pool == nil {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx,
		`SELECT code FROM msg_event_types WHERE status = 'CURRENT' AND storage_mode = 'STREAM' ORDER BY code`)
	if err != nil {
		return nil, fmt.Errorf("subscription repo: stream event type codes: %w", err)
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, fmt.Errorf("subscription repo: stream event type codes scan: %w", err)
		}
		codes = append(codes, code)
	}
	return codes, rows.Err()
}

// FindByID loads a subscription with hydrated junction tables.
// DispatchPoolCode is the code of the dispatch pool with this id, or nil
// when no pool has it. Create and update store it beside the pool id, as the
// SDK sync does, so the pool shows by code.
func (r *Repository) DispatchPoolCode(ctx context.Context, poolID string) (code *string, archived bool, err error) {
	var c, status string
	err = r.pool.QueryRow(ctx, `SELECT code, status FROM msg_dispatch_pools WHERE id = $1`, poolID).Scan(&c, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("subscription repo: dispatch pool code: %w", err)
	}
	return &c, status == "ARCHIVED", nil
}

func (r *Repository) FindByID(ctx context.Context, id string) (*Subscription, error) {
	res, err := r.q.SubscriptionFindByID(ctx, id)
	row, err := repocommon.One(res, err, "subscription repo")
	if row == nil || err != nil {
		return nil, err
	}
	sub, err := rowToSubscription(*row)
	if err != nil {
		return nil, err
	}
	return r.hydrateOne(ctx, sub)
}

// FindByCode loads by (code, application_code, client_id). applicationCode
// and clientID may each independently be nil — "no application" and "no
// client" are real values in the key, not wildcards, so a nil here only
// matches a row whose column is also NULL.
func (r *Repository) FindByCode(ctx context.Context, code string, applicationCode, clientID *string) (*Subscription, error) {
	res, err := r.q.SubscriptionFindByCode(ctx, dbq.SubscriptionFindByCodeParams{
		Code: code, ApplicationCode: applicationCode, ClientID: ids.PtrOf[ids.ClientID](clientID),
	})
	row, err := repocommon.One(res, err, "subscription repo")
	if row == nil || err != nil {
		return nil, err
	}
	sub, err := rowToSubscription(*row)
	if err != nil {
		return nil, err
	}
	return r.hydrateOne(ctx, sub)
}

// FindAll returns every subscription, hydrated. A corrupted status or
// source on any one row fails the WHOLE list read (X-06: "a list
// containing the row fails too") rather than silently skipping or coercing
// that row.
func (r *Repository) FindAll(ctx context.Context) ([]Subscription, error) {
	rows, err := r.q.SubscriptionFindAll(ctx)
	if err != nil {
		return nil, err
	}
	bare := make([]Subscription, 0, len(rows))
	for _, row := range rows {
		s, err := rowToSubscription(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *s)
	}
	return r.hydrateAll(ctx, bare)
}

// FindWithFilters returns subscriptions matching non-nil filters.
func (r *Repository) FindWithFilters(ctx context.Context, status, clientID *string) ([]Subscription, error) {
	var f repocommon.Filter
	f.EqPtr("status", status)
	f.EqPtr("client_id", clientID)

	q := `SELECT id, code, application_code, name, description, client_id,
		client_identifier, client_scoped, target, queue, source, status,
		max_age_seconds, dispatch_pool_id, dispatch_pool_code, delay_seconds, sequence,
		mode, timeout_seconds, max_retries, service_account_id, data_only,
		created_by, created_at, updated_at, connection_id, function_id FROM msg_subscriptions` + f.Where() + ` ORDER BY code`

	rows, err := r.pool.Query(ctx, q, f.Args()...)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbq.MsgSubscription])
	if err != nil {
		return nil, err
	}
	bare := make([]Subscription, 0, len(collected))
	for _, row := range collected {
		s, err := rowToSubscription(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *s)
	}
	return r.hydrateAll(ctx, bare)
}

// FindByApplicationCode returns the subscriptions whose application_code
// matches, hydrated with their event-type bindings and custom config. Used by
// the SDK sync to scope an application's API/CODE-sourced subscriptions.
func (r *Repository) FindByApplicationCode(ctx context.Context, appCode string) ([]Subscription, error) {
	const baseSelect = `SELECT id, code, application_code, name, description, client_id,
		client_identifier, client_scoped, target, queue, source, status,
		max_age_seconds, dispatch_pool_id, dispatch_pool_code, delay_seconds, sequence,
		mode, timeout_seconds, max_retries, service_account_id, data_only,
		created_by, created_at, updated_at, connection_id, function_id FROM msg_subscriptions
		WHERE application_code = $1 ORDER BY code`
	rows, err := r.pool.Query(ctx, baseSelect, appCode)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbq.MsgSubscription])
	if err != nil {
		return nil, err
	}
	bare := make([]Subscription, 0, len(collected))
	for _, row := range collected {
		s, err := rowToSubscription(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *s)
	}
	return r.hydrateAll(ctx, bare)
}

// FindByApplicationAndClient returns the subscriptions scoped to this
// application AND this client, hydrated — client_id IS NULL matches only a
// NULL column, not "any client" — used by SyncSubscriptions to load exactly
// the row set one (application, client) sync run may touch. Mirrors
// connection.Repository.FindByApplicationAndClient. Unlike
// FindByApplicationCode (every client of the application), a nil clientID
// here is a real value in the key, not "don't filter".
func (r *Repository) FindByApplicationAndClient(ctx context.Context, appCode string, clientID *string) ([]Subscription, error) {
	const q = `SELECT id, code, application_code, name, description, client_id,
		client_identifier, client_scoped, target, queue, source, status,
		max_age_seconds, dispatch_pool_id, dispatch_pool_code, delay_seconds, sequence,
		mode, timeout_seconds, max_retries, service_account_id, data_only,
		created_by, created_at, updated_at, connection_id, function_id FROM msg_subscriptions
		WHERE application_code = $1 AND client_id IS NOT DISTINCT FROM $2
		ORDER BY code`
	rows, err := r.pool.Query(ctx, q, appCode, clientID)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbq.MsgSubscription])
	if err != nil {
		return nil, err
	}
	bare := make([]Subscription, 0, len(collected))
	for _, row := range collected {
		s, err := rowToSubscription(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *s)
	}
	return r.hydrateAll(ctx, bare)
}

// FindByFunctionID returns every subscription owned by a function (Source ==
// SourceFunction, function_id = functionID), hydrated — used by the promote
// wiring reconciliation (docs/function-runner-plan.md §8.5, work package 8)
// to diff the desired set from describe against what already exists.
func (r *Repository) FindByFunctionID(ctx context.Context, functionID string) ([]Subscription, error) {
	const q = `SELECT id, code, application_code, name, description, client_id,
		client_identifier, client_scoped, target, queue, source, status,
		max_age_seconds, dispatch_pool_id, dispatch_pool_code, delay_seconds, sequence,
		mode, timeout_seconds, max_retries, service_account_id, data_only,
		created_by, created_at, updated_at, connection_id, function_id FROM msg_subscriptions
		WHERE function_id = $1 ORDER BY code`
	rows, err := r.pool.Query(ctx, q, functionID)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbq.MsgSubscription])
	if err != nil {
		return nil, err
	}
	bare := make([]Subscription, 0, len(collected))
	for _, row := range collected {
		s, err := rowToSubscription(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *s)
	}
	return r.hydrateAll(ctx, bare)
}

// FindCodesByConnectionID returns the codes of subscriptions that target
// this connection. Used by the connection sync's delete-guard: removing a
// connection a live subscription still points at would silently orphan its
// deliveries, so the guard needs to name what's still pointing at it.
func (r *Repository) FindCodesByConnectionID(ctx context.Context, connectionID string) ([]string, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT code FROM msg_subscriptions WHERE connection_id = $1 ORDER BY code`, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, rows.Err()
}

// NamesByIDs maps each id among ids that names a subscription to the
// subscription's name, in one read: the dispatch-jobs pages label a page of
// jobs with the names of the subscriptions that raised them.
func (r *Repository) NamesByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	rows, err := r.q.SubscriptionNamesByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("subscription repo: names by ids: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.ID] = row.Name
	}
	return out, nil
}

// Persist implements usecasepgx.Persist[Subscription]. Replaces the
// junction-table rows (event_types, custom_config) wholesale.
func (r *Repository) Persist(ctx context.Context, s *Subscription, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	if err := q.SubscriptionUpsert(ctx, dbq.SubscriptionUpsertParams{
		ID:               s.ID,
		Code:             s.Code,
		ApplicationCode:  s.ApplicationCode,
		Name:             s.Name,
		Description:      s.Description,
		ClientID:         ids.PtrOf[ids.ClientID](ids.StringPtr(s.ClientID)),
		ClientIdentifier: s.ClientIdentifier,
		ClientScoped:     s.ClientScoped,
		ConnectionID:     s.ConnectionID,
		Target:           s.Endpoint,
		Queue:            s.Queue,
		Source:           string(s.Source),
		Status:           string(s.Status),
		MaxAgeSeconds:    s.MaxAgeSeconds,
		DispatchPoolID:   s.DispatchPoolID,
		DispatchPoolCode: s.DispatchPoolCode,
		DelaySeconds:     s.DelaySeconds,
		Sequence:         s.Sequence,
		Mode:             string(s.Mode),
		TimeoutSeconds:   s.TimeoutSeconds,
		MaxRetries:       s.MaxRetries,
		ServiceAccountID: s.ServiceAccountID,
		DataOnly:         s.DataOnly,
		CreatedBy:        s.CreatedBy,
		CreatedAt:        s.CreatedAt,
		UpdatedAt:        time.Now().UTC(),
		FunctionID:       s.FunctionID,
	}); err != nil {
		return fmt.Errorf("subscription persist: %w", err)
	}
	if err := q.SubscriptionEventTypesClear(ctx, s.ID); err != nil {
		return err
	}
	if err := q.SubscriptionConfigsClear(ctx, s.ID); err != nil {
		return err
	}
	for _, b := range s.EventTypes {
		if err := q.SubscriptionEventTypeInsert(ctx, dbq.SubscriptionEventTypeInsertParams{
			SubscriptionID: s.ID,
			EventTypeID:    b.EventTypeID,
			EventTypeCode:  b.EventTypeCode,
			SpecVersion:    b.SpecVersion,
		}); err != nil {
			return err
		}
	}
	for _, c := range s.CustomConfig {
		if err := q.SubscriptionConfigInsert(ctx, dbq.SubscriptionConfigInsertParams{
			SubscriptionID: s.ID,
			ConfigKey:      c.Key,
			ConfigValue:    c.Value,
		}); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes the subscription.
func (r *Repository) Delete(ctx context.Context, s *Subscription, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	_ = q.SubscriptionEventTypesClear(ctx, s.ID)
	_ = q.SubscriptionConfigsClear(ctx, s.ID)
	return q.SubscriptionDelete(ctx, s.ID)
}

// ── private helpers ───────────────────────────────────────────────────────

func (r *Repository) hydrateOne(ctx context.Context, s *Subscription) (*Subscription, error) {
	out, err := r.hydrateAll(ctx, []Subscription{*s})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

func (r *Repository) hydrateAll(ctx context.Context, subs []Subscription) ([]Subscription, error) {
	if len(subs) == 0 {
		return subs, nil
	}
	ids := make([]string, len(subs))
	for i, s := range subs {
		ids[i] = s.ID
	}

	bindingRows, err := r.q.SubscriptionEventTypesForSubs(ctx, ids)
	if err != nil {
		return nil, err
	}
	configRows, err := r.q.SubscriptionConfigsForSubs(ctx, ids)
	if err != nil {
		return nil, err
	}

	bindingsByID := make(map[string][]EventTypeBinding)
	for _, b := range bindingRows {
		bindingsByID[b.SubscriptionID] = append(bindingsByID[b.SubscriptionID], EventTypeBinding{
			EventTypeID:   b.EventTypeID,
			EventTypeCode: b.EventTypeCode,
			SpecVersion:   b.SpecVersion,
		})
	}
	configsByID := make(map[string][]ConfigEntry)
	for _, c := range configRows {
		configsByID[c.SubscriptionID] = append(configsByID[c.SubscriptionID], ConfigEntry{
			Key: c.ConfigKey, Value: c.ConfigValue,
		})
	}
	for i := range subs {
		subs[i].EventTypes = bindingsByID[subs[i].ID]
		subs[i].CustomConfig = configsByID[subs[i].ID]
		if subs[i].EventTypes == nil {
			subs[i].EventTypes = []EventTypeBinding{}
		}
		if subs[i].CustomConfig == nil {
			subs[i].CustomConfig = []ConfigEntry{}
		}
	}
	return subs, nil
}

// rowToSubscription hydrates the entity from its row. A status or source
// value that isn't one of the known constants (junk written before
// write-boundary validation existed, or a hand-edited row) is a loud read
// error — never round-tripped as-is and never coerced to a default, per the
// X-06 ruling. The row id is logged so the bad row can be found and fixed
// without a debugger.
func rowToSubscription(row dbq.MsgSubscription) (*Subscription, error) {
	source, ok := ParseSource(row.Source)
	if !ok {
		slog.Error("subscription row has unrecognised source",
			"id", row.ID, "source", row.Source)
		return nil, usecase.Internal("CORRUPT_SUBSCRIPTION_SOURCE",
			fmt.Sprintf("subscription %s has an unrecognised source", row.ID), nil)
	}
	status, ok := ParseStatus(row.Status)
	if !ok {
		slog.Error("subscription row has unrecognised status",
			"id", row.ID, "status", row.Status)
		return nil, usecase.Internal("CORRUPT_SUBSCRIPTION_STATUS",
			fmt.Sprintf("subscription %s has an unrecognised status", row.ID), nil)
	}
	return &Subscription{
		ID:               row.ID,
		Code:             row.Code,
		ApplicationCode:  row.ApplicationCode,
		Name:             row.Name,
		Description:      row.Description,
		ClientID:         ids.PtrOf[ids.ClientID](ids.StringPtr(row.ClientID)),
		ClientIdentifier: row.ClientIdentifier,
		ClientScoped:     row.ClientScoped,
		ConnectionID:     row.ConnectionID,
		Endpoint:         row.Target,
		Queue:            row.Queue,
		Source:           source,
		Status:           status,
		MaxAgeSeconds:    row.MaxAgeSeconds,
		DispatchPoolID:   row.DispatchPoolID,
		DispatchPoolCode: row.DispatchPoolCode,
		DelaySeconds:     row.DelaySeconds,
		Sequence:         row.Sequence,
		Mode:             common.ParseDispatchMode(row.Mode),
		TimeoutSeconds:   row.TimeoutSeconds,
		MaxRetries:       row.MaxRetries,
		ServiceAccountID: row.ServiceAccountID,
		DataOnly:         row.DataOnly,
		FunctionID:       row.FunctionID,
		CreatedBy:        row.CreatedBy,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
		EventTypes:       []EventTypeBinding{},
		CustomConfig:     []ConfigEntry{},
	}, nil
}
