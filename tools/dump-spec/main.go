// dump-spec emits the platform's huma-generated OpenAPI spec to stdout
// without booting a database. Used by `make api-bump` to refresh
// api/openapi.lock.json and by the CI parity-spec job to diff against
// the committed lockfile.
//
// Routes are registered against nil-dep state objects — the spec
// generator inspects the Input/Output struct types, not the handlers
// themselves, so no live pool or repo is required.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	applicationapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/api"
	appupdateapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/appupdate/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appusers"
	auditapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit/api"
	authapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/oauthapi"
	clientapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/client/api"
	clientlifecycleapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle/api"
	connectionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection/api"
	corsapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/cors/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	dispatchjobapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/api"
	dispatchjobdescriptorapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/api"
	dispatchpoolapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/docsapi"
	emaildomainapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping/api"
	eventapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/event/api"
	eventtypeapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype/api"
	featureflagapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/api"
	fieldidentityapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity/api"
	functionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/api"
	functioncontrol "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/control"
	functiondomainapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/functiondomain/api"
	identityproviderapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider/api"
	ingestionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/api"
	ingestionruntimeapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/runtimeapi"
	loginattemptapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt/api"
	platformconfigapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformconfig/api"
	portalusersapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity/api"
	principalapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/api"
	processapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/process/api"
	resetapprovalapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/resetapproval/api"
	roleapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/api"
	scheduledjobapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/sdksync"
	serviceaccountapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/me"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/sdk"
	subscriptionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/api"
	usageapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/api"
	webauthnapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn/api"
)

// buildSpec registers every route on a fresh huma API and returns it.
//
// withSDK adds the SDK-facing stubs for routes that are plain chi handlers in
// the server (ingest, /api/me, OAuth/OIDC; see the RegisterSpec functions) and
// stamps each operation with its x-sdk class (see sdkclass.go). The "generator"
// profile (withSDK=false) is the spec the existing SDK code generators were
// built against: no stubs, no x-sdk.
func buildSpec(withSDK bool) (*huma.OpenAPI, error) {
	httpcompat.Init()

	r := chi.NewMux()
	api := humachi.New(r, apiroute.PlatformAPIConfig("FlowCatalyst Platform API", "dev"))

	// Register every aggregate that's been migrated to huma. Keep this
	// list in sync with WirePlatform; the parity-spec CI job dumps from
	// here, so a missing line means the route is missing from the
	// committed openapi.lock.json.
	applicationapi.Register(api, &applicationapi.State{})
	appusers.Register(api, &appusers.State{})
	auditapi.Register(api, &auditapi.State{})
	docsapi.Register(api, &docsapi.State{})
	authapi.Register(api, &authapi.State{})
	clientapi.Register(api, &clientapi.State{})
	clientlifecycleapi.Register(api, &clientlifecycleapi.State{})
	connectionapi.Register(api, &connectionapi.State{})
	corsapi.Register(api, &corsapi.State{})
	dispatch.Register(api, &dispatch.State{})
	dispatchjobapi.Register(api, &dispatchjobapi.State{})
	dispatchpoolapi.Register(api, &dispatchpoolapi.State{})
	dispatchjobdescriptorapi.Register(api, &dispatchjobdescriptorapi.State{})
	emaildomainapi.Register(api, &emaildomainapi.State{})
	eventapi.Register(api, &eventapi.State{})
	eventtypeapi.Register(api, &eventtypeapi.State{})
	featureflagapi.Register(api, &featureflagapi.State{})
	fieldidentityapi.Register(api, &fieldidentityapi.State{})
	appupdateapi.Register(api, &appupdateapi.State{})
	functionapi.Register(api, &functionapi.State{})
	functioncontrol.Register(api, &functioncontrol.State{})
	functiondomainapi.Register(api, &functiondomainapi.State{})
	identityproviderapi.Register(api, &identityproviderapi.State{})
	ingestionapi.Register(api, &ingestionapi.State{})
	ingestionruntimeapi.Register(api, &ingestionruntimeapi.State{})
	platformconfigapi.Register(api, &platformconfigapi.State{})
	portalusersapi.Register(api, &portalusersapi.State{})
	principalapi.Register(api, &principalapi.State{})
	processapi.Register(api, &processapi.State{})
	resetapprovalapi.Register(api, &resetapprovalapi.State{})
	roleapi.Register(api, &roleapi.State{})
	scheduledjobapi.Register(api, &scheduledjobapi.State{})
	serviceaccountapi.Register(api, &serviceaccountapi.State{})
	subscriptionapi.Register(api, &subscriptionapi.State{})
	webauthnapi.Register(api, &webauthnapi.State{})
	// SDK self-registration ("sync") routes and the login-attempt admin
	// routes are served by WirePlatform too; they were historically
	// omitted here, so they were missing from the committed lockfile.
	loginattemptapi.Register(api, &loginattemptapi.State{})
	sdksync.Register(api, &sdksync.State{})
	usageapi.Register(api, &usageapi.State{})
	mailapi.Register(api, &mailapi.State{})
	if withSDK {
		// Spec-only descriptions of plain chi routes that SDKs call. NOT
		// registered by WirePlatform (the real handlers are mounted there);
		// TestRegisterSpecNotWired guards that.
		sdk.RegisterSpec(api)
		me.RegisterSpec(api)
		oauthapi.RegisterSpec(api)
	}

	// Accept-and-ignore unknown request-body fields (serde-style leniency).
	// Keep in sync with WirePlatform so the lockfile matches the live spec.
	httpcompat.RelaxRequestBodies(api)
	httpcompat.RelaxRequestBodiesDeep(api, functioncontrol.TraceLogOperationID, ingestionruntimeapi.PollOperationID, ingestionruntimeapi.ReportOperationID, ingestionruntimeapi.TracesOperationID)

	// Exclude /bff/* from the published spec (handlers stay
	// mounted in the server). Keep in sync with WirePlatform.
	httpcompat.StripBFFPaths(api)

	spec := api.OpenAPI()
	if withSDK {
		if err := classifySpec(spec); err != nil {
			return nil, fmt.Errorf("classify spec: %w", err)
		}
	}
	return spec, nil
}

func main() {
	generator := flag.Bool("generator", false, "emit the spec the SDK code generators consume (no SDK stubs, no x-sdk)")
	split := flag.String("split", "", "emit only the operations classed app|admin (x-sdk), plus the schemas they reference")
	flag.Parse()

	if *split != "" && *generator {
		fmt.Fprintln(os.Stderr, "-split and -generator are mutually exclusive")
		os.Exit(2)
	}
	spec, err := buildSpec(*split != "" || !*generator)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var out []byte
	if *split != "" {
		out, err = splitSpec(spec, *split)
	} else {
		out, err = json.MarshalIndent(spec, "", "  ")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal spec:", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(out); err != nil {
		fmt.Fprintln(os.Stderr, "write spec:", err)
		os.Exit(1)
	}
	fmt.Println()
}
