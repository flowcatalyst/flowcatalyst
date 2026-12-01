// dto.go contains the wire-format types for the dispatch job descriptor API.
package api

import (
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
)

// CreateDispatchJobDescriptorRequest is the wire body for
// POST /api/dispatch-job-descriptors.
type CreateDispatchJobDescriptorRequest struct {
	Code        string  `json:"code" maxLength:"200" doc:"Dispatch job code: application:subdomain:aggregate:action"`
	Name        string  `json:"name" maxLength:"255" doc:"What a job of this code is, in words"`
	Description *string `json:"description,omitempty"`
}

func (r CreateDispatchJobDescriptorRequest) toCommand() operations.CreateCommand {
	return operations.CreateCommand{Code: r.Code, Name: r.Name, Description: r.Description}
}

// UpdateDispatchJobDescriptorRequest is the wire body for
// PUT /api/dispatch-job-descriptors/{id}. The code cannot change.
type UpdateDispatchJobDescriptorRequest struct {
	Name        *string `json:"name,omitempty" maxLength:"255"`
	Description *string `json:"description,omitempty" doc:"Omitted leaves it; blank clears it."`
}

func (r UpdateDispatchJobDescriptorRequest) toCommand(id string) operations.UpdateCommand {
	return operations.UpdateCommand{ID: id, Name: r.Name, Description: r.Description}
}

// DispatchJobDescriptorResponse mirrors dispatchjobdescriptor.DispatchJobDescriptor.
type DispatchJobDescriptorResponse struct {
	ID              string          `json:"id"`
	Code            string          `json:"code"`
	ApplicationCode string          `json:"applicationCode"`
	Name            string          `json:"name"`
	Description     *string         `json:"description,omitempty"`
	CreatedAt       httpcompat.Time `json:"createdAt"`
	UpdatedAt       httpcompat.Time `json:"updatedAt"`
}

func fromEntity(d *dispatchjobdescriptor.DispatchJobDescriptor) DispatchJobDescriptorResponse {
	return DispatchJobDescriptorResponse{
		ID:              d.ID,
		Code:            d.Code,
		ApplicationCode: d.ApplicationCode,
		Name:            d.Name,
		Description:     d.Description,
		CreatedAt:       jsontime.New(d.CreatedAt),
		UpdatedAt:       jsontime.New(d.UpdatedAt),
	}
}

// DispatchJobDescriptorListResponse is the wire shape for
// GET /api/dispatch-job-descriptors.
type DispatchJobDescriptorListResponse struct {
	Items []DispatchJobDescriptorResponse `json:"items"`
	Total int                             `json:"total"`
}
