package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	DescriptorCreatedType = "platform:admin:dispatch-job-descriptor:created"
	DescriptorUpdatedType = "platform:admin:dispatch-job-descriptor:updated"
	DescriptorDeletedType = "platform:admin:dispatch-job-descriptor:deleted"
	Source                = "platform:admin"
)

func subjectFor(id string) string { return "platform.dispatchjobdescriptor." + id }
func groupFor(id string) string   { return "platform:dispatchjobdescriptor:" + id }

// DescriptorCreated records a new descriptor.
type DescriptorCreated struct {
	Metadata     usecase.EventMetadata
	DescriptorID string
	Code         string
	Name         string
}

func (e DescriptorCreated) EventID() string       { return e.Metadata.EventID }
func (e DescriptorCreated) EventType() string     { return DescriptorCreatedType }
func (e DescriptorCreated) SpecVersion() string   { return "1.0" }
func (e DescriptorCreated) Source() string        { return Source }
func (e DescriptorCreated) Subject() string       { return subjectFor(e.DescriptorID) }
func (e DescriptorCreated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e DescriptorCreated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e DescriptorCreated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e DescriptorCreated) CausationID() string   { return e.Metadata.CausationID }
func (e DescriptorCreated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e DescriptorCreated) MessageGroup() string  { return groupFor(e.DescriptorID) }
func (e DescriptorCreated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		DescriptorID string `json:"descriptorId"`
		Code         string `json:"code"`
		Name         string `json:"name"`
	}{e.DescriptorID, e.Code, e.Name})
}

// DescriptorUpdated records a changed name or description.
type DescriptorUpdated struct {
	Metadata     usecase.EventMetadata
	DescriptorID string
	Code         string
	Name         string
}

func (e DescriptorUpdated) EventID() string       { return e.Metadata.EventID }
func (e DescriptorUpdated) EventType() string     { return DescriptorUpdatedType }
func (e DescriptorUpdated) SpecVersion() string   { return "1.0" }
func (e DescriptorUpdated) Source() string        { return Source }
func (e DescriptorUpdated) Subject() string       { return subjectFor(e.DescriptorID) }
func (e DescriptorUpdated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e DescriptorUpdated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e DescriptorUpdated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e DescriptorUpdated) CausationID() string   { return e.Metadata.CausationID }
func (e DescriptorUpdated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e DescriptorUpdated) MessageGroup() string  { return groupFor(e.DescriptorID) }
func (e DescriptorUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		DescriptorID string `json:"descriptorId"`
		Code         string `json:"code"`
		Name         string `json:"name"`
	}{e.DescriptorID, e.Code, e.Name})
}

// DescriptorDeleted records a removed descriptor.
type DescriptorDeleted struct {
	Metadata     usecase.EventMetadata
	DescriptorID string
	Code         string
}

func (e DescriptorDeleted) EventID() string       { return e.Metadata.EventID }
func (e DescriptorDeleted) EventType() string     { return DescriptorDeletedType }
func (e DescriptorDeleted) SpecVersion() string   { return "1.0" }
func (e DescriptorDeleted) Source() string        { return Source }
func (e DescriptorDeleted) Subject() string       { return subjectFor(e.DescriptorID) }
func (e DescriptorDeleted) Time() time.Time       { return e.Metadata.OccurredAt }
func (e DescriptorDeleted) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e DescriptorDeleted) CorrelationID() string { return e.Metadata.CorrelationID }
func (e DescriptorDeleted) CausationID() string   { return e.Metadata.CausationID }
func (e DescriptorDeleted) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e DescriptorDeleted) MessageGroup() string  { return groupFor(e.DescriptorID) }
func (e DescriptorDeleted) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		DescriptorID string `json:"descriptorId"`
		Code         string `json:"code"`
	}{e.DescriptorID, e.Code})
}
