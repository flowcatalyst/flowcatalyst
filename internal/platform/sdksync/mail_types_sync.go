package sdksync

import (
	"context"
	"strings"

	mailtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// Mail types sync: POST /api/applications/{appCode}/mail-types/sync (docs/mail-spec.md section
// 2.2), the framework's category MAIL_TYPES. An application declares its mail types in code; a
// new type is created with its platform meter, a listed one has its name, description and
// declared repeat window updated, and an unlisted one is kept. The operator's repeat window and
// the essential mark are never touched.

type syncMailTypeRequest struct {
	Code                string  `json:"code" doc:"{application}:{subdomain}:{aggregate}:{message}; the first segment is the application of the path"`
	Name                string  `json:"name" doc:"1 to 100 characters, shown on the operator's pages"`
	Description         *string `json:"description,omitempty" doc:"At most 1000 characters"`
	RepeatWindowSeconds int64   `json:"repeatWindowSeconds" doc:"The declared repeat window, 0 (off) to 86400; an operator's value overrides it and is kept"`
}

type syncMailTypesRequest struct {
	MailTypes []syncMailTypeRequest `json:"mailTypes"`
}

type syncMailTypesInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    syncMailTypesRequest
}

func (s *State) syncMailTypes(ctx context.Context, in *syncMailTypesInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncMailTypes(ac); err != nil {
		return nil, err
	}
	if s.MailTypes == nil {
		return nil, usecase.Internal("MAIL_TYPES", "mail-type sync is not wired", nil)
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}
	platformApp, err := s.Apps.FindByCode(ctx, platformevents.PlatformApplication)
	if err != nil || platformApp == nil {
		return nil, usecase.Internal("MAIL_TYPES", "the platform application is not seeded: its meters cannot be created", err)
	}
	cmd := mailtypeops.SyncMailTypesCommand{
		ApplicationID:         string(app.ID),
		ApplicationCode:       app.Code,
		PlatformApplicationID: string(platformApp.ID),
		MailTypes:             make([]mailtypeops.SyncMailTypeInput, 0, len(in.Body.MailTypes)),
	}
	for _, t := range in.Body.MailTypes {
		desc := t.Description
		if desc != nil && strings.TrimSpace(*desc) == "" {
			desc = nil
		}
		cmd.MailTypes = append(cmd.MailTypes, mailtypeops.SyncMailTypeInput{
			Code: t.Code, Name: t.Name, Description: desc, RepeatWindowSeconds: t.RepeatWindowSeconds,
		})
	}
	event, err := usecaseop.Run(ctx, s.UoW, mailtypeops.SyncMailTypes(s.MailTypes), cmd, auth.NewExecutionContext(ctx))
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
		Deleted:         0,
		SyncedCodes:     codes,
	}}, nil
}
