// Package api wires HTTP routes for the dispatch job descriptors via huma.
package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// State bundles deps.
type State struct {
	Repo *dispatchjobdescriptor.Repository
	UoW  *usecasepgx.UnitOfWork
	// Apps resolves a descriptor's application code, to confine an
	// application-scoped caller to its own applications' descriptors.
	Apps dispatchjobdescriptor.ApplicationLookup
}

const tag = "dispatch-job-descriptors"

// Register mounts the dispatch-job-descriptor endpoints.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Get(g, "listDispatchJobDescriptors", "/api/dispatch-job-descriptors", "List dispatch job descriptors", s.list)
	apiroute.Post(g, "createDispatchJobDescriptor", "/api/dispatch-job-descriptors", "Create a dispatch job descriptor", http.StatusCreated, s.create)
	apiroute.Get(g, "getDispatchJobDescriptor", "/api/dispatch-job-descriptors/{id}", "Get a dispatch job descriptor by id", s.getByID)
	apiroute.Put(g, "updateDispatchJobDescriptor", "/api/dispatch-job-descriptors/{id}", "Update a dispatch job descriptor", http.StatusNoContent, s.update)
	apiroute.Delete(g, "deleteDispatchJobDescriptor", "/api/dispatch-job-descriptors/{id}", "Delete a dispatch job descriptor", http.StatusNoContent, s.delete)
}

type listInput struct {
	Application string `query:"application" doc:"Filter by application code"`
}

func (s *State) list(ctx context.Context, in *listInput) (*apicommon.Out[DispatchJobDescriptorListResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadDispatchJobDescriptors(ac); err != nil {
		return nil, err
	}
	rows, err := s.Repo.FindAll(ctx, apicommon.OptStr(in.Application))
	if err != nil {
		return nil, usecase.Internal("REPO", "find_all failed", err)
	}
	visible, err := dispatchjobdescriptor.NewReach(ac, s.Apps).Visible(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := apicommon.MapSlice(visible, fromEntity)
	return &apicommon.Out[DispatchJobDescriptorListResponse]{Body: DispatchJobDescriptorListResponse{Items: out, Total: len(out)}}, nil
}

func (s *State) getByID(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[DispatchJobDescriptorResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanReadDispatchJobDescriptors(ac); err != nil {
		return nil, err
	}
	d, err := s.Repo.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if d == nil {
		return nil, httperror.NotFound("DispatchJobDescriptor", in.ID)
	}
	ok, err := dispatchjobdescriptor.NewReach(ac, s.Apps).Reaches(ctx, d.ApplicationCode)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, httperror.Forbidden("No access to this dispatch job descriptor")
	}
	return &apicommon.Out[DispatchJobDescriptorResponse]{Body: fromEntity(d)}, nil
}

func (s *State) create(ctx context.Context, in *apicommon.In[CreateDispatchJobDescriptorRequest]) (*apicommon.Out[apicommon.CreatedResponse], error) {
	if err := auth.CanCreateDispatchJobDescriptors(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	ec := auth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.CreateDispatchJobDescriptor(s.Repo, s.Apps), in.Body.toCommand(), ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.CreatedResponse]{Body: apicommon.CreatedResponse{ID: event.DescriptorID}}, nil
}

type updateInput struct {
	ID   string `path:"id"`
	Body UpdateDispatchJobDescriptorRequest
}

func (s *State) update(ctx context.Context, in *updateInput) (*apicommon.Empty, error) {
	if err := auth.CanUpdateDispatchJobDescriptors(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	ec := auth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.UpdateDispatchJobDescriptor(s.Repo, s.Apps), in.Body.toCommand(in.ID), ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

func (s *State) delete(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if err := auth.CanDeleteDispatchJobDescriptors(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	ec := auth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteDispatchJobDescriptor(s.Repo, s.Apps), operations.DeleteCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}
