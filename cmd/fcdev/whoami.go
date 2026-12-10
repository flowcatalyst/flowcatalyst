package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// whoamiResponse matches GET /auth/me (internal/platform/auth/login/endpoint.go).
type whoamiResponse struct {
	PrincipalID     string   `json:"principalId"`
	Name            string   `json:"name"`
	Email           string   `json:"email"`
	Tier            string   `json:"tier,omitempty"`
	ClientID        *string  `json:"clientId"`
	Clients         []string `json:"clients,omitempty"`
	Roles           []string `json:"roles"`
	Applications    []string `json:"applications,omitempty"`
	AllApplications bool     `json:"allApplications,omitempty"`
	Permissions     []string `json:"permissions"`
	SsoManaged      bool     `json:"ssoManaged"`
}

func newWhoamiCmd() *cobra.Command {
	var flags fnPlatformFlags
	var showPermissions bool
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show the active identity, roles, and effective permissions for a profile",
		Long: `Calls GET /auth/me on the target platform using the active profile's bearer
token (works for both 'fcdev login' profiles and client_credentials profiles)
and displays the live principal identity, tenancy tier, active roles, and
effective permissions.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := newFnAPI(cmd, &flags)
			if err != nil {
				return err
			}
			var me whoamiResponse
			if err := api.do(cmd.Context(), http.MethodGet, "/auth/me", nil, "", &me); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(me)
			}
			renderWhoami(cmd.OutOrStdout(), &me, showPermissions)
			return nil
		},
	}

	flags.add(cmd)
	cmd.Flags().BoolVar(&showPermissions, "permissions", false, "list every effective permission granted to the active token")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output the raw JSON response from GET /auth/me")
	return cmd
}

func renderWhoami(w io.Writer, me *whoamiResponse, showPermissions bool) {
	fmt.Fprintf(w, "Principal:    %s\n", me.PrincipalID)
	if me.Name != "" {
		fmt.Fprintf(w, "Name:         %s\n", me.Name)
	}
	if me.Email != "" {
		fmt.Fprintf(w, "Email:        %s\n", me.Email)
	}
	if me.Tier != "" {
		fmt.Fprintf(w, "Tier:         %s\n", me.Tier)
	}
	if me.ClientID != nil && *me.ClientID != "" {
		fmt.Fprintf(w, "Client:       %s\n", *me.ClientID)
	}
	if len(me.Clients) > 0 {
		clients := slices.Clone(me.Clients)
		slices.Sort(clients)
		fmt.Fprintf(w, "Clients:      %s\n", strings.Join(clients, ", "))
	}
	switch {
	case me.AllApplications:
		fmt.Fprintln(w, "Applications: * (all)")
	case len(me.Applications) > 0:
		apps := slices.Clone(me.Applications)
		slices.Sort(apps)
		fmt.Fprintf(w, "Applications: %s\n", strings.Join(apps, ", "))
	}

	roles := slices.Clone(me.Roles)
	slices.Sort(roles)
	if len(roles) == 0 {
		fmt.Fprintln(w, "Roles:        (none)")
	} else {
		fmt.Fprintf(w, "Roles (%d):    %s\n", len(roles), strings.Join(roles, ", "))
	}

	perms := slices.Clone(me.Permissions)
	slices.Sort(perms)
	if !showPermissions {
		fmt.Fprintf(w, "Permissions:  %d (pass --permissions to list)\n", len(perms))
		return
	}
	fmt.Fprintf(w, "Permissions (%d):\n", len(perms))
	for _, perm := range perms {
		fmt.Fprintf(w, "  %s\n", perm)
	}
}
