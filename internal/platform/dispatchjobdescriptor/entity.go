// Package dispatchjobdescriptor is the catalogue of dispatch job display
// names: one row per dispatch job code naming what a job of that code is, in
// words. The console labels a job raised without a subscription from it, so
// the name is held once here instead of on every job row (see labels.go).
package dispatchjobdescriptor

import (
	"errors"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Column widths (migration 133).
const (
	MaxCodeLen        = 200
	MaxApplicationLen = 100
	MaxNameLen        = 255
)

// DispatchJobDescriptor is the aggregate root.
type DispatchJobDescriptor struct {
	ID string `json:"id"`
	// Code is the four-segment application:subdomain:aggregate:action code
	// of the jobs it names.
	Code string `json:"code"`
	// ApplicationCode is the code's first segment.
	ApplicationCode string    `json:"applicationCode"`
	Name            string    `json:"name"`
	Description     *string   `json:"description,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (d DispatchJobDescriptor) IDStr() string { return d.ID }

// ParseCode checks a descriptor code (application:subdomain:aggregate:action,
// every segment non-empty, as an event type code) and returns its application
// segment.
func ParseCode(code string) (application string, err error) {
	parts := strings.Split(code, ":")
	if len(parts) != 4 {
		return "", errors.New("code must follow format: application:subdomain:aggregate:action")
	}
	names := [...]string{"application", "subdomain", "aggregate", "action"}
	for i, p := range parts {
		if strings.TrimSpace(p) == "" {
			return "", errors.New("code part '" + names[i] + "' cannot be empty")
		}
	}
	if len(parts[0]) > MaxApplicationLen {
		return "", errors.New("code part 'application' must be at most 100 characters")
	}
	return parts[0], nil
}

// New constructs a descriptor from a code ParseCode accepts.
func New(code, name string) (*DispatchJobDescriptor, error) {
	app, err := ParseCode(code)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &DispatchJobDescriptor{
		ID:              tsid.Generate(tsid.DispatchJobDescriptor),
		Code:            code,
		ApplicationCode: app,
		Name:            name,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}
