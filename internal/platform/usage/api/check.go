package api

import (
	"context"
	"strconv"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// CheckRequest is the body of POST /api/usage/check.
type CheckRequest struct {
	Meter      string `json:"meter" doc:"A synced meter of the caller's application"`
	Quantity   int64  `json:"quantity" doc:"What the work would use, 1 to 1000000000000"`
	ClientCode string `json:"clientCode" doc:"The client's identifier (or its clt_ id)"`
}

// CheckResponse is the answer: ALLOWED or EXCEEDED, with the window it is about. Without a quota
// only outcome, meter and quantity are given. Remaining comes with ALLOWED, quota and used with
// EXCEEDED.
type CheckResponse struct {
	Outcome      string     `json:"outcome" enum:"ALLOWED,EXCEEDED"`
	Meter        string     `json:"meter"`
	Quantity     int64      `json:"quantity"`
	Remaining    *int64     `json:"remaining,omitempty" doc:"ALLOWED: quota - used - quantity in the tightest window"`
	Quota        *int64     `json:"quota,omitempty" doc:"EXCEEDED: the window's quota"`
	Used         *int64     `json:"used,omitempty" doc:"EXCEEDED: what the client used in the window"`
	Window       string     `json:"window,omitempty" enum:"HOUR,DAY,MONTH" doc:"The UTC window the answer is about"`
	WindowEndsAt *time.Time `json:"windowEndsAt,omitempty" doc:"When the window ends: an EXCEEDED caller can retry then"`
}

// The refusal of a malformed check.
const CodeInvalidCheck = "INVALID_CHECK"

func (s *State) check(ctx context.Context, req *apicommon.In[CheckRequest]) (*apicommon.Out[CheckResponse], error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanCheckUsage(ac); err != nil {
		return nil, err
	}
	in := req.Body
	if in.Quantity < MinQuantity || in.Quantity > MaxQuantity {
		return nil, usecase.Validation(CodeInvalidCheck, "quantity is from 1 to "+strconv.FormatInt(MaxQuantity, 10))
	}
	conf := s.confine(ac)
	m, ref, err := conf.meter(ctx, in.Meter)
	if err != nil {
		return nil, err
	}
	if ref != nil {
		return nil, checkRefusal(ref)
	}
	cl, ref, err := conf.client(ctx, in.ClientCode, m)
	if err != nil {
		return nil, err
	}
	if ref != nil {
		return nil, checkRefusal(ref)
	}
	q, err := s.Quotas.FindByClientAndMeter(ctx, string(cl.ID), m.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "quota lookup failed", err)
	}
	out := CheckResponse{Outcome: string(usage.Allowed), Meter: m.Code, Quantity: in.Quantity}
	if q == nil {
		return &apicommon.Out[CheckResponse]{Body: out}, nil
	}
	now := s.now()
	used, err := s.Ledger.Current(ctx, string(cl.ID), m.ID, now)
	if err != nil {
		return nil, usecase.Internal("USAGE", "reading the counters failed", err)
	}
	d := usage.Check(q, used, in.Quantity, now)
	out.Outcome = string(d.Outcome)
	if d.Window != "" {
		out.Window, out.WindowEndsAt = string(d.Window), &d.WindowEndsAt
		if d.Outcome == usage.Exceeded {
			out.Quota, out.Used = &d.Quota, &d.Used
		} else {
			out.Remaining = &d.Remaining
		}
	}
	return &apicommon.Out[CheckResponse]{Body: out}, nil
}

// checkRefusal maps a confinement refusal onto the check's statuses: not owned and forbidden are
// 403, not found 404, malformed 400.
func checkRefusal(r *refusal) error {
	switch r.code {
	case CodeMeterNotOwned, CodeClientForbidden:
		return usecase.Authorization(r.code, r.message)
	case CodeMeterNotFound, CodeClientNotFound:
		return usecase.NotFound(r.code, r.message)
	}
	return usecase.Validation(CodeInvalidCheck, r.message)
}
