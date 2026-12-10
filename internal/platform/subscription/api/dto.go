// dto.go contains the wire-format types for the subscription API.
package api

import (
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
)

// EventTypeBindingDTO mirrors subscription.EventTypeBinding for the wire.
type EventTypeBindingDTO struct {
	EventTypeID   *string `json:"eventTypeId,omitempty"`
	EventTypeCode string  `json:"eventTypeCode"`
	SpecVersion   *string `json:"specVersion,omitempty"`
	// Filter is refused unless blank: binding filters were never defined or
	// applied (see subscription.EventTypeBinding). Kept on the wire so a
	// client that sends an empty one still parses; never echoed.
	Filter *string `json:"filter,omitempty" doc:"Not supported. Must be absent or empty; a non-empty filter is refused with 400 FILTER_NOT_SUPPORTED (filters were never applied: a binding receives every event of its type)."`
}

func (b EventTypeBindingDTO) toEntity() subscription.EventTypeBinding {
	return subscription.EventTypeBinding{
		EventTypeID:   b.EventTypeID,
		EventTypeCode: b.EventTypeCode,
		SpecVersion:   b.SpecVersion,
		Filter:        b.Filter,
	}
}

func eventTypeBindingFromEntity(b subscription.EventTypeBinding) EventTypeBindingDTO {
	return EventTypeBindingDTO{
		EventTypeID:   b.EventTypeID,
		EventTypeCode: b.EventTypeCode,
		SpecVersion:   b.SpecVersion,
	}
}

// ConfigEntryDTO mirrors subscription.ConfigEntry.
type ConfigEntryDTO struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (c ConfigEntryDTO) toEntity() subscription.ConfigEntry {
	return subscription.ConfigEntry{Key: c.Key, Value: c.Value}
}

func configEntryFromEntity(c subscription.ConfigEntry) ConfigEntryDTO {
	return ConfigEntryDTO{Key: c.Key, Value: c.Value}
}

// CreateSubscriptionRequest is the wire body for POST /api/subscriptions.
type CreateSubscriptionRequest struct {
	Code             string                `json:"code"`
	Name             string                `json:"name"`
	Endpoint         string                `json:"endpoint" doc:"http(s) URL delivery target"`
	Description      *string               `json:"description,omitempty"`
	ClientID         *string               `json:"clientId,omitempty"`
	ConnectionID     *string               `json:"connectionId,omitempty"`
	DispatchPoolID   *string               `json:"dispatchPoolId,omitempty"`
	ServiceAccountID *string               `json:"serviceAccountId,omitempty"`
	EventTypes       []EventTypeBindingDTO `json:"eventTypes,omitempty"`
	CustomConfig     []ConfigEntryDTO      `json:"customConfig,omitempty"`
	Mode             string                `json:"mode,omitempty" doc:"Dispatch mode. Omitted means NEXT_ON_ERROR: a message group is delivered in sequence, one at a time, moving on past a failure. BLOCK_ON_ERROR stops the group at a failure instead; IMMEDIATE opts out of ordering entirely. Ordering applies only to messages that carry a message group."`
	TimeoutSeconds   *int32                `json:"timeoutSeconds,omitempty"`
	MaxRetries       *int32                `json:"maxRetries,omitempty"`
	DelaySeconds     *int32                `json:"delaySeconds,omitempty"`
	MaxAgeSeconds    *int32                `json:"maxAgeSeconds,omitempty"`
	DataOnly         *bool                 `json:"dataOnly,omitempty"`
	Queue            *string               `json:"queue,omitempty" doc:"Dispatch priority: DEFAULT or HIGH_PRIORITY (matched ignoring case). Selects which of the client's two dispatch queues jobs raised from this subscription publish to. Omitted or blank leaves it unset, which publishes as DEFAULT."`
	ClientScoped     *bool                 `json:"clientScoped,omitempty" doc:"Subscribes to client-scoped event types. Omitted means false."`
	Sequence         *int32                `json:"sequence,omitempty" doc:"Orders this subscription's dispatch jobs within a message group, lower first. Omitted means 99. Not negative."`
}

