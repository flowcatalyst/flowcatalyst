package operations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// SetQuotaCommand sets the quota of a client on a meter, replacing the one there is. A nil limit
// is no limit in that window; at least one is given.
type SetQuotaCommand struct {
	// ClientID is the client's id or identifier.
	ClientID string `json:"clientId"`
	// Meter is the meter's code.
	Meter    string `json:"meter"`
	PerHour  *int64 `json:"perHour,omitempty"`
	PerDay   *int64 `json:"perDay,omitempty"`
	PerMonth *int64 `json:"perMonth,omitempty"`
}

// The refusals of the quota operations.
const (
	CodeQuotaInvalid   = "QUOTA_INVALID"
	CodeMeterNotFound  = "METER_NOT_FOUND"
	CodeClientNotFound = "CLIENT_NOT_FOUND"
	CodeQuotaNotFound  = "QUOTA_NOT_FOUND"
)

// Quotas is what the quota operations read and write.
type Quotas struct {
	Quotas  *usage.QuotaRepository
	Meters  *meter.Repository
	Clients *client.Repository
}

// SetQuota creates or replaces a client's quota on a meter and emits [QuotaSet]. An operator's
// act (auth.CanManageUsageQuotas): an application never sets its own quota.
func SetQuota(r Quotas) usecaseop.Operation[SetQuotaCommand, QuotaSet] {
	return usecaseop.Operation[SetQuotaCommand, QuotaSet]{
		Name: "SetUsageQuota",
		Validate: func(_ context.Context, cmd SetQuotaCommand) error {
			if strings.TrimSpace(cmd.ClientID) == "" || strings.TrimSpace(cmd.Meter) == "" {
				return usecase.Validation(CodeQuotaInvalid, "clientId and meter are required")
			}
			if cmd.PerHour == nil && cmd.PerDay == nil && cmd.PerMonth == nil {
				return usecase.Validation(CodeQuotaInvalid, "a quota limits at least one window: perHour, perDay or perMonth")
			}
			for name, v := range map[string]*int64{"perHour": cmd.PerHour, "perDay": cmd.PerDay, "perMonth": cmd.PerMonth} {
				if v != nil && (*v < 1 || *v > usage.MaxQuota) {
					return usecase.Validation(CodeQuotaInvalid, fmt.Sprintf("%s is from 1 to %d", name, usage.MaxQuota))
				}
			}
			return nil
		},
		Authorize: func(ctx context.Context, _ SetQuotaCommand) error {
			return auth.CanManageUsageQuotas(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, cmd SetQuotaCommand, ec usecase.ExecutionContext) (usecaseop.Plan[QuotaSet], error) {
			m, err := r.Meters.FindByCode(ctx, cmd.Meter)
			if err != nil {
				return nil, usecase.Internal("REPO", "meter lookup failed", err)
			}
			if m == nil {
				return nil, usecase.NotFound(CodeMeterNotFound, "no meter "+cmd.Meter)
			}
			cl, err := FindClient(ctx, r.Clients, cmd.ClientID)
			if err != nil {
				return nil, err
			}
			q, err := r.Quotas.FindByClientAndMeter(ctx, string(cl.ID), m.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "quota lookup failed", err)
			}
			now := time.Now().UTC()
			if q == nil {
				q = usage.NewQuota(string(cl.ID), m.ID, now)
			}
			q.PerHour, q.PerDay, q.PerMonth, q.UpdatedAt = cmd.PerHour, cmd.PerDay, cmd.PerMonth, now
			if ec.PrincipalID != "" {
				by := ec.PrincipalID
				q.UpdatedBy = &by
			}
			event := QuotaSet{
				quotaEvent: newQuotaEvent(ec, QuotaSetType, q.ID, q.ClientID, m.Code),
				PerHour:    q.PerHour, PerDay: q.PerDay, PerMonth: q.PerMonth,
			}
			return usecaseop.Save(q, r.Quotas, event), nil
		},
	}
}

// RemoveQuotaCommand removes a quota by its id.
type RemoveQuotaCommand struct {
	ID string `json:"id"`
}

// RemoveQuota removes a quota and emits [QuotaRemoved]: the client then has no limit on the meter.
func RemoveQuota(r Quotas) usecaseop.Operation[RemoveQuotaCommand, QuotaRemoved] {
	return usecaseop.Operation[RemoveQuotaCommand, QuotaRemoved]{
		Name: "RemoveUsageQuota",
		Validate: func(_ context.Context, cmd RemoveQuotaCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation(CodeQuotaInvalid, "id is required")
			}
			return nil
		},
		Authorize: func(ctx context.Context, _ RemoveQuotaCommand) error {
			return auth.CanManageUsageQuotas(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, cmd RemoveQuotaCommand, ec usecase.ExecutionContext) (usecaseop.Plan[QuotaRemoved], error) {
			q, err := r.Quotas.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "quota lookup failed", err)
			}
			if q == nil {
				return nil, usecase.NotFound(CodeQuotaNotFound, "no quota "+cmd.ID)
			}
			code := q.MeterID
			if m, err := r.Meters.FindByID(ctx, q.MeterID); err == nil && m != nil {
				code = m.Code
			}
			return usecaseop.Delete(q, r.Quotas, QuotaRemoved{newQuotaEvent(ec, QuotaRemovedType, q.ID, q.ClientID, code)}), nil
		},
	}
}

// FindClient loads a client by its id or its identifier; 404 CLIENT_NOT_FOUND when neither names
// one.
func FindClient(ctx context.Context, clients *client.Repository, idOrIdentifier string) (*client.Client, error) {
	key := strings.TrimSpace(idOrIdentifier)
	cl, err := clients.FindByIdentifier(ctx, key)
	if err == nil && cl == nil && strings.HasPrefix(key, "clt_") {
		cl, err = clients.FindByID(ctx, key)
	}
	if err != nil {
		return nil, usecase.Internal("REPO", "client lookup failed", err)
	}
	if cl == nil {
		return nil, usecase.NotFound(CodeClientNotFound, "no client "+key)
	}
	return cl, nil
}
