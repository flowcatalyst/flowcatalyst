package seed

import (
	"encoding/json"
)

// platformEventSchemas returns the JSON-Schema map. Keys match
// event-type codes exactly. Each schema describes the data its use case
// emits (ToDataJSON): a field always sent is required, an omitempty field
// optional, a nil slice null. The DSL helpers (obj/reqStr/optStr/etc.)
// build the schemas consumed cross-language. A schema change reaches an
// existing database only through a migration (the seeder never replaces an
// attached 1.0); see 072.
func platformEventSchemas() map[string]json.RawMessage {
	m := map[string]json.RawMessage{}

	// ── platform:iam:user ───────────────────────────────────────────────
	m["platform:iam:user:created"] = obj(reqStr("principalId"), reqStr("email"))
	m["platform:iam:user:updated"] = obj(reqStr("principalId"), reqStr("name"))
	m["platform:iam:user:activated"] = obj(reqStr("principalId"))
	m["platform:iam:user:deactivated"] = obj(reqStr("principalId"))
	m["platform:iam:user:deleted"] = obj(reqStr("principalId"), reqStr("email"))
	m["platform:iam:user:roles-assigned"] = obj(
		reqStr("principalId"),
		reqStrArray("roles"),
		reqStrArray("added"),
		reqStrArray("removed"),
	)
	m["platform:iam:user:application-access-assigned"] = obj(
		reqStr("userId"),
		reqStrArray("applicationIds"),
		reqStrArray("added"),
		reqStrArray("removed"),
	)
	m["platform:iam:user:client-access-granted"] = obj(
		reqStr("principalId"), reqStr("clientId"),
	)
	m["platform:iam:user:client-access-revoked"] = obj(
		reqStr("principalId"), reqStr("clientId"),
	)
	// logged-in carries a richer payload — federatedClaims oneOf, etc.
	m["platform:iam:user:logged-in"] = mustRaw(map[string]any{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"type":    "object",
		"properties": map[string]any{
			"userId":               map[string]any{"type": "string"},
			"email":                map[string]any{"type": "string"},
			"loginMethod":          map[string]any{"type": "string", "enum": []string{"INTERNAL", "OIDC"}},
			"identityProviderCode": map[string]any{"type": []string{"string", "null"}},
			"flowcatalystClaims": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"email":        map[string]any{"type": "string"},
					"type":         map[string]any{"type": "string"},
					"roles":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"clients":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"applications": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"email", "type", "roles", "clients", "applications"},
			},
			"federatedClaims": map[string]any{
				"oneOf": []any{
					map[string]any{
						"type": "object",
						"properties": map[string]any{
							"accessToken": map[string]any{"type": "object"},
							"idToken":     map[string]any{"type": "object"},
						},
						"required": []string{"accessToken", "idToken"},
					},
					map[string]any{"type": "null"},
				},
			},
		},
		"required":             []string{"userId", "email", "loginMethod", "flowcatalystClaims"},
		"additionalProperties": true,
	})
	m["platform:iam:user:password-reset-completed"] = obj(reqStr("principalId"))

	// ── platform:iam:principals (sync — plural aggregate) ───────────────
	m["platform:iam:principals:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"),
		reqU32("updated"),
		reqU32("deactivated"),
		reqStrArray("syncedEmails"),
	)

	// ── platform:iam:serviceaccount ─────────────────────────────────────
	m["platform:iam:serviceaccount:created"] = obj(
		reqStr("serviceAccountId"), reqStr("code"), reqStr("name"),
	)
	m["platform:iam:serviceaccount:updated"] = obj(reqStr("serviceAccountId"), reqStr("name"))
	m["platform:iam:serviceaccount:deleted"] = obj(reqStr("serviceAccountId"), reqStr("code"))
	m["platform:iam:serviceaccount:roles-assigned"] = obj(
		reqStr("serviceAccountId"),
		reqStrArray("rolesAdded"),
		reqStrArray("rolesRemoved"),
	)
	m["platform:iam:serviceaccount:token-regenerated"] = obj(
		reqStr("serviceAccountId"), reqStr("code"),
	)
	m["platform:iam:serviceaccount:secret-regenerated"] = obj(
		reqStr("serviceAccountId"), reqStr("code"),
	)

	// ── platform:iam:credential-publishing ──────────────────────────────
	m["platform:iam:credential-publishing:enabled"] = obj(
		reqStr("ownerType"), reqStr("ownerId"), reqStr("basePath"),
	)
	m["platform:iam:credential-publishing:disabled"] = obj(
		reqStr("ownerType"), reqStr("ownerId"), reqStrArray("paths"),
	)

	// ── platform:admin:client ───────────────────────────────────────────
	// The data each client use case emits (client/operations ToDataJSON).
	m["platform:admin:client:created"] = obj(reqStr("clientId"), reqStr("name"), reqStr("identifier"))
	m["platform:admin:client:updated"] = obj(reqStr("clientId"), reqStr("name"))
	m["platform:admin:client:activated"] = obj(reqStr("clientId"))
	m["platform:admin:client:suspended"] = obj(reqStr("clientId"), reqStr("reason"))
	m["platform:admin:client:deactivated"] = obj(reqStr("clientId"), optStr("reason"))
	m["platform:admin:client:deleted"] = obj(reqStr("clientId"), reqStr("identifier"))
	m["platform:admin:client:note-added"] = obj(reqStr("clientId"), reqStr("category"), reqStr("text"))
	// A client's offboarding (docs/client-lifecycle-spec.md section 5.3):
	// ids and dates only.
	m["platform:admin:client:offboarding-announced"] = obj(reqStr("clientId"),
		reqObjArray("offboardings", reqStr("offboardingId"), reqStr("applicationId"), reqDateTime("offboardDate")))
	for _, t := range []string{"cancelled", "claimed", "reported"} {
		m["platform:admin:client:offboarding-"+t] = obj(reqStr("clientId"), reqStr("offboardingId"), reqStr("applicationId"))
	}

	// ── platform:lifecycle:client ───────────────────────────────────────
	// The announcement names the client's id and nothing else.
	m["platform:lifecycle:client:changed"] = obj(reqStr("clientId"))

	// ── platform:iam:client ─────────────────────────────────────────────
	// Each list is null when empty.
	m["platform:iam:client:applications-updated"] = obj(
		reqStr("clientId"), reqNullableStrArray("enabledApplicationIds"),
		reqNullableStrArray("enabledAdded"), reqNullableStrArray("disabledRemoved"),
	)

	// ── platform:iam:application ────────────────────────────────────────
	m["platform:iam:application:created"] = obj(
		reqStr("applicationId"), reqStr("code"), reqStr("name"),
	)
	// type is the application's type after the update, previousType the one
	// before, sent only when the update changed it (migration 126).
	m["platform:iam:application:updated"] = obj(reqStr("applicationId"), reqStr("name"), optStr("type"), optStr("previousType"))
	m["platform:iam:application:activated"] = obj(reqStr("applicationId"))
	m["platform:iam:application:deactivated"] = obj(reqStr("applicationId"))
	m["platform:iam:application:deleted"] = obj(reqStr("applicationId"), reqStr("code"),
		reqU32("platformConfigPropertiesDeleted"), reqU32("platformConfigGrantsDeleted"))
	m["platform:iam:application:service-account-provisioned"] = obj(
		reqStr("applicationId"), reqStr("applicationCode"),
		reqStr("serviceAccountId"), reqStr("serviceAccountCode"),
	)
	m["platform:iam:application:enabled-for-client"] = obj(
		reqStr("applicationId"), reqStr("clientId"), reqStr("configId"),
	)
	m["platform:iam:application:disabled-for-client"] = obj(
		reqStr("applicationId"), reqStr("clientId"), reqStr("configId"),
	)

	// ── platform:admin:cors ─────────────────────────────────────────────
	m["platform:admin:cors:origin-added"] = obj(reqStr("originId"), reqStr("origin"))
	m["platform:admin:cors:origin-deleted"] = obj(reqStr("originId"), reqStr("origin"))

	// ── platform:admin:eventtype ────────────────────────────────────────
	m["platform:admin:eventtype:created"] = obj(
		reqStr("eventTypeId"), reqStr("code"), reqStr("name"), optStr("description"),
		reqStr("application"), reqStr("subdomain"), reqStr("aggregate"),
		reqStr("eventName"), optStr("clientId"),
	)
	m["platform:admin:eventtype:updated"] = obj(
		reqStr("eventTypeId"), reqStr("name"), optStr("description"),
	)
	m["platform:admin:eventtype:archived"] = obj(reqStr("eventTypeId"), reqStr("code"))
	m["platform:admin:eventtype:deleted"] = obj(reqStr("eventTypeId"), reqStr("code"))
	m["platform:admin:eventtype:schema-added"] = obj(reqStr("eventTypeId"), reqStr("specVersion"))
	m["platform:admin:eventtype:schema-finalised"] = obj(
		reqStr("eventTypeId"), reqStr("specVersion"), optStr("deprecatedVersion"),
	)
	m["platform:admin:eventtype:schema-deprecated"] = obj(reqStr("eventTypeId"), reqStr("specVersion"))
	m["platform:admin:eventtypes:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedCodes"),
	)
	m["platform:usage:quota:set"] = obj(
		reqStr("quotaId"), reqStr("clientId"), reqStr("meterCode"),
		reqNullableCount("perHour"), reqNullableCount("perDay"), reqNullableCount("perMonth"),
	)
	m["platform:usage:quota:removed"] = obj(reqStr("quotaId"), reqStr("clientId"), reqStr("meterCode"))
	m["platform:usage:statement:closed"] = obj(
		reqStr("statementId"), reqStr("clientId"), reqStr("clientIdentifier"), reqStr("period"),
		prop{name: "closedAt", schema: map[string]any{"type": "string", "format": "date-time"}, required: true},
		reqU32("lines"),
	)
	m["platform:usage:adjustment:recorded"] = obj(
		reqStr("adjustmentId"), reqStr("clientId"), reqStr("meterCode"),
		prop{name: "quantity", schema: map[string]any{"type": "integer"}, required: true},
		reqStr("period"), prop{name: "forPeriod", schema: map[string]any{"type": []string{"string", "null"}}, required: true},
	)

	// ── platform:usage (docs/metering-spec.md) ──────────────────────────
	m["platform:usage:meters:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("retired"),
		reqStrArray("syncedCodes"),
	)

	// ── platform:mail (docs/mail-spec.md) ───────────────────────────────
	m["platform:mail:types:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"),
		reqStrArray("syncedCodes"),
	)
	m["platform:mail:type:updated"] = obj(
		reqStr("typeId"), reqStr("code"), reqBool("essential"), reqNullableSeconds("repeatWindowSeconds"),
	)
	// The outcomes an application receives (addressed to it; the framework's member names, its
	// contract section 15). reference and clientCode are left out when the mail has none.
	delivery := func(extra ...prop) json.RawMessage {
		return obj(append([]prop{
			reqStr("messageId"), reqStr("type"), optStr("reference"), optStr("clientCode"), reqStr("recipient"),
		}, extra...)...)
	}
	m["platform:mail:delivery:sent"] = delivery()
	m["platform:mail:delivery:delivered"] = delivery()
	m["platform:mail:delivery:bounced"] = delivery(reqBool("permanent"))
	m["platform:mail:delivery:complained"] = delivery()
	m["platform:mail:delivery:dropped"] = delivery(reqEnum("reason",
		"REPEAT", "SUPPRESSED", "RECIPIENT_LIMITED", "LIMITED", "SANDBOXED", "EXPIRED"))
	m["platform:mail:type:paused"] = obj(reqStr("type"), optStr("clientCode"))
	m["platform:mail:type:resumed"] = obj(reqStr("type"), optStr("clientCode"))
	// The operator's acts (not addressed: no application receives them).
	m["platform:mail:limit:set"] = obj(
		reqStr("limitId"), reqEnum("level", "CLIENT", "APPLICATION", "SUBDOMAIN", "TYPE"),
		optStr("clientId"), optStr("applicationCode"), optStr("subdomain"), optStr("typeCode"),
		reqNullableCount("perHour"), reqNullableCount("perDay"), reqNullableCount("perMonth"),
		reqEnum("action", "DROP", "HOLD"),
	)
	m["platform:mail:limit:removed"] = obj(reqStr("limitId"), reqEnum("level", "CLIENT", "APPLICATION", "SUBDOMAIN", "TYPE"))
	m["platform:mail:application:paused"] = obj(reqStr("pauseId"), reqStr("applicationCode"), optStr("clientId"))
	m["platform:mail:application:resumed"] = obj(reqStr("pauseId"), reqStr("applicationCode"), optStr("clientId"))
	m["platform:mail:suppression:removed"] = obj(reqStr("suppressionId"), optStr("clientId"), reqEnum("reason", "BOUNCE", "COMPLAINT"))
	for _, ev := range []string{"created", "checked", "verified", "removed"} {
		m["platform:mail:domain:"+ev] = obj(reqStr("domainId"), reqStr("domain"), optStr("clientId"),
			optEnum("status", "PENDING", "VERIFIED"))
	}
	m["platform:mail:sender:set"] = obj(
		reqStr("senderId"), reqStr("applicationCode"), optStr("clientId"), reqStr("code"), reqStr("address"),
	)
	m["platform:mail:sender:removed"] = obj(reqStr("senderId"), reqStr("applicationCode"), optStr("clientId"), reqStr("code"))
	m["platform:mail:settings:updated"] = obj(
		reqStr("applicationCode"), reqBool("ingestPaused"),
		reqNullableCount("ingestRate"), reqNullableCount("ingestBurst"),
		reqNullableCount("recipientPerHour"), reqNullableCount("recipientPerDay"),
	)

	// ── protected resources (docs/mcp-auth-spec.md section 2) ───────────
	m["platform:admin:oauth-resource:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedUris"),
	)

	// ── platform:admin:connection ───────────────────────────────────────
	m["platform:admin:connection:created"] = obj(
		reqStr("connectionId"), reqStr("code"), reqStr("name"),
	)
	m["platform:admin:connection:updated"] = obj(reqStr("connectionId"), reqStr("name"))
	m["platform:admin:connection:deleted"] = obj(reqStr("connectionId"), reqStr("code"))
	for _, ev := range []string{"paused", "activated", "disabled", "enabled"} {
		m["platform:admin:connection:"+ev] = obj(reqStr("connectionId"))
	}
	m["platform:admin:connection:synced"] = obj(
		reqStr("applicationCode"), optStr("clientId"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedCodes"),
	)

	// ── platform:admin:dispatch-pool ────────────────────────────────────
	m["platform:admin:dispatch-pool:created"] = obj(reqStr("poolId"), reqStr("code"), reqStr("name"))
	m["platform:admin:dispatch-pool:updated"] = obj(reqStr("poolId"), reqStr("name"))
	m["platform:admin:dispatch-pool:archived"] = obj(reqStr("poolId"), reqStr("code"))
	m["platform:admin:dispatch-pool:deleted"] = obj(reqStr("poolId"), reqStr("code"))
	m["platform:admin:dispatch-pools:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedCodes"),
	)

	// ── platform:admin:dispatch-job-descriptor ──────────────────────────
	m["platform:admin:dispatch-job-descriptor:created"] = obj(reqStr("descriptorId"), reqStr("code"), reqStr("name"))
	m["platform:admin:dispatch-job-descriptor:updated"] = obj(reqStr("descriptorId"), reqStr("code"), reqStr("name"))
	m["platform:admin:dispatch-job-descriptor:deleted"] = obj(reqStr("descriptorId"), reqStr("code"))

	// ── platform:admin:searchable-key ───────────────────────────────────
	m["platform:admin:searchable-key:declared"] = obj(reqStr("applicationCode"), reqStr("key"))
	m["platform:admin:searchable-key:removed"] = obj(reqStr("applicationCode"), reqStr("key"))
	m["platform:admin:searchable-key:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("removed"), reqU32("unchanged"),
	)

	// ── platform:admin:subscription ─────────────────────────────────────
	m["platform:admin:subscription:created"] = obj(
		reqStr("subscriptionId"), reqStr("code"), reqStr("name"),
	)
	m["platform:admin:subscription:updated"] = obj(reqStr("subscriptionId"), reqStr("name"))
	m["platform:admin:subscription:paused"] = obj(reqStr("subscriptionId"))
	m["platform:admin:subscription:resumed"] = obj(reqStr("subscriptionId"))
	m["platform:admin:subscription:disabled"] = obj(reqStr("subscriptionId"))
	m["platform:admin:subscription:enabled"] = obj(reqStr("subscriptionId"))
	m["platform:admin:subscription:deleted"] = obj(reqStr("subscriptionId"), reqStr("code"))
	m["platform:admin:subscription:replay-requested"] = obj(
		reqStr("subscriptionId"), reqStr("replayId"), reqDateTime("from"),
	)
	m["platform:admin:subscription:replay-cancelled"] = obj(reqStr("subscriptionId"), reqStr("replayId"))
	m["platform:admin:subscription:synced"] = obj(
		reqStr("applicationCode"), optStr("clientId"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedCodes"),
	)

	// ── platform:iam:user (developer credentials) ───────────────────────
	m["platform:iam:user:developer-credential-set"] = obj(reqStr("userId"))
	m["platform:iam:user:developer-credential-revoked"] = obj(reqStr("userId"))

	// ── platform:iam:serviceaccount ─────────────────────────────────────
	m["platform:iam:serviceaccount:deactivated"] = obj(reqStr("serviceAccountId"))

	// ── platform:admin:dispatch-pool ────────────────────────────────────
	m["platform:admin:dispatch-pool:suspended"] = obj(reqStr("poolId"), reqStr("code"))
	m["platform:admin:dispatch-pool:activated"] = obj(reqStr("poolId"), reqStr("code"))

	// ── platform:admin:anchor-domain ────────────────────────────────────
	m["platform:admin:anchor-domain:created"] = obj(reqStr("anchorDomainId"), reqStr("domain"))
	m["platform:admin:anchor-domain:updated"] = obj(reqStr("anchorDomainId"), reqStr("domain"))
	m["platform:admin:anchor-domain:deleted"] = obj(reqStr("anchorDomainId"), reqStr("domain"))

	// ── platform:admin:auth-config ──────────────────────────────────────
	m["platform:admin:auth-config:created"] = obj(reqStr("authConfigId"), reqStr("emailDomain"))
	m["platform:admin:auth-config:updated"] = obj(reqStr("authConfigId"), reqStr("emailDomain"))
	m["platform:admin:auth-config:deleted"] = obj(reqStr("authConfigId"), reqStr("emailDomain"))

	// ── platform:admin:oauth-client ─────────────────────────────────────
	m["platform:admin:oauth-client:created"] = obj(
		reqStr("oauthClientId"), reqStr("clientId"), reqStr("clientName"),
	)
	m["platform:admin:oauth-client:updated"] = obj(reqStr("oauthClientId"), reqStr("clientName"))
	m["platform:admin:oauth-client:activated"] = obj(reqStr("oauthClientId"))
	m["platform:admin:oauth-client:deactivated"] = obj(reqStr("oauthClientId"))
	m["platform:admin:oauth-client:deleted"] = obj(reqStr("oauthClientId"), reqStr("clientId"))
	m["platform:admin:oauth-client:secret-rotated"] = obj(
		reqStr("oauthClientId"), optDateTime("previousSecretExpiresAt"),
	)
	m["platform:admin:oauth-client:previous-secret-revoked"] = obj(reqStr("oauthClientId"))

	// ── platform:admin:identity-provider ────────────────────────────────
	m["platform:admin:identity-provider:created"] = obj(reqStr("identityProviderId"), reqStr("code"))
	m["platform:admin:identity-provider:updated"] = obj(reqStr("identityProviderId"), reqStr("code"))
	m["platform:admin:identity-provider:deleted"] = obj(reqStr("identityProviderId"), reqStr("code"))
	m["platform:admin:identity-provider:certificate-generated"] = obj(
		reqStr("identityProviderId"), reqStr("code"), reqStr("certificateId"),
		reqEnum("status", "ACTIVE", "NEXT"), reqStr("thumbprintSha1"), reqStr("notAfter"))
	m["platform:admin:identity-provider:certificate-promoted"] = obj(
		reqStr("identityProviderId"), reqStr("code"), reqStr("certificateId"), optStr("retiredCertificateId"))
	m["platform:admin:identity-provider:certificate-discarded"] = obj(
		reqStr("identityProviderId"), reqStr("code"), reqStr("certificateId"))

	// ── platform:admin:email-domain-mapping ─────────────────────────────
	m["platform:admin:email-domain-mapping:created"] = obj(reqStr("mappingId"), reqStr("emailDomain"))
	m["platform:admin:email-domain-mapping:updated"] = obj(reqStr("mappingId"), reqStr("emailDomain"))
	m["platform:admin:email-domain-mapping:provider-changed"] = obj(
		reqStr("mappingId"), reqStr("emailDomain"),
		reqStr("fromIdentityProviderId"), reqStr("toIdentityProviderId"),
	)
	m["platform:admin:email-domain-mapping:deleted"] = obj(reqStr("mappingId"), reqStr("emailDomain"))

	// ── platform:admin:idp-role-mapping ─────────────────────────────────
	m["platform:admin:idp-role-mapping:created"] = obj(
		reqStr("mappingId"), reqStr("idpType"), reqStr("idpRoleName"), reqStr("platformRoleName"),
	)
	m["platform:admin:idp-role-mapping:deleted"] = obj(reqStr("mappingId"), reqStr("idpRoleName"))

	// ── platform:admin:role ─────────────────────────────────────────────
	m["platform:admin:role:created"] = obj(reqStr("roleId"), reqStr("name"))
	m["platform:admin:role:updated"] = obj(reqStr("roleId"), reqStr("name"))
	m["platform:admin:role:deleted"] = obj(reqStr("roleId"), reqStr("name"))
	m["platform:admin:role:permission-granted"] = obj(
		reqStr("roleId"), reqStr("roleName"), reqStr("permission"),
	)
	m["platform:admin:role:permission-revoked"] = obj(
		reqStr("roleId"), reqStr("roleName"), reqStr("permission"),
	)
	// The application-scoped sync sets applicationCode and syncedCodes; the
	// platform-catalogue sync leaves both out.
	m["platform:admin:roles:synced"] = obj(
		reqU32("created"), reqU32("updated"), reqU32("removed"), reqU32("total"),
		optStr("applicationCode"), optStrArray("syncedCodes"),
	)

	// ── platform:admin:passkey ──────────────────────────────────────────
	m["platform:admin:passkey:registered"] = obj(reqStr("credentialId"), reqStr("userId"), optStr("name"))
	m["platform:admin:passkey:authenticated"] = obj(reqStr("credentialId"), reqStr("userId"))
	m["platform:admin:passkey:revoked"] = obj(reqStr("credentialId"), reqStr("userId"))

	// ── platform:admin:platform-config ──────────────────────────────────
	m["platform:admin:platform-config:property-set"] = obj(
		reqStr("configId"), reqStr("applicationCode"), reqStr("section"), reqStr("property"),
	)
	m["platform:admin:platform-config:property-deleted"] = obj(
		reqStr("configId"), reqStr("applicationCode"), reqStr("section"), reqStr("property"), optStr("clientId"),
	)
	m["platform:admin:platform-config:access-granted"] = obj(
		reqStr("accessId"), reqStr("applicationCode"), reqStr("roleCode"), reqBool("canWrite"),
	)
	m["platform:admin:platform-config:access-revoked"] = obj(
		reqStr("accessId"), reqStr("applicationCode"), reqStr("roleCode"),
	)

	// ── platform:admin:feature-flag ─────────────────────────────────────
	m["platform:admin:feature-flag:synced"] = obj(
		reqStr("applicationId"), reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("orphaned"),
		reqStrArray("syncedKeys"),
	)
	m["platform:admin:feature-flag:updated"] = obj(
		reqStr("flagId"), reqStr("applicationId"), reqStr("applicationCode"),
		reqStr("key"), reqBool("killed"), reqU32("version"),
	)
	m["platform:admin:feature-flag:killed"] = obj(
		reqStr("flagId"), reqStr("applicationId"), reqStr("applicationCode"),
		reqStr("key"), reqU32("version"),
	)
	m["platform:admin:feature-flag:client-override-set"] = obj(
		reqStr("overrideId"), reqStr("flagId"), reqStr("applicationId"), reqStr("applicationCode"),
		reqStr("key"), reqStr("clientId"), reqBool("locked"), optStr("onBehalfOf"),
	)
	m["platform:admin:feature-flag:client-override-deleted"] = obj(
		reqStr("overrideId"), reqStr("flagId"), reqStr("applicationId"), reqStr("applicationCode"),
		reqStr("key"), reqStr("clientId"), optStr("onBehalfOf"),
	)
	m["platform:admin:feature-flag:deleted"] = obj(
		reqStr("flagId"), reqStr("applicationId"), reqStr("applicationCode"), reqStr("key"),
	)

	// ── platform:admin:process ──────────────────────────────────────────
	m["platform:admin:process:created"] = obj(reqStr("processId"), reqStr("code"), reqStr("name"))
	m["platform:admin:process:updated"] = obj(reqStr("processId"), reqStr("name"))
	m["platform:admin:process:archived"] = obj(reqStr("processId"), reqStr("code"))
	m["platform:admin:process:deleted"] = obj(reqStr("processId"), reqStr("code"))
	m["platform:admin:processes:synced"] = obj(
		reqStr("applicationCode"),
		reqU32("created"), reqU32("updated"), reqU32("deleted"),
		reqStrArray("syncedCodes"),
	)

	// ── platform:admin:scheduled-job ────────────────────────────────────
	for _, ev := range []string{"created", "updated", "paused", "resumed", "archived", "deleted"} {
		m["platform:admin:scheduled-job:"+ev] = obj(reqStr("scheduledJobId"), reqStr("code"))
	}
	m["platform:admin:scheduled-job:fired-manually"] = obj(
		reqStr("scheduledJobId"), reqStr("code"), reqStr("instanceId"),
	)
	// Each list holds scheduled-job ids; an empty one is null.
	m["platform:admin:scheduledjobs:synced"] = obj(
		reqStr("applicationCode"),
		reqNullableStrArray("created"), reqNullableStrArray("updated"), reqNullableStrArray("archived"),
	)

	// ── platform:ingestion:ingestion ────────────────────────────────────
	m["platform:ingestion:ingestion:created"] = obj(
		reqStr("ingestionId"), reqStr("applicationId"), reqStr("clientId"), reqStr("code"), reqU32("version"),
	)
	m["platform:ingestion:ingestion:updated"] = obj(reqStr("ingestionId"), reqStr("code"), reqU32("version"))
	m["platform:ingestion:ingestion:deleted"] = obj(reqStr("ingestionId"), reqStr("code"))
	m["platform:ingestion:ingestion:paused"] = obj(reqStr("ingestionId"), reqStr("code"))
	m["platform:ingestion:ingestion:resumed"] = obj(reqStr("ingestionId"), reqStr("code"))
	m["platform:ingestion:ingestion:version-saved"] = obj(
		reqStr("ingestionId"), reqStr("code"), reqU32("version"), reqBool("live"),
	)
	m["platform:ingestion:ingestion:version-live"] = obj(reqStr("ingestionId"), reqStr("code"), reqU32("version"))
	m["platform:ingestion:ingestion:managed"] = obj(reqStr("ingestionId"), reqStr("code"), optStr("managedBy"))
	m["platform:ingestion:ingestion:failure-dismissed"] = obj(
		reqStr("ingestionId"), reqStr("code"), reqStr("failureId"), reqStr("category"),
	)
	// The entry's value is not in the event (it is in no audit row either): the
	// names of its settings and the ingestions it was checked against are.
	// secretsSet: the names of the secrets the same write set, never their
	// values; null when it set none (migration 126).
	m["platform:ingestion:ingestion:config-set"] = obj(
		reqStr("ingestionId"), reqStr("code"), reqStr("key"), reqStrArray("settings"),
		optNullableStrArray("secretsSet"), reqStrArray("ingestions"),
	)
	m["platform:ingestion:ingestion:config-deleted"] = obj(
		reqStr("ingestionId"), reqStr("code"), reqStr("key"), reqStrArray("ingestions"),
	)
	m["platform:ingestion:set:applied"] = obj(
		reqStr("setId"), reqStr("name"), reqStr("applyId"), optStr("goingBackTo"),
		reqU32("created"), reqU32("changed"), reqU32("adopted"), reqU32("removed"),
	)
	m["platform:ingestion:set:released"] = obj(reqStr("setId"), reqStr("name"), reqU32("released"))
	// Ingestion traces (docs/ingestion-trace-design.md decision 9).
	m["platform:ingestion:trace:enabled"] = obj(
		reqStr("ingestionId"), reqStr("code"), reqStr("windowId"), reqU32("windowSecs"), reqU32("sampleEverySecs"), optDateTime("hardStop"),
	)
	m["platform:ingestion:trace:disabled"] = obj(reqStr("ingestionId"), reqStr("code"), reqStr("windowId"))

	// ── platform:function (shared with Java and Rust), platform:admin:function* (Go-only)
	// The shared codes carry Java's and Rust's schemas, except that
	// function:created has no runtime (a Go function has none; Go's runtime
	// is per version). The signer pair is never sent (Go does not sign).
	m["platform:function:function:created"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("applicationId"), optStr("clientId"),
	)
	m["platform:function:function:updated"] = obj(
		reqStr("functionId"), reqStr("address"), optStr("description"), reqStr("status"),
	)
	// App updates (docs/app-updates-design.md section 10): every event names
	// its branch.
	appUpdate := func(extra ...prop) json.RawMessage {
		base := []prop{
			reqStr("updateId"), reqStr("applicationId"), reqStr("applicationCode"), reqStr("appKey"),
			reqEnum("platform", "android", "ios"), reqStr("runtimeVersion"), reqStr("channel"),
		}
		return obj(append(base, extra...)...)
	}
	m["platform:app-update:update:published"] = appUpdate(
		reqStr("manifestId"), reqStr("createdAt"), reqU32("rolloutPercent"), reqStr("launchAssetSha256"),
		reqU32("assetCount"), optStr("message"), optStr("sourceCommit"),
	)
	m["platform:app-update:update:rollout-changed"] = appUpdate(reqU32("previousPercent"), reqU32("rolloutPercent"))
	m["platform:app-update:update:republished"] = appUpdate(
		reqStr("republishedFrom"), reqStr("manifestId"), reqStr("createdAt"), reqEnum("reason", "ROLLBACK", "REPUBLISH"),
		optStr("message"),
	)
	m["platform:app-update:update:rolled-back-to-embedded"] = appUpdate(reqStr("commitTime"), optStr("message"))
	// App binaries and install links (section 14). A link's events never carry its token.
	m["platform:app-update:binary:published"] = obj(
		reqStr("binaryId"), reqStr("applicationId"), reqStr("applicationCode"), reqStr("appKey"),
		reqEnum("platform", "android", "ios"), reqStr("channel"), reqStr("variant"), reqStr("sha256"),
		reqU32("sizeBytes"), reqStr("packageName"), reqU32("versionCode"), optStr("versionName"),
		optStr("runtimeVersion"), reqStr("signingCertificateSha256"), optStr("message"), optStr("sourceCommit"),
	)
	installLink := obj(
		reqStr("linkId"), reqStr("applicationId"), reqStr("applicationCode"), reqStr("appKey"),
		reqStr("channel"), reqU32("generation"),
	)
	m["platform:app-update:install-link:created"] = installLink
	m["platform:app-update:install-link:replaced"] = installLink
	m["platform:app-update:install-link:removed"] = installLink
	m["platform:function:function:deleted"] = obj(reqStr("functionId"), reqStr("address"))
	m["platform:function:version:published"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("versionId"), reqU32("version"),
		reqStr("digest"), reqStr("pool"), optStr("signerIssuer"), optStr("signerSubject"),
	)
	m["platform:function:version:retired"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("versionId"), reqU32("version"),
	)
	m["platform:function:version:pruned"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("versionId"), reqU32("version"), reqStr("digest"),
	)
	// previousVersionId is absent when the alias is new.
	m["platform:function:alias:changed"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("alias"), reqStr("versionId"),
		reqU32("version"), optStr("previousVersionId"),
	)
	m["platform:function:alias:removed"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("alias"), reqStr("versionId"), reqU32("version"),
	)
	// Keys only, never values.
	m["platform:function:config:updated"] = obj(reqStr("functionId"), reqStr("address"), reqStrArray("keys"))
	m["platform:function:secret:set"] = obj(reqStr("functionId"), reqStr("address"), reqStr("key"))
	m["platform:function:secret:deleted"] = obj(reqStr("functionId"), reqStr("address"), reqStr("key"))
	m["platform:function:trace:enabled"] = obj(
		reqStr("functionId"), reqStr("address"), reqStr("context"), optDateTime("enabledUntil"), reqBool("indefinite"), reqU32("sampleRate"),
	)
	m["platform:function:trace:disabled"] = obj(reqStr("functionId"), reqStr("address"), reqStr("context"))
	// owner is "platform" or the owning client's id.
	m["platform:function:domain:claimed"] = obj(reqStr("domainId"), reqStr("hostname"), reqStr("owner"))
	m["platform:function:domain:released"] = obj(reqStr("domainId"), reqStr("hostname"), reqStr("owner"))
	// number is the version now live, 0 when live was removed.
	m["platform:admin:function:promoted"] = obj(
		reqStr("functionId"), reqStr("address"), reqU32("number"), reqStr("dispatchPoolCode"),
		reqU32("subscriptionsCreated"), reqU32("subscriptionsUpdated"), reqU32("subscriptionsDeleted"),
		reqU32("schedulesCreated"), reqU32("schedulesUpdated"), reqU32("schedulesDeleted"),
	)
	// DB settings only (kind is "DB"); CONFIG and SECRET emit the shared codes.
	m["platform:admin:function-setting:set"] = obj(reqStr("functionId"), reqStr("kind"), reqStr("key"))
	m["platform:admin:function-setting:deleted"] = obj(reqStr("functionId"), reqStr("kind"), reqStr("key"))
	m["platform:admin:function-route:set"] = obj(
		reqStr("functionId"), reqStr("routeId"), reqStr("hostname"), reqStr("pathPrefix"),
	)
	m["platform:admin:function-route:deleted"] = obj(
		reqStr("functionId"), reqStr("routeId"), reqStr("hostname"), reqStr("pathPrefix"),
	)
	m["platform:admin:function-schedule:wired"] = obj(
		reqStr("functionId"), reqStr("scheduledJobId"), reqStr("code"),
		reqEnum("action", "created", "updated", "deleted"),
	)

	// ── platform:messaging:dispatch-job ─────────────────────────────────
	m["platform:messaging:dispatch-job:cancelled"] = obj(reqStr("dispatchJobId"))
	m["platform:messaging:dispatch-job:completed"] = obj(reqStr("dispatchJobId"))
	// previousPayloadId and payloadId: the msg_payloads rows before and after
	// the edit, each left out when the payload is (or becomes) the job's
	// payload column (migration 124).
	m["platform:messaging:dispatch-job:payload-edited"] = obj(
		reqStr("dispatchJobId"), reqStr("status"),
		reqU32("previousSize"), reqStr("previousSha256"),
		reqU32("size"), reqStr("sha256"),
		reqStr("contentType"), reqStr("previousContentType"),
		optStr("previousPayloadId"), optStr("payloadId"),
	)
	m["platform:messaging:dispatch-jobs:resent"] = obj(reqStrArray("ids"))
	m["platform:messaging:dispatch-jobs:cancelled"] = obj(reqStrArray("ids"))

	// ── platform:developer:application-openapi ──────────────────────────
	m["platform:developer:application-openapi:synced"] = obj(
		reqStr("applicationId"), reqStr("applicationCode"), reqStr("specId"),
		reqStr("version"), reqStr("specHash"), optStr("archivedPriorVersion"),
		reqBool("hasBreaking"), reqBool("unchanged"),
	)

	// ── platform:iam:field-* (field-worker identity plane) ──────────────
	worker := func(extra ...prop) json.RawMessage {
		return obj(append([]prop{reqStr("workerId"), reqStr("clientId"), reqStr("workerCode")}, extra...)...)
	}
	m["platform:iam:field-worker:created"] = worker(reqStr("name"), optStrArray("applicationIds"), reqBool("isTest"), reqBool("isShared"))
	m["platform:iam:field-worker:ensured"] = worker(optStrArray("applicationIds"), reqBool("isTest"), reqBool("isShared"))
	m["platform:iam:field-worker:updated"] = worker(reqStr("name"), reqBool("isTest"), reqBool("canImpersonate"), reqBool("isShared"))
	m["platform:iam:field-worker:deleted"] = worker()
	m["platform:iam:field-worker:suspended"] = worker()
	m["platform:iam:field-worker:activated"] = worker()
	m["platform:iam:field-worker:pin-reset"] = worker(reqBool("pinChangeRequired"))
	m["platform:iam:field-worker:pin-changed"] = worker(optStr("familyId"))
	m["platform:iam:field-worker:unlocked"] = worker()
	m["platform:iam:field-worker:app-granted"] = worker(reqStr("applicationId"), reqStr("applicationCode"))
	m["platform:iam:field-worker:app-revoked"] = worker(reqStr("applicationId"), reqStr("applicationCode"))
	m["platform:iam:field-worker:linked"] = worker(reqStr("principalId"))
	m["platform:iam:field-worker:unlinked"] = worker(reqStr("principalId"))
	m["platform:iam:field-worker:badge-issued"] = worker(reqStr("badgeId"), reqStrArray("revokedBadgeIds"))
	m["platform:iam:field-worker:badge-revoked"] = worker(reqStr("badgeId"))
	m["platform:iam:field-worker:impersonated"] = worker(
		reqStr("appCode"), reqEnum("actorType", "FIELD_WORKER", "PRINCIPAL"), reqStr("actorId"),
		reqEnum("method", "ACT_AS", "SIGN_IN_CODE"), optStr("deviceId"), reqStr("sessionId"),
	)
	m["platform:iam:field-worker:sign-in-code-created"] = worker(
		reqStr("appCode"), reqStr("createdBy"), reqStr("expiresAt"),
	)
	m["platform:iam:field-worker:photo-set"] = worker(
		reqStr("version"), reqEnum("source", "jpeg", "png", "webp"),
		reqEnum("setByType", "ADMIN", "SERVICE_ACCOUNT", "WORKER"),
	)
	m["platform:iam:field-worker:photo-removed"] = worker(
		reqEnum("removedByType", "ADMIN", "SERVICE_ACCOUNT", "WORKER"),
	)
	device := func(extra ...prop) json.RawMessage {
		return obj(append([]prop{reqStr("deviceId"), reqStr("clientId"), reqStr("mode")}, extra...)...)
	}
	m["platform:iam:field-device:enrolment-code-created"] = obj(
		reqStr("codeId"), reqStr("clientId"), reqStr("mode"), reqStrArray("applicationIds"),
		optStr("assignedWorkerId"), reqStr("expiresAt"),
	)
	m["platform:iam:field-device:enrolled"] = device(reqStrArray("applicationIds"))
	m["platform:iam:field-device:suspended"] = device()
	m["platform:iam:field-device:activated"] = device()
	m["platform:iam:field-device:revoked"] = device()
	m["platform:iam:field-device:throttled"] = obj(
		reqEnum("scope", "DEVICE", "CLIENT", "IP"), reqStr("clientId"), optStr("deviceId"), optStr("ipAddress"),
	)
	m["platform:iam:field-session:revoked"] = obj(
		reqStr("clientId"), reqStr("reason"), reqU32("count"),
		optStr("workerId"), optStr("deviceId"), optStr("familyId"), optStr("applicationId"),
	)
	m["platform:iam:field-policy:updated"] = obj(
		reqStr("clientId"), reqBool("requireEnrolledDevice"), reqU32("unenrolledIdleSecs"),
		reqBool("badgeOnlyLogin"), reqU32("impersonationMaxSecs"),
		reqU32("workerCodeDigits"), reqBool("photosEnabled"), reqBool("workerMaySetOwnPhoto"),
		reqBool("unlockKeysEnabled"), reqEnum("unlockKeyAttestation", "NONE", "REQUIRED"), reqU32("pinReauthDays"),
	)
	m["platform:iam:field-policy:photos-deleted"] = obj(reqStr("clientId"), reqU32("removed"))
	// docs/field-policy-application-overrides.md section 6: an application's
	// override after the change (the members it sets), which members the
	// change set and which it cleared; and the client's locks.
	overrideValues := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"unlockKeysEnabled": map[string]any{"type": "boolean"}, "requireEnrolledDevice": map[string]any{"type": "boolean"},
		"badgeOnlyLogin": map[string]any{"type": "boolean"}, "photosEnabled": map[string]any{"type": "boolean"},
		"sharedIdleSecs": map[string]any{"type": "integer"}, "personalIdleSecs": map[string]any{"type": "integer"},
		"shiftMaxSecs": map[string]any{"type": "integer"}, "unenrolledIdleSecs": map[string]any{"type": "integer"},
	}}
	m["platform:iam:field-policy:application-overridden"] = obj(
		reqStr("clientId"), reqStr("applicationId"), reqStr("appCode"),
		prop{name: "overrides", schema: overrideValues, required: true},
		reqStrArray("set"), reqStrArray("cleared"),
	)
	m["platform:iam:field-policy:locks-changed"] = obj(reqStr("clientId"), reqStrArray("lockedMembers"))
	m["platform:iam:field-policy:shared-workers-enabled"] = obj(
		reqStr("clientId"), reqStr("applicationId"), reqStr("appCode"),
		reqStr("decisionRef"), optStr("reason"),
	)
	m["platform:iam:field-policy:shared-workers-disabled"] = obj(
		reqStr("clientId"), reqStr("applicationId"), reqStr("appCode"), reqU32("revokedSessions"),
	)
	m["platform:iam:field-unlock-key:registered"] = obj(
		reqStr("unlockKeyId"), reqStr("workerId"), reqStr("clientId"), reqStr("workerCode"), reqStr("deviceId"),
		optStr("replacedUnlockKeyId"), reqEnum("attestationVerdict", "NONE", "MALFORMED", "UNTRUSTED", "TRUSTED"),
		optEnum("securityLevel", "STRONGBOX", "TEE", "SOFTWARE"),
	)
	m["platform:iam:field-unlock-key:revoked"] = obj(
		reqStr("clientId"), reqEnum("reason", "REPLACED", "PIN_CHANGED", "PIN_RESET", "WORKER_SUSPENDED",
			"WORKER_LOCKED", "DEVICE_REVOKED", "POLICY_DISABLED", "POLICY_CHANGED", "ADMIN", "DEVICE", "ATTESTATION_REVOKED"),
		reqU32("count"), optStr("unlockKeyId"), optStr("workerId"), optStr("deviceId"),
	)

	// ── platform:portal ─────────────────────────────────────────────────
	for _, ev := range []string{"created", "updated", "deleted"} {
		m["platform:portal:app:"+ev] = obj(
			reqStr("portalAppId"), reqStr("clientId"), reqStr("code"), reqStr("name"),
		)
	}
	m["platform:portal:identity:ensured"] = obj(
		reqStr("identityId"), reqStr("clientId"), reqStr("email"), reqBool("created"),
		reqStr("source"), optStr("portalAppId"), optStr("portalAppCode"),
	)
	m["platform:portal:identity:status-set"] = obj(reqStr("identityId"), reqStr("clientId"), reqStr("status"))
	m["platform:portal:identity:deleted"] = obj(reqStr("identityId"), reqStr("clientId"), reqStr("email"))
	m["platform:portal:identity:app-granted"] = obj(
		reqStr("identityId"), reqStr("clientId"), reqStr("portalAppId"), reqStr("portalAppCode"),
		reqStr("source"),
	)
	m["platform:portal:identity:app-revoked"] = obj(
		reqStr("identityId"), reqStr("clientId"), reqStr("portalAppId"), reqStr("portalAppCode"),
	)

	return m
}

