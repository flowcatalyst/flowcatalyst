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

// UpdateMailTypeSettingsCommand is an operator's settings of a type (docs/mail-spec.md section
// 2.3): essential, and the repeat window (nil returns to the declared value; 0 turns repeat
// protection off).
type UpdateMailTypeSettingsCommand struct {
	TypeID              string `json:"typeId"`
	Essential           bool   `json:"essential"`
	RepeatWindowSeconds *int64 `json:"repeatWindowSeconds"`
}

// CodeMailTypeNotFound is the refusal of a settings change of a type that does not exist.
const CodeMailTypeNotFound = "MAIL_TYPE_NOT_FOUND"

// UpdateMailTypeSettings sets a type's operator settings: the only route that writes essential
// (the framework contract's ruling 11). Authorization is the handler's (auth.CanManageMail: an
// operator at anchor scope, a person).
func UpdateMailTypeSettings(repo *mailtype.Repository) usecaseop.Operation[UpdateMailTypeSettingsCommand, MailTypeUpdated] {
	return usecaseop.Operation[UpdateMailTypeSettingsCommand, MailTypeUpdated]{
		Name: "UpdateMailTypeSettings",
		Validate: func(_ context.Context, cmd UpdateMailTypeSettingsCommand) error {
			if strings.TrimSpace(cmd.TypeID) == "" {
				return usecase.Validation(CodeMailTypeInvalid, "typeId is required")
			}
			if w := cmd.RepeatWindowSeconds; w != nil && (*w < 0 || *w > mailtype.MaxRepeatWindowSeconds) {
				return usecase.Validation(CodeMailTypeInvalid, fmt.Sprintf("repeatWindowSeconds is 0 to %d", mailtype.MaxRepeatWindowSeconds))
			}
			return nil
		},
		Authorize: usecaseop.Public[UpdateMailTypeSettingsCommand],
		Execute: func(ctx context.Context, cmd UpdateMailTypeSettingsCommand, ec usecase.ExecutionContext) (usecaseop.Plan[MailTypeUpdated], error) {
			t, err := repo.FindByID(ctx, cmd.TypeID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find mail type failed", err)
			}
			if t == nil {
				return nil, usecase.NotFound(CodeMailTypeNotFound, "no mail type "+cmd.TypeID)
			}
			var window *int32
			if cmd.RepeatWindowSeconds != nil {
				w := int32(*cmd.RepeatWindowSeconds) //nolint:gosec // validated: 0 to 86400
				window = &w
			}
			t.SetSettings(cmd.Essential, window, time.Now().UTC())
			event := MailTypeUpdated{
				Metadata: usecase.NewEventMetadata(ec, MailTypeUpdatedType, MailSourceConst, "platform.mail-type."+t.ID),
				TypeID:   t.ID, Code: t.Code, Essential: t.Essential, RepeatWindowSeconds: t.RepeatWindowSeconds,
			}
			return usecaseop.Save(t, repo, event), nil
		},
	}
}
