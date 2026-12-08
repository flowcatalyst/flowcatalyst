package featureflag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed feature-flag repository.
// It implements usecasepgx.Persist[Flag]; Overrides() returns the sibling
// persister implementing usecasepgx.Persist[ClientOverride].
type Repository struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// NewRepository wires a repository against an existing pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, q: dbq.New(pool)}
}

// Pool returns the underlying pool (for snapshot watcher / tests).
func (r *Repository) Pool() *pgxpool.Pool { return r.pool }

// Overrides returns a usecasepgx.Persist[ClientOverride] backed by this repo.
func (r *Repository) Overrides() *OverrideRepository {
	return &OverrideRepository{r: r}
}

// FindByID loads a single flag by ID, returning (nil, nil) when absent.
func (r *Repository) FindByID(ctx context.Context, id ids.FeatureFlagID) (*Flag, error) {
	res, err := r.q.FeatureFlagFindByID(ctx, id)
	row, err := repocommon.One(res, err, "feature_flags FindByID")
	if row == nil || err != nil {
		return nil, err
	}
	return rowToFlag(*row)
}

// FindByAppAndKey loads one flag by (applicationID, key), returning (nil, nil) when absent.
func (r *Repository) FindByAppAndKey(ctx context.Context, appID ids.ApplicationID, key string) (*Flag, error) {
	res, err := r.q.FeatureFlagFindByAppAndKey(ctx, dbq.FeatureFlagFindByAppAndKeyParams{
		ApplicationID: appID,
		Key:           key,
	})
	row, err := repocommon.One(res, err, "feature_flags FindByAppAndKey")
	if row == nil || err != nil {
		return nil, err
	}
	return rowToFlag(*row)
}

// ListAll returns all flags across all applications.
func (r *Repository) ListAll(ctx context.Context) ([]Flag, error) {
	rows, err := r.q.FeatureFlagListAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("feature_flags ListAll: %w", err)
	}
	return rowsToFlags(rows)
}

// ListByApplication returns all flags belonging to applicationID.
func (r *Repository) ListByApplication(ctx context.Context, appID ids.ApplicationID) ([]Flag, error) {
	rows, err := r.q.FeatureFlagListByApp(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("feature_flags ListByApplication: %w", err)
	}
	return rowsToFlags(rows)
}

// FindOverride loads one client override by (flagID, clientID), returning (nil, nil) when absent.
func (r *Repository) FindOverride(ctx context.Context, flagID ids.FeatureFlagID, clientID ids.ClientID) (*ClientOverride, error) {
	res, err := r.q.FeatureFlagOverrideFindByFlagAndClient(ctx, dbq.FeatureFlagOverrideFindByFlagAndClientParams{
		FlagID:   flagID,
		ClientID: clientID,
	})
	row, err := repocommon.One(res, err, "feature_flag_overrides FindOverride")
	if row == nil || err != nil {
		return nil, err
	}
	return rowToOverride(*row)
}

// ListOverridesByFlag returns all client overrides for flagID.
func (r *Repository) ListOverridesByFlag(ctx context.Context, flagID ids.FeatureFlagID) ([]ClientOverride, error) {
	rows, err := r.q.FeatureFlagOverrideListByFlag(ctx, flagID)
	if err != nil {
		return nil, fmt.Errorf("feature_flag_overrides ListByFlag: %w", err)
	}
	return rowsToOverrides(rows)
}

// ListOverridesByApplication returns all client overrides across an application.
func (r *Repository) ListOverridesByApplication(ctx context.Context, appID ids.ApplicationID) ([]ClientOverride, error) {
	rows, err := r.q.FeatureFlagOverrideListByApp(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("feature_flag_overrides ListByApp: %w", err)
	}
	return rowsToOverrides(rows)
}

// ListOverridesByClient returns all client overrides for clientID across all applications.
func (r *Repository) ListOverridesByClient(ctx context.Context, clientID ids.ClientID) ([]ClientOverride, error) {
	rows, err := r.q.FeatureFlagOverrideListByClient(ctx, clientID)
	if err != nil {
		return nil, fmt.Errorf("feature_flag_overrides ListByClient: %w", err)
	}
	return rowsToOverrides(rows)
}

