package api

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// MeterResponse is a synced meter.
type MeterResponse struct {
	ID              string    `json:"id"`
	Code            string    `json:"code"`
	ApplicationCode string    `json:"applicationCode"`
	Subdomain       string    `json:"subdomain"`
	Name            string    `json:"name"`
	Description     *string   `json:"description,omitempty"`
	Unit            string    `json:"unit"`
	Retired         bool      `json:"retired"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// MetersResponse is the meter list.
type MetersResponse struct {
	Meters []MeterResponse `json:"meters"`
}

type listMetersInput struct {
	Application string `query:"application" doc:"Only this application's meters (its code)"`
}

func (s *State) listMeters(ctx context.Context, in *listMetersInput) (*apicommon.Out[MetersResponse], error) {
	if err := auth.CanViewUsage(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	var app *string
	if a := strings.TrimSpace(in.Application); a != "" {
		app = &a
	}
	ms, err := s.Meters.List(ctx, app)
	if err != nil {
		return nil, usecase.Internal("REPO", "meters list failed", err)
	}
	out := MetersResponse{Meters: make([]MeterResponse, 0, len(ms))}
	for _, m := range ms {
		out.Meters = append(out.Meters, meterResponse(m))
	}
	return &apicommon.Out[MetersResponse]{Body: out}, nil
}

func meterResponse(m meter.Meter) MeterResponse {
	return MeterResponse{
		ID: m.ID, Code: m.Code, ApplicationCode: m.ApplicationCode, Subdomain: m.Subdomain, Name: m.Name,
		Description: m.Description, Unit: m.Unit, Retired: m.Retired, UpdatedAt: m.UpdatedAt,
	}
}

// QuotaResponse is a quota with its meter and client.
type QuotaResponse struct {
	ID               string    `json:"id"`
	ClientID         string    `json:"clientId"`
	ClientIdentifier string    `json:"clientIdentifier"`
	ClientName       string    `json:"clientName"`
	Meter            string    `json:"meter"`
	MeterName        string    `json:"meterName"`
	Unit             string    `json:"unit"`
	PerHour          *int64    `json:"perHour,omitempty"`
	PerDay           *int64    `json:"perDay,omitempty"`
	PerMonth         *int64    `json:"perMonth,omitempty"`
	UpdatedAt        time.Time `json:"updatedAt"`
	UpdatedBy        *string   `json:"updatedBy,omitempty"`
}

// QuotasResponse is the quota list (at most 1000).
type QuotasResponse struct {
	Quotas []QuotaResponse `json:"quotas"`
}

type listQuotasInput struct {
	ClientID string `query:"clientId" doc:"Only this client's quotas (its id or identifier)"`
	Meter    string `query:"meter" doc:"Only this meter's quotas (its code)"`
}

func (s *State) listQuotas(ctx context.Context, in *listQuotasInput) (*apicommon.Out[QuotasResponse], error) {
	if err := auth.CanViewUsage(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	empty := &apicommon.Out[QuotasResponse]{Body: QuotasResponse{Quotas: []QuotaResponse{}}}
	var clientID, meterID *string
	if c := strings.TrimSpace(in.ClientID); c != "" {
		cl, err := usageops.FindClient(ctx, s.Clients, c)
		if err != nil {
			return nil, err
		}
		id := string(cl.ID)
		clientID = &id
	}
	if code := strings.TrimSpace(in.Meter); code != "" {
		m, err := s.Meters.FindByCode(ctx, code)
		if err != nil {
			return nil, usecase.Internal("REPO", "meter lookup failed", err)
		}
		if m == nil {
			return empty, nil
		}
		meterID = &m.ID
	}
	rows, err := s.Quotas.List(ctx, clientID, meterID)
	if err != nil {
		return nil, usecase.Internal("REPO", "quotas list failed", err)
	}
	out := QuotasResponse{Quotas: make([]QuotaResponse, 0, len(rows))}
	for _, r := range rows {
		out.Quotas = append(out.Quotas, quotaResponse(r))
	}
	return &apicommon.Out[QuotasResponse]{Body: out}, nil
}

func quotaResponse(r usage.QuotaRow) QuotaResponse {
	return QuotaResponse{
		ID: r.ID, ClientID: r.ClientID, ClientIdentifier: r.ClientIdentifier, ClientName: r.ClientName,
		Meter: r.MeterCode, MeterName: r.MeterName, Unit: r.MeterUnit,
		PerHour: r.PerHour, PerDay: r.PerDay, PerMonth: r.PerMonth, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

// SetQuotaRequest is the body of PUT /api/usage/quotas.
type SetQuotaRequest struct {
	ClientID string `json:"clientId" doc:"The client's id or identifier"`
	Meter    string `json:"meter" doc:"The meter's code"`
	PerHour  *int64 `json:"perHour,omitempty" doc:"The limit per UTC hour; omitted is none"`
	PerDay   *int64 `json:"perDay,omitempty" doc:"The limit per UTC day; omitted is none"`
	PerMonth *int64 `json:"perMonth,omitempty" doc:"The limit per UTC calendar month; omitted is none"`
}

// QuotaSetResponse names the quota set.
type QuotaSetResponse struct {
	ID string `json:"id"`
}

func (s *State) quotaOps() usageops.Quotas {
	return usageops.Quotas{Quotas: s.Quotas, Meters: s.Meters, Clients: s.Clients}
}

func (s *State) setQuota(ctx context.Context, req *apicommon.In[SetQuotaRequest]) (*apicommon.Out[QuotaSetResponse], error) {
	if err := auth.CanManageUsageQuotas(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	b := req.Body
	ev, err := usecaseop.Run(ctx, s.UoW, usageops.SetQuota(s.quotaOps()), usageops.SetQuotaCommand{
		ClientID: b.ClientID, Meter: b.Meter, PerHour: b.PerHour, PerDay: b.PerDay, PerMonth: b.PerMonth,
	}, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[QuotaSetResponse]{Body: QuotaSetResponse{ID: ev.QuotaID}}, nil
}

type quotaIDInput struct {
	ID string `path:"id"`
}

func (s *State) removeQuota(ctx context.Context, in *quotaIDInput) (*apicommon.Empty, error) {
	if err := auth.CanManageUsageQuotas(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, usageops.RemoveQuota(s.quotaOps()), usageops.RemoveQuotaCommand{ID: in.ID}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}