func (r CreateSubscriptionRequest) toCommand() operations.CreateCommand {
	events := make([]subscription.EventTypeBinding, 0, len(r.EventTypes))
	for _, b := range r.EventTypes {
		events = append(events, b.toEntity())
	}
	var config []subscription.ConfigEntry
	if r.CustomConfig != nil {
		config = make([]subscription.ConfigEntry, 0, len(r.CustomConfig))
		for _, c := range r.CustomConfig {
			config = append(config, c.toEntity())
		}
	}
	return operations.CreateCommand{
		Code:             r.Code,
		Name:             r.Name,
		Endpoint:         r.Endpoint,
		Description:      r.Description,
		ClientID:         r.ClientID,
		ConnectionID:     r.ConnectionID,
		DispatchPoolID:   r.DispatchPoolID,
		ServiceAccountID: r.ServiceAccountID,
		EventTypes:       events,
		CustomConfig:     config,
		Mode:             r.Mode,
		TimeoutSeconds:   r.TimeoutSeconds,
		MaxRetries:       r.MaxRetries,
		DelaySeconds:     r.DelaySeconds,
		MaxAgeSeconds:    r.MaxAgeSeconds,
		DataOnly:         r.DataOnly,
		Queue:            r.Queue,
		ClientScoped:     r.ClientScoped,
		Sequence:         r.Sequence,
	}
}

// UpdateSubscriptionRequest is the wire body for PUT /api/subscriptions/{id}.
//
// sequence and clientScoped are set at create only (CreateSubscriptionRequest);
// an update body carrying them has them dropped by the leniency net. connectionId IS accepted +
// persisted. queue IS now accepted and persisted — it carries the dispatch
// priority; until then the SPA sent it on every create and both servers
// discarded it silently.
type UpdateSubscriptionRequest struct {
	Name             *string               `json:"name,omitempty"`
	Description      *string               `json:"description,omitempty"`
	Endpoint         *string               `json:"endpoint,omitempty"`
	ConnectionID     *string               `json:"connectionId,omitempty"`
	EventTypes       []EventTypeBindingDTO `json:"eventTypes,omitempty"`
	CustomConfig     []ConfigEntryDTO      `json:"customConfig,omitempty"`
	Mode             *string               `json:"mode,omitempty"`
	TimeoutSeconds   *int32                `json:"timeoutSeconds,omitempty"`
	MaxRetries       *int32                `json:"maxRetries,omitempty"`
	DelaySeconds     *int32                `json:"delaySeconds,omitempty"`
	MaxAgeSeconds    *int32                `json:"maxAgeSeconds,omitempty"`
	DispatchPoolID   *string               `json:"dispatchPoolId,omitempty"`
	ServiceAccountID *string               `json:"serviceAccountId,omitempty"`
	DataOnly         *bool                 `json:"dataOnly,omitempty"`
	Queue            *string               `json:"queue,omitempty" doc:"Dispatch priority: DEFAULT or HIGH_PRIORITY (matched ignoring case). Omitted leaves the stored value alone; an explicit blank clears it, which publishes as DEFAULT."`
}

func (r UpdateSubscriptionRequest) toCommand(id string) operations.UpdateCommand {
	var events []subscription.EventTypeBinding
	if r.EventTypes != nil {
		events = make([]subscription.EventTypeBinding, 0, len(r.EventTypes))
		for _, b := range r.EventTypes {
			events = append(events, b.toEntity())
		}
	}
	var config []subscription.ConfigEntry
	if r.CustomConfig != nil {
		config = make([]subscription.ConfigEntry, 0, len(r.CustomConfig))
		for _, c := range r.CustomConfig {
			config = append(config, c.toEntity())
		}
	}
	return operations.UpdateCommand{
		ID:               id,
		Name:             r.Name,
		Description:      r.Description,
		Endpoint:         r.Endpoint,
		ConnectionID:     r.ConnectionID,
		EventTypes:       events,
		CustomConfig:     config,
		Mode:             r.Mode,
		TimeoutSeconds:   r.TimeoutSeconds,
		MaxRetries:       r.MaxRetries,
		DelaySeconds:     r.DelaySeconds,
		MaxAgeSeconds:    r.MaxAgeSeconds,
		DispatchPoolID:   r.DispatchPoolID,
		ServiceAccountID: r.ServiceAccountID,
		DataOnly:         r.DataOnly,
		Queue:            r.Queue,
	}
}