// CurrentRevision returns the application's current revision string ("0" when none yet).
func (r *Repository) CurrentRevision(ctx context.Context, appID ids.ApplicationID) (string, error) {
	rev, err := r.q.FeatureFlagRevisionGet(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "0", nil
	}
	if err != nil {
		return "", fmt.Errorf("feature_flags CurrentRevision: %w", err)
	}
	return strconv.FormatInt(rev, 10), nil
}

// Persist implements usecasepgx.Persist[Flag]. It upserts the flag row, bumps
// the application's revision counter, and notifies fc_flags_changed — all
// inside tx so rolled-back writes notify nobody.
func (r *Repository) Persist(ctx context.Context, f *Flag, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	params, err := flagUpsertParams(f)
	if err != nil {
		return err
	}
	if err := q.FeatureFlagUpsert(ctx, params); err != nil {
		return fmt.Errorf("feature_flags persist: %w", err)
	}
	return bumpRevisionAndNotify(ctx, q, f.ApplicationID)
}

// Delete implements usecasepgx.Persist[Flag]. It deletes the flag and all its
// client overrides, bumps the application's revision, and notifies
// fc_flags_changed inside tx.
func (r *Repository) Delete(ctx context.Context, f *Flag, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	if err := q.FeatureFlagOverrideDeleteByFlag(ctx, f.ID); err != nil {
		return fmt.Errorf("feature_flags delete overrides: %w", err)
	}
	if err := q.FeatureFlagDelete(ctx, f.ID); err != nil {
		return fmt.Errorf("feature_flags delete: %w", err)
	}
	return bumpRevisionAndNotify(ctx, q, f.ApplicationID)
}

// OverrideRepository implements usecasepgx.Persist[ClientOverride].
type OverrideRepository struct {
	r *Repository
}

// Persist upserts a client override, bumps the application's revision, and
// notifies fc_flags_changed inside tx.
func (or *OverrideRepository) Persist(ctx context.Context, o *ClientOverride, tx *usecasepgx.DbTx) error {
	q := or.r.q.WithTx(tx.Inner())
	params, err := overrideUpsertParams(o)
	if err != nil {
		return err
	}
	if err := q.FeatureFlagOverrideUpsert(ctx, params); err != nil {
		return fmt.Errorf("feature_flag_overrides persist: %w", err)
	}
	return bumpRevisionAndNotify(ctx, q, o.ApplicationID)
}

// Delete removes a client override, bumps the application's revision, and
// notifies fc_flags_changed inside tx.
func (or *OverrideRepository) Delete(ctx context.Context, o *ClientOverride, tx *usecasepgx.DbTx) error {
	q := or.r.q.WithTx(tx.Inner())
	if err := q.FeatureFlagOverrideDelete(ctx, o.ID); err != nil {
		return fmt.Errorf("feature_flag_overrides delete: %w", err)
	}
	return bumpRevisionAndNotify(ctx, q, o.ApplicationID)
}

func bumpRevisionAndNotify(ctx context.Context, q *dbq.Queries, appID ids.ApplicationID) error {
	if _, err := q.FeatureFlagRevisionBump(ctx, dbq.FeatureFlagRevisionBumpParams{
		ApplicationID: appID,
		UpdatedAt:     time.Now().UTC(),
	}); err != nil {
		return fmt.Errorf("feature_flags bump revision: %w", err)
	}
	if err := q.FeatureFlagNotifyChanged(ctx, string(appID)); err != nil {
		return fmt.Errorf("feature_flags notify changed: %w", err)
	}
	return nil
}

// ── row conversion (strict X-06 enum & JSON parsing) ───────────────────────