// ── DSL — JSON-Schema builder helpers ────────────────────────────────────

type prop struct {
	name     string
	schema   any
	required bool
}

func obj(props ...prop) json.RawMessage {
	properties := map[string]any{}
	required := []string{}
	for _, p := range props {
		properties[p.name] = p.schema
		if p.required {
			required = append(required, p.name)
		}
	}
	return mustRaw(map[string]any{
		"$schema":              "http://json-schema.org/draft-07/schema#",
		"type":                 "object",
		"properties":           properties,
		"required":             required,
		"additionalProperties": false,
	})
}

func reqStr(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "string"}, required: true}
}

func optStr(name string) prop {
	return prop{name: name, schema: map[string]any{"type": []string{"string", "null"}}}
}

func reqBool(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "boolean"}, required: true}
}

func reqU32(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "integer", "minimum": 0}, required: true}
}

// reqNullableCount is a positive integer always present, null when unset.
func reqNullableCount(name string) prop {
	return prop{name: name, schema: map[string]any{"type": []string{"integer", "null"}, "minimum": 1}, required: true}
}

// reqNullableSeconds is a number of seconds (0 or more) always present, null when unset.
func reqNullableSeconds(name string) prop {
	return prop{name: name, schema: map[string]any{"type": []string{"integer", "null"}, "minimum": 0}, required: true}
}

