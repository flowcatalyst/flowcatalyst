package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// newSyntheticUserCmd is `fcdev synthetic-user`: provision, list and rotate
// passwords for synthetic (non-human smoke / QA) users against any configured
// platform profile (local, nonprod or prod).
func newSyntheticUserCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "synthetic-user",
		Short: "Provision and manage synthetic (test / smoke) users",
		Long: `Create, list and rotate passwords for synthetic (non-human) user principals.

Synthetic users never receive platform email, cannot hold ANCHOR scope,
platform roles, or all-applications access, and carry "synthetic": true on
minted OIDC/access tokens.

Passwords are generated server-side (32 random URL-safe characters) and
returned once. Pass --password-only to print only the raw password to stdout
so it can be piped straight into a secrets manager (e.g. AWS SSM Parameter Store).`,
	}
	cmd.AddCommand(
		newSyntheticUserCreateCmd(),
		newSyntheticUserRotatePasswordCmd(),
		newSyntheticUserListCmd(),
	)
	return cmd
}

func newSyntheticUserCreateCmd() *cobra.Command {
	var f fnPlatformFlags
	var email, name, clientRef, rolesCSV, appsCSV string
	var passwordOnly, jsonOut, yes bool

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a synthetic test user with a one-time generated password",
		Long: `Creates a CLIENT-scoped synthetic user with no outbound email and a
server-generated 32-character password (returned once).

Example:
  fcdev synthetic-user create --profile staging \
    --email tester@smoke.example.com \
    --name "Smoke Test User" \
    --client smoke-test-client \
    --roles myapp:viewer`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			email = strings.TrimSpace(email)
			name = strings.TrimSpace(name)
			clientRef = strings.TrimSpace(clientRef)
			if email == "" {
				return errors.New("--email is required")
			}
			if name == "" {
				return errors.New("--name is required")
			}
			if clientRef == "" {
				return errors.New("--client is required (synthetic users must be scoped to a specific client)")
			}

			a, err := newFnAPI(cmd, &f)
			if err != nil {
				return err
			}
			if err := a.confirm("create synthetic user "+email+" for client "+clientRef, yes); err != nil {
				return err
			}

			yesFlag := true
			noFlag := false
			scope := "CLIENT"
			payload := map[string]any{
				"email":            email,
				"name":             name,
				"scope":            scope,
				"clientId":         clientRef,
				"synthetic":        yesFlag,
				"generatePassword": yesFlag,
				"sendInvitation":   noFlag,
			}
			rawBody, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			var created struct {
				ID                string  `json:"id"`
				Email             *string `json:"email"`
				Name              string  `json:"name"`
				Scope             string  `json:"scope"`
				ClientID          *string `json:"clientId"`
				Synthetic         bool    `json:"synthetic"`
				GeneratedPassword *string `json:"generatedPassword"`
			}
			if err := a.do(cmd.Context(), http.MethodPost, "/api/principals/users", bytes.NewReader(rawBody), "application/json", &created); err != nil {
				return err
			}

			if roles := splitCSVFlag(rolesCSV); len(roles) > 0 {
				rb, err := json.Marshal(map[string]any{"roles": roles})
				if err != nil {
					return err
				}
				if err := a.do(cmd.Context(), http.MethodPut, "/api/principals/"+url.PathEscape(created.ID)+"/roles", bytes.NewReader(rb), "application/json", nil); err != nil {
					return fmt.Errorf("created %s but assigning roles failed: %w", created.ID, err)
				}
			}
			if apps := splitCSVFlag(appsCSV); len(apps) > 0 {
				ab, err := json.Marshal(map[string]any{"applicationIds": apps})
				if err != nil {
					return err
				}
				if err := a.do(cmd.Context(), http.MethodPut, "/api/principals/"+url.PathEscape(created.ID)+"/application-access", bytes.NewReader(ab), "application/json", nil); err != nil {
					return fmt.Errorf("created %s but assigning application access failed: %w", created.ID, err)
				}
			}

			pw := deref(created.GeneratedPassword)
			if passwordOnly {
				if pw == "" {
					return errors.New("platform did not return a generated password")
				}
				_, err := fmt.Fprint(cmd.OutOrStdout(), pw)
				return err
			}
			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(created)
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Created synthetic user %s (%s, client=%s)\n", created.ID, deref(created.Email), deref(created.ClientID))
			fmt.Fprintln(cmd.ErrOrStderr(), "Store the generated password below in your secrets manager (shown once):")
			_, err = fmt.Fprintln(cmd.OutOrStdout(), pw)
			return err
		},
	}

	f.add(cmd)
	cmd.Flags().StringVar(&email, "email", "", "email address on a dedicated non-SSO domain (required)")
	cmd.Flags().StringVar(&name, "name", "", "display name (required)")
	cmd.Flags().StringVar(&clientRef, "client", "", "target client id (clt_...) or client identifier slug (required)")
	cmd.Flags().StringVar(&rolesCSV, "roles", "", "optional comma-separated application role names to assign")
	cmd.Flags().StringVar(&appsCSV, "apps", "", "optional comma-separated application IDs to grant access to")
	cmd.Flags().BoolVar(&passwordOnly, "password-only", false, "write ONLY the generated password to stdout (for piping to a secrets manager)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the API JSON response to stdout")
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm production mutation when running non-interactively")
	return cmd
}

