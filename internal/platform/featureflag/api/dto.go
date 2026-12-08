package api

import (
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
)

// ── Shared rule / clause DTOs ──────────────────────────────────────────────

// ClauseDTO is the wire representation of a targeting clause.
type ClauseDTO struct {
	Attribute string   `json:"attribute"`
	Op        string   `json:"op"`
	Values    []string `json:"values"`
}

// RolloutDTO is the wire representation of deterministic percentage rollout.
type RolloutDTO struct {
	Percent  int    `json:"percent"`
	BucketBy string `json:"bucketBy,omitempty"`
}

// RuleDTO is the wire representation of one targeting rule.
type RuleDTO struct {
	ID      string      `json:"id"`
	Clauses []ClauseDTO `json:"clauses"`
	Rollout *RolloutDTO `json:"rollout,omitempty"`
	Value   any         `json:"value"`
}

func ruleDTOsToDomain(in []RuleDTO) []featureflag.Rule {
	if in == nil {
		return nil
	}
	out := make([]featureflag.Rule, 0, len(in))
	for _, r := range in {
		clauses := make([]featureflag.Clause, 0, len(r.Clauses))
		for _, c := range r.Clauses {
			clauses = append(clauses, featureflag.Clause{
				Attribute: c.Attribute,
				Op:        featureflag.Op(c.Op),
				Values:    c.Values,
			})
		}
		var ro *featureflag.Rollout
		if r.Rollout != nil {
			ro = &featureflag.Rollout{
				Percent:  r.Rollout.Percent,
				BucketBy: r.Rollout.BucketBy,
			}
		}
		out = append(out, featureflag.Rule{
			ID:      r.ID,
			Clauses: clauses,
			Rollout: ro,
			Value:   r.Value,
		})
	}
	return out
}

func rulesToDTO(in []featureflag.Rule) []RuleDTO {
	out := make([]RuleDTO, 0, len(in))
	for _, r := range in {
		clauses := make([]ClauseDTO, 0, len(r.Clauses))
		for _, c := range r.Clauses {
			vals := c.Values
			if vals == nil {
				vals = []string{}
			}
			clauses = append(clauses, ClauseDTO{
				Attribute: c.Attribute,
				Op:        string(c.Op),
				Values:    vals,
			})
		}
		var ro *RolloutDTO
		if r.Rollout != nil {
			ro = &RolloutDTO{
				Percent:  r.Rollout.Percent,
				BucketBy: r.Rollout.BucketBy,
			}
		}
		out = append(out, RuleDTO{
			ID:      r.ID,
			Clauses: clauses,
			Rollout: ro,
			Value:   r.Value,
		})
	}
	return out
}

// ── Sync DTOs ──────────────────────────────────────────────────────────────

// SyncFlagRequestItem is one code-declared flag in POST /api/applications/{appCode}/flags/sync.
type SyncFlagRequestItem struct {
	Key            string   `json:"key"`
	ValueType      string   `json:"valueType"`
	AllowedValues  []string `json:"allowedValues,omitempty"`
	DefaultValue   any      `json:"defaultValue"`
	Description    string   `json:"description,omitempty"`
	Lifecycle      string   `json:"lifecycle,omitempty"`
	Governance     string   `json:"governance,omitempty"`
	ExposeToClient bool     `json:"exposeToClient,omitempty"`
	ReviewAfter    string   `json:"reviewAfter,omitempty"`
}

// SyncFlagsRequest is the request body of POST /api/applications/{appCode}/flags/sync.
type SyncFlagsRequest struct {
	Flags []SyncFlagRequestItem `json:"flags"`
}

func (r SyncFlagsRequest) toItems() []operations.SyncFlagInput {
	out := make([]operations.SyncFlagInput, 0, len(r.Flags))
	for _, f := range r.Flags {
		out = append(out, operations.SyncFlagInput{
			Key:            f.Key,
			ValueType:      f.ValueType,
			AllowedValues:  f.AllowedValues,
			DefaultValue:   f.DefaultValue,
			Description:    f.Description,
			Lifecycle:      f.Lifecycle,
			Governance:     f.Governance,
			ExposeToClient: f.ExposeToClient,
			ReviewAfter:    f.ReviewAfter,
		})
	}
	return out
}

// SyncFlagsResponse is the result of POST /api/applications/{appCode}/flags/sync.
type SyncFlagsResponse struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         uint32   `json:"created"`
	Updated         uint32   `json:"updated"`
	Orphaned        uint32   `json:"orphaned"`
	SyncedKeys      []string `json:"syncedKeys"`
	Revision        string   `json:"revision"`
}

// ── Admin / Operator DTOs ──────────────────────────────────────────────────

// UpdateFlagRequest is the request body of PATCH /api/applications/{appCode}/flags/{key}.
type UpdateFlagRequest struct {
	Killed               *bool     `json:"killed,omitempty"`
	DefaultOverride      any       `json:"defaultOverride,omitempty"`
	ClearDefaultOverride bool      `json:"clearDefaultOverride,omitempty"`
	Rules                []RuleDTO `json:"rules,omitempty"`
	RotateSalt           bool      `json:"rotateSalt,omitempty"`
}

