package sdksync

import (
	"context"

	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// Meters sync: POST /api/applications/{appCode}/meters/sync (docs/metering-spec.md section 2). An
// application declares its meters in code and syncs them; the payload is the set (an unlisted
// meter is retired, never deleted). A unit never changes: 409 METER_UNIT_CHANGED.

type syncMeterRequest struct {
	Code        string  `json:"code" doc:"{application}:{subdomain}:{aggregate}:{meter}; the first segment is the application of the path"`
	Name        string  `json:"name" doc:"1 to 100 characters, shown on the operator's pages and statements"`
	Description *string `json:"description,omitempty" doc:"At most 1000 characters"`
	Unit        string  `json:"unit" doc:"[a-z][a-z0-9-]{0,31}, such as count, bytes or seconds; never changes once synced"`
}

type syncMetersRequest struct {
	Meters []syncMeterRequest `json:"meters"`
}

type syncMetersInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    syncMetersRequest
}

func (s *State) syncMeters(ctx context.Context, in *syncMetersInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncMeters(ac); err != nil {
		return nil, err
	}
	if s.Meters == nil {
		return nil, usecase.Internal("METERS", "meters sync is not wired", nil)
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}
	cmd := meterops.SyncMetersCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		Meters:          make([]meterops.SyncMeterInput, 0, len(in.Body.Meters)),
	}
	for _, m := range in.Body.Meters {
		cmd.Meters = append(cmd.Meters, meterops.SyncMeterInput{Code: m.Code, Name: m.Name, Description: m.Description, Unit: m.Unit})
	}
	event, err := usecaseop.Run(ctx, s.UoW, meterops.SyncMeters(s.Meters), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	codes := event.SyncedCodes
	if codes == nil {
		codes = []string{}
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: event.ApplicationCode,
		Created:         event.Created,
		Updated:         event.Updated,
		Deleted:         event.Retired,
		SyncedCodes:     codes,
	}}, nil
}
