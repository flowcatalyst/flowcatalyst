package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// The console's area for an operator's acts on a client.
const clientsTag = "clients"

// registerOffboardings mounts the offboarding routes: the operator's announce,
// list and cancel under the client (docs/client-lifecycle-spec.md section
// 5.2), and the application's claim and report under the application
// (section 6).
func registerOffboardings(api huma.API, s *State) {
	ops := apiroute.New(api, clientsTag)
	apiroute.Post(ops, "announceClientOffboarding", "/api/clients/{id}/offboardings",
		"Announce a client's offboarding for some or all of its applications (operator only)", http.StatusCreated, s.announce)
	apiroute.Get(ops, "listClientOffboardings", "/api/clients/{id}/offboardings",
		"List a client's offboardings, newest first, with each application's progress (operator only)", s.listOffboardings)
	apiroute.Post(ops, "cancelClientOffboarding", "/api/clients/{id}/offboardings/{offboardingId}/cancel",
		"Cancel an offboarding the application has not claimed (operator only)", http.StatusOK, s.cancel)

	app := apiroute.New(api, tag)
	apiroute.Post(app, "claimClientOffboarding", "/api/applications/{appCode}/client-offboardings/{offboardingId}/claim",
		"Claim an offboarding of a client: the answer whether to purge (its service account)", http.StatusOK, s.claim)
	apiroute.Post(app, "reportClientOffboarding", "/api/applications/{appCode}/client-offboardings/{offboardingId}/report",
		"Report the purge of a claimed offboarding (its service account)", http.StatusOK, s.report)
}

func (s *State) deps() operations.Deps {
	return operations.Deps{Clients: s.Clients, Apps: s.Apps, Offboardings: s.Offboardings, MinNotice: s.MinNotice, Now: s.Now}
}

// ── responses ────────────────────────────────────────────────────────────

// OffboardingResponse is one offboarding as the operator sees it.
type OffboardingResponse struct {
	ID                   string     `json:"id" doc:"The offboarding's id (cof_...)"`
	ClientID             string     `json:"clientId"`
	ApplicationID        string     `json:"applicationId"`
	ApplicationCode      string     `json:"applicationCode,omitempty" doc:"The application's code; absent when the application no longer exists"`
	Status               string     `json:"status" enum:"OPEN,CLAIMED,CANCELLED,REPORTED"`
	OffboardDate         time.Time  `json:"offboardDate" doc:"By when the application must have destroyed the client's data and key"`
	AnnouncedAt          time.Time  `json:"announcedAt"`
	AnnouncedBy          *string    `json:"announcedBy,omitempty" doc:"The operator who announced it"`
	CancelledAt          *time.Time `json:"cancelledAt,omitempty"`
	CancelledBy          *string    `json:"cancelledBy,omitempty"`
	ClaimedAt            *time.Time `json:"claimedAt,omitempty"`
	ReportedAt           *time.Time `json:"reportedAt,omitempty"`
	PurgeStartedAt       *time.Time `json:"purgeStartedAt,omitempty"`
	KeyDestroyedAt       *time.Time `json:"keyDestroyedAt,omitempty"`
	PurgedAt             *time.Time `json:"purgedAt,omitempty"`
	NoCopyAfter          *time.Time `json:"noCopyAfter,omitempty"`
	EntitlementRemovedAt *time.Time `json:"entitlementRemovedAt,omitempty" doc:"When the platform removed the entitlement and the application's values for the client"`
}

// OffboardingListResponse is a list of offboardings.
type OffboardingListResponse struct {
	Items []OffboardingResponse `json:"items"`
}

func offboardingResponse(o *clientlifecycle.Offboarding, appCode string) OffboardingResponse {
	r := OffboardingResponse{
		ID: o.ID, ClientID: o.ClientID, ApplicationID: o.ApplicationID, ApplicationCode: appCode,
		Status: string(o.Status), OffboardDate: o.OffboardDate, AnnouncedAt: o.AnnouncedAt, AnnouncedBy: o.AnnouncedBy,
		CancelledAt: o.CancelledAt, CancelledBy: o.CancelledBy, ClaimedAt: o.ClaimedAt, ReportedAt: o.ReportedAt,
		EntitlementRemovedAt: o.EntitlementRemovedAt,
	}
	if rep := o.Report; rep != nil {
		r.PurgeStartedAt, r.KeyDestroyedAt, r.PurgedAt, r.NoCopyAfter = &rep.PurgeStartedAt, rep.KeyDestroyedAt, &rep.PurgedAt, &rep.NoCopyAfter
	}
	return r
}

// ── operator ─────────────────────────────────────────────────────────────

// AnnounceOffboardingRequest names the applications, or all of them.
type AnnounceOffboardingRequest struct {
	OffboardDate    time.Time `json:"offboardDate" doc:"By when the applications must have destroyed the client's data; at least the minimum notice ahead"`
	ApplicationIDs  []string  `json:"applicationIds,omitempty" doc:"The applications to offboard the client from; each must be enabled for it"`
	AllApplications bool      `json:"allApplications,omitempty" doc:"Every application enabled for the client now, one offboarding each"`
}