func newSyntheticUserRotatePasswordCmd() *cobra.Command {
	var f fnPlatformFlags
	var id, email string
	var passwordOnly, jsonOut, yes bool

	cmd := &cobra.Command{
		Use:   "rotate-password",
		Short: "Generate a fresh password for an existing synthetic user (invalidates sessions)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			id = strings.TrimSpace(id)
			email = strings.ToLower(strings.TrimSpace(email))
			if id == "" && email == "" {
				return errors.New("either --id or --email is required")
			}
			a, err := newFnAPI(cmd, &f)
			if err != nil {
				return err
			}

			targetID := id
			targetEmail := email
			if targetID == "" {
				var list struct {
					Principals []struct {
						ID        string  `json:"id"`
						Email     *string `json:"email"`
						Synthetic bool    `json:"synthetic"`
					} `json:"principals"`
				}
				q := url.Values{}
				q.Set("type", "USER")
				q.Set("synthetic", "true")
				q.Set("q", email)
				if err := a.do(cmd.Context(), http.MethodGet, "/api/principals?"+q.Encode(), nil, "", &list); err != nil {
					return err
				}
				for _, p := range list.Principals {
					if strings.EqualFold(deref(p.Email), email) {
						targetID = p.ID
						targetEmail = deref(p.Email)
						break
					}
				}
				if targetID == "" {
					return fmt.Errorf("no synthetic user found with email %q", email)
				}
			} else {
				var p struct {
					ID        string  `json:"id"`
					Email     *string `json:"email"`
					Synthetic bool    `json:"synthetic"`
				}
				if err := a.do(cmd.Context(), http.MethodGet, "/api/principals/"+url.PathEscape(targetID), nil, "", &p); err != nil {
					return err
				}
				if !p.Synthetic {
					return fmt.Errorf("refusing to rotate password: principal %s is not marked synthetic", targetID)
				}
				targetEmail = deref(p.Email)
			}

			if err := a.confirm("rotate password for synthetic user "+firstNonEmpty(targetEmail, targetID), yes); err != nil {
				return err
			}

			body, err := json.Marshal(map[string]any{"generatePassword": true})
			if err != nil {
				return err
			}
			var res struct {
				Message           string  `json:"message"`
				GeneratedPassword *string `json:"generatedPassword"`
			}
			if err := a.do(cmd.Context(), http.MethodPost, "/api/principals/"+url.PathEscape(targetID)+"/reset-password", bytes.NewReader(body), "application/json", &res); err != nil {
				return err
			}

			pw := deref(res.GeneratedPassword)
			if passwordOnly {
				if pw == "" {
					return errors.New("platform did not return a generated password")
				}
				_, err := fmt.Fprint(cmd.OutOrStdout(), pw)
				return err
			}
			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Rotated password for synthetic user %s (%s); existing sessions invalidated.\n", targetID, targetEmail)
			fmt.Fprintln(cmd.ErrOrStderr(), "Store the generated password below in your secrets manager (shown once):")
			_, err = fmt.Fprintln(cmd.OutOrStdout(), pw)
			return err
		},
	}

	f.add(cmd)
	cmd.Flags().StringVar(&id, "id", "", "synthetic principal ID (prn_...)")
	cmd.Flags().StringVar(&email, "email", "", "synthetic principal email address")
	cmd.Flags().BoolVar(&passwordOnly, "password-only", false, "write ONLY the generated password to stdout (for piping to a secrets manager)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the API JSON response to stdout")
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm production mutation when running non-interactively")
	return cmd
}

func newSyntheticUserListCmd() *cobra.Command {
	var f fnPlatformFlags
	var clientID string
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List synthetic test users",
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := newFnAPI(cmd, &f)
			if err != nil {
				return err
			}
			q := url.Values{}
			q.Set("type", "USER")
			q.Set("synthetic", "true")
			if strings.TrimSpace(clientID) != "" {
				q.Set("clientId", strings.TrimSpace(clientID))
			}
			raw, err := a.doRaw(cmd.Context(), http.MethodGet, "/api/principals?"+q.Encode(), nil, "")
			if err != nil {
				return err
			}
			if jsonOut {
				_, err := cmd.OutOrStdout().Write(raw)
				return err
			}
			var page struct {
				Principals []struct {
					ID       string   `json:"id"`
					Name     string   `json:"name"`
					Email    *string  `json:"email"`
					Scope    string   `json:"scope"`
					ClientID *string  `json:"clientId"`
					Active   bool     `json:"active"`
					Roles    []string `json:"roles"`
				} `json:"principals"`
				Total int `json:"total"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tEMAIL\tNAME\tSCOPE\tCLIENT\tACTIVE\tROLES")
			for _, p := range page.Principals {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%t\t%s\n",
					p.ID, deref(p.Email), p.Name, p.Scope, deref(p.ClientID), p.Active, strings.Join(p.Roles, ","))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%d synthetic user(s)\n", page.Total)
			return nil
		},
	}

	f.add(cmd)
	cmd.Flags().StringVar(&clientID, "client", "", "filter to a specific client ID")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the API JSON response to stdout")
	return cmd
}

func splitCSVFlag(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}
