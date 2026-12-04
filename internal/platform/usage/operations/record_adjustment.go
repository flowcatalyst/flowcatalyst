package operations

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// RecordAdjustmentCommand records a correction of a client's usage on a meter.
type RecordAdjustmentCommand struct {
	// ClientID is the client's id or identifier.
	ClientID string `json:"clientId"`
	// Meter is the meter's code.
	Meter string `json:"meter"`
	// Quantity is non-zero, at most 10^12 either way: negative takes usage off.
	Quantity int64 `json:"quantity"`
	// Reason is 1 to 500 characters.
	Reason string `json:"reason"`
	// ForPeriod is the period corrected, YYYY-MM; optional.
	ForPeriod string `json:"forPeriod,omitempty"`
}

// CodeAdjustmentInvalid refuses a malformed adjustment.
const CodeAdjustmentInvalid = "ADJUSTMENT_INVALID"

// Adjusting is what RecordAdjustment reads and writes.
type Adjusting struct {
	Adjustments *usage.Adjustments
	Statements  *usage.Statements
	Meters      *meter.Repository
	Clients     *client.Repository
	GraceDays   int
	Now         func() time.Time
}

// RecordAdjustment records an adjustment and emits [AdjustmentRecorded]. It lands on the
// statement of ForPeriod when that is still open, else on the current month's; it changes
// statements only (a quota never sees it). An operator's act (auth.CanAdjustUsage).
func RecordAdjustment(r Adjusting) usecaseop.Operation[RecordAdjustmentCommand, AdjustmentRecorded] {
	return usecaseop.Operation[RecordAdjustmentCommand, AdjustmentRecorded]{
		Name: "RecordUsageAdjustment",
		Validate: func(_ context.Context, cmd RecordAdjustmentCommand) error {
			switch {
			case strings.TrimSpace(cmd.ClientID) == "" || strings.TrimSpace(cmd.Meter) == "":
				return usecase.Validation(CodeAdjustmentInvalid, "clientId and meter are required")
			case cmd.Quantity == 0 || cmd.Quantity > usage.MaxAdjustment || cmd.Quantity < -usage.MaxAdjustment:
				return usecase.Validation(CodeAdjustmentInvalid, fmt.Sprintf("quantity is non-zero, at most %d either way", usage.MaxAdjustment))
			case strings.TrimSpace(cmd.Reason) == "" || utf8.RuneCountInString(cmd.Reason) > 500:
				return usecase.Validation(CodeAdjustmentInvalid, "reason is 1 to 500 characters")
			}
			if cmd.ForPeriod != "" {
				if _, ok := usage.ParsePeriod(cmd.ForPeriod); !ok {
					return usecase.Validation(CodeAdjustmentInvalid, "forPeriod is YYYY-MM")
				}
			}
			return nil
		},
		Authorize: func(ctx context.Context, _ RecordAdjustmentCommand) error {
			return auth.CanAdjustUsage(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, cmd RecordAdjustmentCommand, ec usecase.ExecutionContext) (usecaseop.Plan[AdjustmentRecorded], error) {
			now := r.Now().UTC()
			current := usage.MonthStart(now)
			landing := current
			var forPeriod *time.Time
			var forLabel *string
			if cmd.ForPeriod != "" {
				p, _ := usage.ParsePeriod(cmd.ForPeriod) // validated
				if p.After(current) {
					return nil, usecase.Validation(CodeAdjustmentInvalid, "forPeriod "+cmd.ForPeriod+" has not started")
				}
				forPeriod, forLabel = &p, &cmd.ForPeriod
				closed, err := r.Statements.IsClosed(ctx, p)
				if err != nil {
					return nil, usecase.Internal("REPO", "period lookup failed", err)
				}
				if !closed && !p.Before(usage.OpenPeriodStart(now, r.GraceDays)) {
					landing = p
				}
			}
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
			a := &usage.Adjustment{
				ID: usage.NewAdjustmentID(), ClientID: string(cl.ID), MeterID: m.ID, ApplicationID: m.ApplicationID,
				Quantity: cmd.Quantity, Reason: strings.TrimSpace(cmd.Reason), Period: landing, ForPeriod: forPeriod,
				CreatedAt: now, CreatedBy: ec.PrincipalID,
			}
			event := AdjustmentRecorded{
				usageEvent:   newUsageEvent(ec, AdjustmentRecordedType, "platform.usage.adjustment."+a.ID, a.ClientID),
				AdjustmentID: a.ID, MeterCode: m.Code, Quantity: a.Quantity, Period: usage.Period(landing), ForPeriod: forLabel,
			}
			return usecaseop.Save(a, r.Adjustments, event), nil
		},
	}
}