type announceInput struct {
	ID   string `path:"id" doc:"The client's id (clt_...)"`
	Body AnnounceOffboardingRequest
}

func (s *State) announce(ctx context.Context, in *announceInput) (*apicommon.Out[OffboardingListResponse], error) {
	ec := auth.NewExecutionContext(ctx)
	items, err := usecaseop.RunTx(ctx, s.UoW, operations.Announce(s.deps()), operations.AnnounceCommand{
		ClientID: in.ID, OffboardDate: in.Body.OffboardDate,
		ApplicationIDs: in.Body.ApplicationIDs, AllApplications: in.Body.AllApplications,
	}, ec)
	if err != nil {
		return nil, err
	}
	out := OffboardingListResponse{Items: make([]OffboardingResponse, 0, len(items))}
	for _, o := range items {
		out.Items = append(out.Items, offboardingResponse(o, ""))
	}
	return &apicommon.Out[OffboardingListResponse]{Body: out}, nil
}

func (s *State) listOffboardings(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[OffboardingListResponse], error) {
	if err := auth.CanOffboardClients(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	c, err := s.Clients.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("Client", in.ID)
	}
	listed, err := s.Offboardings.ListByClient(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list offboardings failed", err)
	}
	out := OffboardingListResponse{Items: make([]OffboardingResponse, 0, len(listed))}
	for i := range listed {
		out.Items = append(out.Items, offboardingResponse(&listed[i].Offboarding, listed[i].ApplicationCode))
	}
	return &apicommon.Out[OffboardingListResponse]{Body: out}, nil
}

type cancelInput struct {
	ID            string `path:"id" doc:"The client's id (clt_...)"`
	OffboardingID string `path:"offboardingId" doc:"The offboarding's id (cof_...)"`
}

func (s *State) cancel(ctx context.Context, in *cancelInput) (*apicommon.Out[OffboardingResponse], error) {
	ec := auth.NewExecutionContext(ctx)
	o, err := usecaseop.RunTx(ctx, s.UoW, operations.Cancel(s.deps()),
		operations.CancelCommand{ClientID: in.ID, OffboardingID: in.OffboardingID}, ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[OffboardingResponse]{Body: offboardingResponse(o, "")}, nil
}

// ── application ──────────────────────────────────────────────────────────

// ClaimOffboardingResponse is the claim's answer.
type ClaimOffboardingResponse struct {
	Result    string     `json:"result" enum:"ACCEPTED,CANCELLED,UNKNOWN" doc:"ACCEPTED: purge; CANCELLED: the operator cancelled it, do not purge; UNKNOWN: no such offboarding of this application"`
	ClaimedAt *time.Time `json:"claimedAt,omitempty" doc:"With ACCEPTED: when it was first claimed"`
}

type offboardingInput struct {
	AppCode       string `path:"appCode" doc:"Application code"`
	OffboardingID string `path:"offboardingId" doc:"The offboarding's id (cof_...)"`
}

func (s *State) claim(ctx context.Context, in *offboardingInput) (*apicommon.Out[ClaimOffboardingResponse], error) {
	ec := auth.NewExecutionContext(ctx)
	res, err := usecaseop.RunTx(ctx, s.UoW, operations.Claim(s.deps()),
		operations.ClaimCommand{ApplicationCode: in.AppCode, OffboardingID: in.OffboardingID}, ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[ClaimOffboardingResponse]{Body: ClaimOffboardingResponse{Result: res.Result, ClaimedAt: res.ClaimedAt}}, nil
}

// ReportOffboardingRequest is the application's report: instants only.
type ReportOffboardingRequest struct {
	PurgeStartedAt time.Time  `json:"purgeStartedAt" doc:"When the purge began"`
	KeyDestroyedAt *time.Time `json:"keyDestroyedAt,omitempty" doc:"When the client's data key was destroyed; absent when the application held none"`
	PurgedAt       time.Time  `json:"purgedAt" doc:"When the last of the client's rows was removed"`
	NoCopyAfter    time.Time  `json:"noCopyAfter" doc:"After this no copy of the data remains (backups included)"`
}

type reportInput struct {
	AppCode       string `path:"appCode" doc:"Application code"`
	OffboardingID string `path:"offboardingId" doc:"The offboarding's id (cof_...)"`
	Body          ReportOffboardingRequest
}

// ReportOffboardingResponse is the report's answer.
type ReportOffboardingResponse struct {
	ReportedAt time.Time `json:"reportedAt" doc:"When the platform recorded the report; a repeat answers the first"`
}

func (s *State) report(ctx context.Context, in *reportInput) (*apicommon.Out[ReportOffboardingResponse], error) {
	ec := auth.NewExecutionContext(ctx)
	at, err := usecaseop.RunTx(ctx, s.UoW, operations.Report(s.deps()), operations.ReportCommand{
		ApplicationCode: in.AppCode, OffboardingID: in.OffboardingID,
		PurgeStartedAt: in.Body.PurgeStartedAt, KeyDestroyedAt: in.Body.KeyDestroyedAt,
		PurgedAt: in.Body.PurgedAt, NoCopyAfter: in.Body.NoCopyAfter,
	}, ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[ReportOffboardingResponse]{Body: ReportOffboardingResponse{ReportedAt: at}}, nil
}