func reqStrArray(name string) prop {
	return prop{
		name:     name,
		schema:   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		required: true,
	}
}

// optStrArray is a string array the producer leaves out when empty.
func optStrArray(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}
}

// optNullableStrArray is a string array that may be left out or null.
func optNullableStrArray(name string) prop {
	return prop{
		name:   name,
		schema: map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "string"}},
	}
}

// reqNullableStrArray is a string array always present, null when empty.
func reqNullableStrArray(name string) prop {
	return prop{
		name:     name,
		schema:   map[string]any{"type": []string{"array", "null"}, "items": map[string]any{"type": "string"}},
		required: true,
	}
}

// reqDateTime is an RFC 3339 timestamp always present.
func reqDateTime(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "string", "format": "date-time"}, required: true}
}

// reqObjArray is an array, always present, of objects with these members.
func reqObjArray(name string, props ...prop) prop {
	var item map[string]any
	if err := json.Unmarshal(obj(props...), &item); err != nil {
		panic("seed: object array item: " + err.Error())
	}
	delete(item, "$schema")
	return prop{name: name, schema: map[string]any{"type": "array", "items": item}, required: true}
}

// optDateTime is an RFC 3339 timestamp the producer leaves out when unset.
func optDateTime(name string) prop {
	return prop{name: name, schema: map[string]any{"type": "string", "format": "date-time"}}
}

func reqEnum(name string, values ...string) prop {
	return prop{name: name, schema: map[string]any{"type": "string", "enum": values}, required: true}
}

// optEnum is one of values, left out when unset.
func optEnum(name string, values ...string) prop {
	return prop{name: name, schema: map[string]any{"type": "string", "enum": values}}
}

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("seed: marshal schema: " + err.Error())
	}
	return json.RawMessage(b)
}
