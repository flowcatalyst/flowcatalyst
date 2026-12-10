# Synthetic (Test / Smoke) Users

Synthetic users are first-class, non-human `USER` principals in FlowCatalyst built for automated post-deploy smoke tests, synthetic monitoring, and QA verification. They authenticate through the **exact same OIDC / password / session / RBAC code paths** as human users — with zero test-only login bypasses — while enforcing strict platform guardrails so they can never be emailed, over-privileged, or confused with real users.

## Guardrails enforced by the platform

Every rule below is enforced in domain use cases (API, UI, and CLI share the same enforcement):

| Guardrail | Enforcement |
| :--- | :--- |
| **Zero outbound email** | `notifyNewUser`, admin `POST /api/principals/{id}/send-password-reset`, and self-service forgot-password / password-setup requests all suppress email for `synthetic: true` principals. Fake or non-routable test addresses never bounce against your mail provider. |
| **No `ANCHOR` scope** | `CreateUser` and `SetClientAssociation` reject `ANCHOR` / `*` (`SYNTHETIC_ANCHOR_FORBIDDEN`). Synthetic users must be pinned to a specific client (ideally a dedicated non-production or TEST client). |
| **No platform roles** | `AssignRoles` refuses any platform role or role carrying `platform:*` / `*` permissions (`SYNTHETIC_PLATFORM_ROLE_FORBIDDEN`). |
| **No all-applications wildcard** | `AssignApplicationAccess` refuses `allApplications: true` (`SYNTHETIC_ALL_APPLICATIONS_FORBIDDEN`). Grant explicit application IDs only. |
| **Internal password auth only** | `CreateUser` rejects federated OIDC identity providers (`SYNTHETIC_OIDC_FORBIDDEN`). Use a dedicated non-SSO, non-2FA subdomain you own (e.g. `tester@smoke.acme.example`), never a third-party domain. |
| **One-time password disclosure** | Creating a synthetic user without a password (or calling `POST /api/principals/{id}/reset-password` with `generatePassword: true`) generates a 32-character cryptographically random URL-safe password (~192 bits of entropy), stores only its hash, and returns `generatedPassword` **once** on that response. Subsequent `GET` requests never return it. |
| **Token claim & list visibility** | Minted OIDC ID tokens and access tokens emit `"synthetic": true` (omitted when `false`, keeping normal tokens unchanged). `GET /api/principals?synthetic=true\|false` and the Users UI filter/badge separate real and synthetic users cleanly. |

> **Important:** `synthetic: true` is strictly for guardrails, UI visibility, and analytics/billing exclusion. Relying-party applications must **never** use `"synthetic": true` to bypass OIDC verification, tenant checks, or RBAC.

---

## Email domain convention

Use a **dedicated subdomain you own** that has no external IdP (Azure AD / Okta / Google) mapping and no forced 2FA domain policy — for example:

- `tester@smoke.acme.example`
- `smoke-readonly@smoke.acme.example`

Never use an unowned third-party domain (like `smoketest.com`): even with platform email suppressed, an application notification bug could leak traffic to someone else's mail server.

---

## Creating and rotating a synthetic user

### 1. CLI (`fcdev synthetic-user`) — recommended for CI / secrets managers

Provision once per environment (local, staging, production) using an admin `fcdev` profile, piping the generated password straight into your secrets manager so no human ever handles it:

```bash
# Create a synthetic user and pipe its one-time password straight to AWS SSM Parameter Store
PW=$(fcdev synthetic-user create \
  --profile staging \
  --email tester@smoke.acme.example \
  --name "Smoke Test User" \
  --client smoke-test-client \
  --roles myapp:viewer \
  --apps app_01J... \
  --password-only)

aws ssm put-parameter \
  --name "/acme/nonprod/smoke/myapp/password" \
  --type SecureString \
  --value "$PW" \
  --overwrite
unset PW
```

Rotate an existing synthetic user's password (automatically invalidates all active browser sessions):

```bash
PW=$(fcdev synthetic-user rotate-password \
  --profile staging \
  --email tester@smoke.acme.example \
  --password-only)

aws ssm put-parameter \
  --name "/acme/nonprod/smoke/myapp/password" \
  --type SecureString \
  --value "$PW" \
  --overwrite
unset PW
```

List synthetic users:

```bash
fcdev synthetic-user list --profile staging
```

On production profiles (`--env prod`), `fcdev` enforces interactive `"prod"` confirmation (or `--yes` with `allow_noninteractive = true` on the profile).

### 2. Platform Admin UI (`/ui/users`)

1. Open **Users → Add User**.
2. Toggle **Mark as synthetic test user** on right at the top of the dialog:
   - The email domain locks automatically to `@smoke.<anchor-domain>` (e.g. `@smoke.acme.example`, or the explicit `FC_SYNTHETIC_EMAIL_DOMAIN` override) and cannot be changed — enforced both in the UI and server-side.
   - A local-part name is suggested automatically (e.g. `smoke-<name-slug>` or `smoke-tester`), with naming guidance (`smoke-<app>-<role>` or `tester`).
   - The **Client** picker appears immediately and email invites/sign-in links are suppressed.
3. Enter the display name, adjust the username before `@smoke.<anchor-domain>`, select the dedicated TEST/QA client, and click **Create User**.
4. A **Generated password** dialog appears **once** (`no-store`, copy button, removed on close). Copy it directly into your secrets manager (e.g. AWS SSM Parameter Store `SecureString`).
5. Assign least-privilege application roles and specific application access in the user's drawer.
6. To rotate later, open the user's drawer → **Reset Password** → toggle **Generate a strong password (shown once)**.

### 3. Direct HTTP API

Create with one-time generated password:

```bash
POST /api/principals/users
Content-Type: application/json
Authorization: Bearer <admin-token>

{
  "email": "tester@smoke.acme.example",
  "name": "Smoke Test User",
  "scope": "CLIENT",
  "clientId": "smoke-test-client",
  "synthetic": true,
  "generatePassword": true,
  "sendInvitation": false
}
```

The response includes `"synthetic": true` and a one-time `"generatedPassword"` field.

Rotate password:

```bash
POST /api/principals/{id}/reset-password
Content-Type: application/json
Authorization: Bearer <admin-token>

{
  "generatePassword": true
}
```

---

## Using synthetic users in Playwright smoke tests

1. **Playwright is read-only for credentials:** Smoke runners read `SMOKE_USER_EMAIL` and `SMOKE_USER_PASSWORD` from CI Secrets / AWS SSM Parameter Store (`SecureString`). Never grant the smoke runner FlowCatalyst admin permissions to create users or reset passwords.
2. **Real OIDC login, once per run:** In Playwright's `auth.setup.ts`, navigate to the app's normal URL, follow the real redirect to FlowCatalyst `/auth/login`, sign in with the synthetic email and password, and save ephemeral `storageState` to runner temp storage (gitignored, never committed).
3. **JIT user provisioning in relying-party apps:** Apps that maintain a local user table on OIDC callback (or stateless token-mode apps) automatically recognize the verified OIDC token on first login — no separate app-DB user seeding or custom `/smoke-login` backdoor is needed.
4. **Never log or upload secrets:** Strip `Authorization` and `Cookie` headers before uploading Playwright traces or failure artifacts.