// SubscriptionResponse mirrors subscription.Subscription.
type SubscriptionResponse struct {
	ID               string                `json:"id"`
	Code             string                `json:"code"`
	ApplicationCode  *string               `json:"applicationCode,omitempty"`
	Name             string                `json:"name"`
	Description      *string               `json:"description,omitempty"`
	ClientID         *string               `json:"clientId,omitempty"`
	ClientIdentifier *string               `json:"clientIdentifier,omitempty"`
	ClientScoped     bool                  `json:"clientScoped"`
	EventTypes       []EventTypeBindingDTO `json:"eventTypes"`
	ConnectionID     *string               `json:"connectionId,omitempty"`
	Endpoint         string                `json:"endpoint"`
	Queue            *string               `json:"queue,omitempty"`
	CustomConfig     []ConfigEntryDTO      `json:"customConfig"`
	Source           string                `json:"source"`
	Status           string                `json:"status" doc:"ACTIVE; PAUSED (its jobs are made and held until resumed); DISABLED (its events make no jobs until enabled)"`
	MaxAgeSeconds    int32                 `json:"maxAgeSeconds"`
	DispatchPoolID   *string               `json:"dispatchPoolId,omitempty"`
	DispatchPoolCode *string               `json:"dispatchPoolCode,omitempty"`
	DelaySeconds     int32                 `json:"delaySeconds"`
	Sequence         int32                 `json:"sequence"`
	Mode             string                `json:"mode"`
	TimeoutSeconds   int32                 `json:"timeoutSeconds"`
	MaxRetries       int32                 `json:"maxRetries"`
	ServiceAccountID *string               `json:"serviceAccountId,omitempty"`
	DataOnly         bool                  `json:"dataOnly"`
	CreatedBy        *string               `json:"createdBy,omitempty"`
	CreatedAt        httpcompat.Time       `json:"createdAt"`
	UpdatedAt        httpcompat.Time       `json:"updatedAt"`
}

func fromEntity(s *subscription.Subscription) SubscriptionResponse {
	events := make([]EventTypeBindingDTO, 0, len(s.EventTypes))
	for _, b := range s.EventTypes {
		events = append(events, eventTypeBindingFromEntity(b))
	}
	config := make([]ConfigEntryDTO, 0, len(s.CustomConfig))
	for _, c := range s.CustomConfig {
		config = append(config, configEntryFromEntity(c))
	}
	return SubscriptionResponse{
		ID:               s.ID,
		Code:             s.Code,
		ApplicationCode:  s.ApplicationCode,
		Name:             s.Name,
		Description:      s.Description,
		ClientID:         ids.StringPtr(s.ClientID),
		ClientIdentifier: s.ClientIdentifier,
		ClientScoped:     s.ClientScoped,
		EventTypes:       events,
		ConnectionID:     s.ConnectionID,
		Endpoint:         s.Endpoint,
		Queue:            s.Queue,
		CustomConfig:     config,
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
		CreatedAt:        jsontime.New(s.CreatedAt),
		UpdatedAt:        jsontime.New(s.UpdatedAt),
	}
}

// SubscriptionListResponse is the wire shape for GET /api/subscriptions.
// SPA's SubscriptionListPage reads `response.subscriptions`.
type SubscriptionListResponse struct {
	Subscriptions []SubscriptionResponse `json:"subscriptions"`
	Total         int                    `json:"total"`
}