func rowsToFlags(rows []dbq.FfgFlag) ([]Flag, error) {
	out := make([]Flag, 0, len(rows))
	for _, row := range rows {
		f, err := rowToFlag(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, nil
}

func rowToFlag(row dbq.FfgFlag) (*Flag, error) {
	vt, ok := ParseValueType(row.ValueType)
	if !ok {
		slog.Error("feature flag row has unrecognised value_type", "id", row.ID, "value_type", row.ValueType)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_VALUE_TYPE",
			fmt.Sprintf("feature flag %s has an unrecognised value_type", row.ID), nil)
	}
	lc, ok := ParseLifecycle(row.Lifecycle)
	if !ok {
		slog.Error("feature flag row has unrecognised lifecycle", "id", row.ID, "lifecycle", row.Lifecycle)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_LIFECYCLE",
			fmt.Sprintf("feature flag %s has an unrecognised lifecycle", row.ID), nil)
	}
	gov, ok := ParseGovernance(row.Governance)
	if !ok {
		slog.Error("feature flag row has unrecognised governance", "id", row.ID, "governance", row.Governance)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_GOVERNANCE",
			fmt.Sprintf("feature flag %s has an unrecognised governance", row.ID), nil)
	}
	var allowed []string
	if len(row.AllowedValues) > 0 {
		if err := json.Unmarshal(row.AllowedValues, &allowed); err != nil {
			slog.Error("feature flag row has corrupt allowed_values", "id", row.ID, "err", err)
			return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_ALLOWED_VALUES",
				fmt.Sprintf("feature flag %s has corrupt allowed_values", row.ID), err)
		}
	}
	if allowed == nil {
		allowed = []string{}
	}
	codeDef, err := decodeFlagValue(row.CodeDefault)
	if err != nil || codeDef == nil {
		slog.Error("feature flag row has corrupt code_default", "id", row.ID, "err", err)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_CODE_DEFAULT",
			fmt.Sprintf("feature flag %s has corrupt code_default", row.ID), err)
	}
	defOverride, err := decodeOptionalFlagValue(row.DefaultOverride)
	if err != nil {
		slog.Error("feature flag row has corrupt default_override", "id", row.ID, "err", err)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_DEFAULT_OVERRIDE",
			fmt.Sprintf("feature flag %s has corrupt default_override", row.ID), err)
	}
	rules, err := decodeRules(row.Rules)
	if err != nil {
		slog.Error("feature flag row has corrupt rules", "id", row.ID, "err", err)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_RULES",
			fmt.Sprintf("feature flag %s has corrupt rules", row.ID), err)
	}
	reviewAfter := ""
	if row.ReviewAfter.Valid {
		reviewAfter = row.ReviewAfter.Time.UTC().Format(time.DateOnly)
	}
	return &Flag{
		ID:              row.ID,
		ApplicationID:   row.ApplicationID,
		Key:             row.Key,
		ValueType:       vt,
		AllowedValues:   allowed,
		CodeDefault:     codeDef,
		Description:     row.Description,
		Lifecycle:       lc,
		Governance:      gov,
		ExposeToClient:  row.ExposeToClient,
		ReviewAfter:     reviewAfter,
		InCode:          row.InCode,
		Killed:          row.Killed,
		DefaultOverride: defOverride,
		Rules:           rules,
		Salt:            row.Salt,
		Version:         row.Version,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}, nil
}

func rowsToOverrides(rows []dbq.FfgClientOverride) ([]ClientOverride, error) {
	out := make([]ClientOverride, 0, len(rows))
	for _, row := range rows {
		o, err := rowToOverride(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, nil
}

func rowToOverride(row dbq.FfgClientOverride) (*ClientOverride, error) {
	val, err := decodeOptionalFlagValue(row.Value)
	if err != nil {
		slog.Error("feature flag override has corrupt value", "id", row.ID, "err", err)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_OVERRIDE_VALUE",
			fmt.Sprintf("feature flag override %s has corrupt value", row.ID), err)
	}
	subRules, err := decodeRules(row.SubRules)
	if err != nil {
		slog.Error("feature flag override has corrupt sub_rules", "id", row.ID, "err", err)
		return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_OVERRIDE_SUB_RULES",
			fmt.Sprintf("feature flag override %s has corrupt sub_rules", row.ID), err)
	}
	return &ClientOverride{
		ID:            row.ID,
		FlagID:        row.FlagID,
		ApplicationID: row.ApplicationID,
		ClientID:      row.ClientID,
		Value:         val,
		SubRules:      subRules,
		Locked:        row.Locked,
		Version:       row.Version,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}, nil
}

