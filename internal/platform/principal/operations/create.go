package operations

import (
	"context"
	"regexp"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordhash"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordpolicy"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

var emailPattern = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

// CreateCommand is the input DTO.
type CreateCommand struct {
	Email    string  `json:"email"`
	Name     *string `json:"name,omitempty"`
	Scope    string  `json:"scope"`
	ClientID *string `json:"clientId,omitempty"`
	Password *string `json:"password,omitempty"`
	IDPType  *string `json:"idpType,omitempty"`
	// Synthetic marks this user as a non-human test / smoke-test principal.
	// Synthetic users cannot have ANCHOR scope or OIDC auth, never receive
	// email, and auto-generate a strong one-time password when Password is
	// omitted.
	Synthetic bool `json:"synthetic,omitempty"`
	// GeneratePassword asks the platform to generate a strong random password
	// and return it once on the create response (via PopGeneratedPassword).
	// Mutually exclusive with Password; refused for OIDC users.
	GeneratePassword bool `json:"generatePassword,omitempty"`
}

// CreateUser creates a user principal and emits [UserCreated].
//
// Authorize is intentionally Public: this op is invoked by TWO entry points
// with DIFFERENT gating — the admin controller (coarse CanCreatePrincipals +
// per-resource RequireUserAdmin against the resolved client + the
// "client-admins create CLIENT-scope only" rule, done in the handler) AND the
// UNAUTHENTICATED login JIT-provisioning flow (auth/bridge, which provisions a
// just-authenticated federated user). Baking an admin check in here would break
// login JIT provisioning, so authorization stays at each caller.
func CreateUser(repo *principal.Repository) usecaseop.Operation[CreateCommand, UserCreated] {
	return usecaseop.Operation[CreateCommand, UserCreated]{
		Name: "CreateUser",
		Validate: func(_ context.Context, cmd CreateCommand) error {
			email := strings.ToLower(strings.TrimSpace(cmd.Email))
			if email == "" {
				return usecase.Validation("EMAIL_REQUIRED", "email is required")
			}
			if !emailPattern.MatchString(email) {
				return usecase.Validation("INVALID_EMAIL", "email must be a valid address")
			}
			switch cmd.Scope {
			case "ANCHOR", "PARTNER", "CLIENT":
			default:
				return usecase.Validation("INVALID_SCOPE", "scope must be ANCHOR, PARTNER, or CLIENT")
			}
			if (cmd.Scope == "CLIENT" || cmd.Scope == "PARTNER") && cmd.ClientID == nil {
				return usecase.Validation("CLIENT_REQUIRED", "clientId is required for PARTNER or CLIENT scope")
			}
			if cmd.Synthetic && cmd.Scope == "ANCHOR" {
				return usecase.Validation("SYNTHETIC_ANCHOR_FORBIDDEN", "synthetic users cannot have ANCHOR scope; assign them to a specific client")
			}
			if cmd.Synthetic && cmd.IDPType != nil && *cmd.IDPType == "OIDC" {
				return usecase.Validation("SYNTHETIC_OIDC_FORBIDDEN", "synthetic users must use internal password authentication, not OIDC")
			}
			if cmd.GeneratePassword && cmd.Password != nil && *cmd.Password != "" {
				return usecase.Validation("PASSWORD_CONFLICT", "cannot specify both password and generatePassword")
			}
			if cmd.GeneratePassword && cmd.IDPType != nil && *cmd.IDPType == "OIDC" {
				return usecase.Validation("PASSWORD_NOT_ALLOWED_FOR_OIDC", "cannot generate a password for an OIDC user")
			}
			if cmd.Password != nil && *cmd.Password != "" {
				name := ""
				if cmd.Name != nil {
					name = *cmd.Name
				}
				if v := passwordpolicy.Validate(*cmd.Password, email, name); v != nil {
					return usecase.Validation(v.Code, v.Message)
				}
			}
			return nil
		},
		Authorize: usecaseop.Public[CreateCommand],
		Execute: func(ctx context.Context, cmd CreateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[UserCreated], error) {
			email := strings.ToLower(strings.TrimSpace(cmd.Email))

			existing, err := repo.FindByEmail(ctx, email)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_email failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict("EMAIL_EXISTS", "User with email '"+email+"' already exists")
			}

			// cmd.Scope was already restricted to ANCHOR/PARTNER/CLIENT in
			// Validate above, so ok is guaranteed true here; the fallback error
			// exists only so a future change to that switch can't silently
			// reintroduce a coerced scope.
			scope, ok := principal.ParseScope(cmd.Scope)
			if !ok {
				return nil, usecase.Internal("INVARIANT_SCOPE", "validated scope failed to parse", nil)
			}
			p := principal.NewUser(email, scope)
			p.ClientID = ids.PtrOf[ids.ClientID](cmd.ClientID)
			p.Synthetic = cmd.Synthetic
			if cmd.Name != nil {
				p.Name = strings.TrimSpace(*cmd.Name)
			}
			shouldGenerate := cmd.GeneratePassword || (cmd.Synthetic && (cmd.Password == nil || *cmd.Password == ""))
			switch {
			case shouldGenerate:
				plaintext, gerr := GenerateStrongPassword()
				if gerr != nil {
					return nil, usecase.Internal("PASSWORD_GEN", "generate password failed", gerr)
				}
				hash, herr := passwordhash.Hash(plaintext)
				if herr != nil {
					return nil, usecase.Internal("HASH", "password hash failed", herr)
				}
				p.SetPasswordHash(hash)
				stashGeneratedPassword(string(p.ID), plaintext)
			case cmd.Password != nil && *cmd.Password != "":
				hash, err := passwordhash.Hash(*cmd.Password)
				if err != nil {
					return nil, usecase.Internal("HASH", "password hash failed", err)
				}
				p.SetPasswordHash(hash)
			}
			if cmd.IDPType != nil && *cmd.IDPType == "OIDC" {
				if p.UserIdentity != nil {
					p.UserIdentity.PasswordHash = nil
					provider := "OIDC"
					p.UserIdentity.Provider = &provider
				}
			}

			event := UserCreated{
				Metadata: usecase.NewEventMetadata(ec, UserCreatedType, Source, subjectFor(p.ID)),
				UserID:   p.ID,
				Email:    email,
			}
			return usecaseop.Save(p, repo, event), nil
		},
	}
}