// SetClientOverrideRequest is the request body of PUT /api/applications/{appCode}/flags/{key}/clients/{clientId}.
type SetClientOverrideRequest struct {
	Value      any       `json:"value,omitempty"`
	ClearValue bool      `json:"clearValue,omitempty"`
	SubRules   []RuleDTO `json:"subRules,omitempty"`
	Locked     *bool     `json:"locked,omitempty"`
}

// ClientOverrideResponse represents one client's override on a flag.
type ClientOverrideResponse struct {
	ID               string        `json:"id"`
	FlagID           string        `json:"flagId"`
	ClientID         string        `json:"clientId"`
	ClientIdentifier string        `json:"clientIdentifier,omitempty"`
	ClientName       string        `json:"clientName,omitempty"`
	Value            any           `json:"value"`
	SubRules         []RuleDTO     `json:"subRules"`
	Locked           bool          `json:"locked"`
	Version          int64         `json:"version"`
	CreatedAt        jsontime.Time `json:"createdAt"`
	UpdatedAt        jsontime.Time `json:"updatedAt"`
}

// FlagSummaryResponse is the summary shape returned in list endpoints.
type FlagSummaryResponse struct {
	ID              string        `json:"id"`
	ApplicationID   string        `json:"applicationId"`
	ApplicationCode string        `json:"applicationCode"`
	Key             string        `json:"key"`
	ValueType       string        `json:"valueType"`
	AllowedValues   []string      `json:"allowedValues"`
	CodeDefault     any           `json:"codeDefault"`
	Description     string        `json:"description"`
	Lifecycle       string        `json:"lifecycle"`
	Governance      string        `json:"governance"`
	ExposeToClient  bool          `json:"exposeToClient"`
	ReviewAfter     string        `json:"reviewAfter,omitempty"`
	PastReview      bool          `json:"pastReview"`
	InCode          bool          `json:"inCode"`
	Killed          bool          `json:"killed"`
	DefaultOverride any           `json:"defaultOverride"`
	RuleCount       int           `json:"ruleCount"`
	OverrideCount   int           `json:"overrideCount"`
	Version         int64         `json:"version"`
	CreatedAt       jsontime.Time `json:"createdAt"`
	UpdatedAt       jsontime.Time `json:"updatedAt"`
}

// FlagDetailResponse is the full flag view including global rules and client overrides.
type FlagDetailResponse struct {
	ID              string                   `json:"id"`
	ApplicationID   string                   `json:"applicationId"`
	ApplicationCode string                   `json:"applicationCode"`
	Key             string                   `json:"key"`
	ValueType       string                   `json:"valueType"`
	AllowedValues   []string                 `json:"allowedValues"`
	CodeDefault     any                      `json:"codeDefault"`
	Description     string                   `json:"description"`
	Lifecycle       string                   `json:"lifecycle"`
	Governance      string                   `json:"governance"`
	ExposeToClient  bool                     `json:"exposeToClient"`
	ReviewAfter     string                   `json:"reviewAfter,omitempty"`
	PastReview      bool                     `json:"pastReview"`
	InCode          bool                     `json:"inCode"`
	Killed          bool                     `json:"killed"`
	DefaultOverride any                      `json:"defaultOverride"`
	Rules           []RuleDTO                `json:"rules"`
	Salt            string                   `json:"salt"`
	Version         int64                    `json:"version"`
	ClientOverrides []ClientOverrideResponse `json:"clientOverrides"`
	CreatedAt       jsontime.Time            `json:"createdAt"`
	UpdatedAt       jsontime.Time            `json:"updatedAt"`
}

// FlagListResponse wraps a cross-application list of flags.
type FlagListResponse struct {
	Items []FlagSummaryResponse `json:"items"`
}

// ApplicationFlagListResponse wraps an application's flags and current revision.
type ApplicationFlagListResponse struct {
	ApplicationCode string                `json:"applicationCode"`
	Revision        string                `json:"revision"`
	Items           []FlagSummaryResponse `json:"items"`
}

// ClientFlagItemResponse describes one flag as it applies to a specific client.
type ClientFlagItemResponse struct {
	ApplicationID   string                  `json:"applicationId"`
	ApplicationCode string                  `json:"applicationCode"`
	Key             string                  `json:"key"`
	ValueType       string                  `json:"valueType"`
	AllowedValues   []string                `json:"allowedValues"`
	CodeDefault     any                     `json:"codeDefault"`
	DefaultOverride any                     `json:"defaultOverride"`
	Description     string                  `json:"description"`
	Lifecycle       string                  `json:"lifecycle"`
	Governance      string                  `json:"governance"`
	InCode          bool                    `json:"inCode"`
	Killed          bool                    `json:"killed"`
	EffectiveValue  any                     `json:"effectiveValue"`
	EffectiveReason string                  `json:"effectiveReason"`
	Override        *ClientOverrideResponse `json:"override,omitempty"`
}

// ClientFlagListResponse wraps a client's cross-application feature flag view.
type ClientFlagListResponse struct {
	ClientID         string                   `json:"clientId"`
	ClientIdentifier string                   `json:"clientIdentifier"`
	Items            []ClientFlagItemResponse `json:"items"`
}
