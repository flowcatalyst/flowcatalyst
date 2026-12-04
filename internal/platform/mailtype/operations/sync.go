package operations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// SyncMailTypeInput is one type of a sync.
type SyncMailTypeInput struct {
	Code                string  `json:"code"`
	Name                string  `json:"name"`
	Description         *string `json:"description,omitempty"`
	RepeatWindowSeconds int64   `json:"repeatWindowSeconds"`
}

// SyncMailTypesCommand declares an application's mail types. PlatformApplicationID is the
// platform application's id, under which a new type's meter is created.
type SyncMailTypesCommand struct {
	ApplicationID         string              `json:"applicationId"`
	ApplicationCode       string              `json:"applicationCode"`
	PlatformApplicationID string              `json:"platformApplicationId"`
	MailTypes             []SyncMailTypeInput `json:"mailTypes"`
}

// The refusals of a mail-type sync. Every one refuses the whole sync; nothing is written.
const (
	CodeMailTypeCodeInvalid = "MAIL_TYPE_CODE_INVALID"
	CodeMailTypeNotOwned    = "MAIL_TYPE_NOT_OWNED"
	CodeMailTypeDuplicate   = "MAIL_TYPE_DUPLICATE"
	CodeMailTypeInvalid     = "MAIL_TYPE_INVALID"
	codeApplicationNeeded   = "APPLICATION_REQUIRED"
)

// SyncMailTypes creates the listed types that are new (each with its platform meter) and updates
// the name, description and declared repeat window of those that exist. An unlisted type is kept:
// deliveries, limits and the record name it. The operator's repeat window and the essential mark
// are never touched (the framework contract's rulings 8 and 11).
//
// Authorization is the handler's (the sync permission and requireAppAccess on the application of
// the path): the op is reached only through that route, and Validate confines every code to the
// command's application.
func SyncMailTypes(repo *mailtype.Repository) usecaseop.Operation[SyncMailTypesCommand, MailTypesSynced] {
	return usecaseop.Operation[SyncMailTypesCommand, MailTypesSynced]{
		Name:      "SyncMailTypes",
		Validate:  validateSync,
		Authorize: usecaseop.Public[SyncMailTypesCommand],
		Execute: func(ctx context.Context, cmd SyncMailTypesCommand, ec usecase.ExecutionContext) (usecaseop.Plan[MailTypesSynced], error) {
			existing, err := repo.FindByApplication(ctx, cmd.ApplicationID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find mail types failed", err)
			}
			byCode := make(map[string]*mailtype.Type, len(existing))
			for i := range existing {
				byCode[existing[i].Code] = &existing[i]
			}
			now := time.Now().UTC()
			var (
				changed          []mailtype.Type
				created, updated uint32
				codes            = make([]string, 0, len(cmd.MailTypes))
			)
			for _, in := range cmd.MailTypes {
				codes = append(codes, in.Code)
				window := int32(in.RepeatWindowSeconds) //nolint:gosec // validated: 0 to 86400
				cur, ok := byCode[in.Code]
				if !ok {
					seg, _ := mailtype.ParseCode(in.Code) // validated
					changed = append(changed, *mailtype.New(cmd.ApplicationID, seg, in.Code, in.Name, in.Description, window, cmd.PlatformApplicationID, now))
					created++
					continue
				}
				if cur.Name == in.Name && sameText(cur.Description, in.Description) && cur.DeclaredRepeatWindowSeconds == window {
					continue
				}
				cur.Name, cur.Description, cur.DeclaredRepeatWindowSeconds, cur.UpdatedAt = in.Name, in.Description, window, now
				changed = append(changed, *cur)
				updated++
			}
			event := MailTypesSynced{
				Metadata:        usecase.NewEventMetadata(ec, MailTypesSyncedType, MailSourceConst, "platform.mail-types."+cmd.ApplicationCode),
				ApplicationCode: cmd.ApplicationCode,
				Created:         created, Updated: updated,
				SyncedCodes: codes,
			}
			return usecaseop.SaveAll(changed, repo, event), nil
		},
	}
}

func validateSync(_ context.Context, cmd SyncMailTypesCommand) error {
	if strings.TrimSpace(cmd.ApplicationID) == "" || strings.TrimSpace(cmd.ApplicationCode) == "" || strings.TrimSpace(cmd.PlatformApplicationID) == "" {
		return usecase.Validation(codeApplicationNeeded, "the application and the platform application are required")
	}
	seen := make(map[string]bool, len(cmd.MailTypes))
	for _, in := range cmd.MailTypes {
		seg, err := mailtype.ParseCode(in.Code)
		if err != nil {
			return usecase.Validation(CodeMailTypeCodeInvalid, err.Error())
		}
		if seg.Application != cmd.ApplicationCode {
			return usecase.Validation(CodeMailTypeNotOwned, fmt.Sprintf(
				"the mail type %s belongs to application %s, not %s: an application syncs its own mail types", in.Code, seg.Application, cmd.ApplicationCode))
		}
		if seen[in.Code] {
			return usecase.Validation(CodeMailTypeDuplicate, "the mail type "+in.Code+" is listed twice")
		}
		seen[in.Code] = true
		if n := len([]rune(strings.TrimSpace(in.Name))); n == 0 || n > mailtype.MaxNameLength {
			return usecase.Validation(CodeMailTypeInvalid, fmt.Sprintf("the name of mail type %s is 1 to %d characters", in.Code, mailtype.MaxNameLength))
		}
		if in.Description != nil && len([]rune(*in.Description)) > mailtype.MaxDescriptionLength {
			return usecase.Validation(CodeMailTypeInvalid, fmt.Sprintf("the description of mail type %s is at most %d characters", in.Code, mailtype.MaxDescriptionLength))
		}
		if in.RepeatWindowSeconds < 0 || in.RepeatWindowSeconds > mailtype.MaxRepeatWindowSeconds {
			return usecase.Validation(CodeMailTypeInvalid, fmt.Sprintf("the repeat window of mail type %s is 0 to %d seconds", in.Code, mailtype.MaxRepeatWindowSeconds))
		}
	}
	return nil
}

// sameText compares two optional texts by value (nil equals nil only).
func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