func flagUpsertParams(f *Flag) (dbq.FeatureFlagUpsertParams, error) {
	allowedJSON, err := json.Marshal(nonNilStrings(f.AllowedValues))
	if err != nil {
		return dbq.FeatureFlagUpsertParams{}, fmt.Errorf("marshal allowed_values: %w", err)
	}
	codeDefJSON, err := json.Marshal(f.CodeDefault)
	if err != nil {
		return dbq.FeatureFlagUpsertParams{}, fmt.Errorf("marshal code_default: %w", err)
	}
	var defOverrideJSON json.RawMessage
	if f.DefaultOverride != nil {
		b, err := json.Marshal(f.DefaultOverride)
		if err != nil {
			return dbq.FeatureFlagUpsertParams{}, fmt.Errorf("marshal default_override: %w", err)
		}
		defOverrideJSON = b
	}
	rules := f.Rules
	if rules == nil {
		rules = []Rule{}
	}
	rulesJSON, err := json.Marshal(rules)
	if err != nil {
		return dbq.FeatureFlagUpsertParams{}, fmt.Errorf("marshal rules: %w", err)
	}
	var reviewAfter pgtype.Date
	if f.ReviewAfter != "" {
		t, err := time.Parse(time.DateOnly, f.ReviewAfter)
		if err != nil {
			return dbq.FeatureFlagUpsertParams{}, fmt.Errorf("parse review_after: %w", err)
		}
		reviewAfter = pgtype.Date{Time: t, Valid: true}
	}
	now := time.Now().UTC()
	createdAt := f.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	return dbq.FeatureFlagUpsertParams{
		ID:              f.ID,
		ApplicationID:   f.ApplicationID,
		Key:             f.Key,
		ValueType:       string(f.ValueType),
		AllowedValues:   allowedJSON,
		CodeDefault:     codeDefJSON,
		Description:     f.Description,
		Lifecycle:       string(f.Lifecycle),
		Governance:      string(f.Governance),
		ExposeToClient:  f.ExposeToClient,
		ReviewAfter:     reviewAfter,
		InCode:          f.InCode,
		Killed:          f.Killed,
		DefaultOverride: defOverrideJSON,
		Rules:           rulesJSON,
		Salt:            f.Salt,
		Version:         f.Version,
		CreatedAt:       createdAt,
		UpdatedAt:       now,
	}, nil
}

func overrideUpsertParams(o *ClientOverride) (dbq.FeatureFlagOverrideUpsertParams, error) {
	var valJSON json.RawMessage
	if o.Value != nil {
		b, err := json.Marshal(o.Value)
		if err != nil {
			return dbq.FeatureFlagOverrideUpsertParams{}, fmt.Errorf("marshal override value: %w", err)
		}
		valJSON = b
	}
	subRules := o.SubRules
	if subRules == nil {
		subRules = []Rule{}
	}
	subRulesJSON, err := json.Marshal(subRules)
	if err != nil {
		return dbq.FeatureFlagOverrideUpsertParams{}, fmt.Errorf("marshal override sub_rules: %w", err)
	}
	now := time.Now().UTC()
	createdAt := o.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	return dbq.FeatureFlagOverrideUpsertParams{
		ID:            o.ID,
		FlagID:        o.FlagID,
		ApplicationID: o.ApplicationID,
		ClientID:      o.ClientID,
		Value:         valJSON,
		SubRules:      subRulesJSON,
		Locked:        o.Locked,
		Version:       o.Version,
		CreatedAt:     createdAt,
		UpdatedAt:     now,
	}, nil
}

func decodeFlagValue(raw json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func decodeOptionalFlagValue(raw json.RawMessage) (any, error) {
	return decodeFlagValue(raw)
}

func decodeRules(raw json.RawMessage) ([]Rule, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []Rule{}, nil
	}
	var rules []Rule
	if err := json.Unmarshal(trimmed, &rules); err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []Rule{}
	}
	return rules, nil
}
