# Security

## Authentication (D-007)

- SEC-A1: **Local users:** username and password hashed with argon2id *(proposed)*. A first-run bootstrap creates the initial admin (CLI command or one-time setup token).
- SEC-A2: **API tokens:** created per user or as service tokens. Shown once and stored hashed. They have an optional expiry and optional reduced scope (a project or a role subset).
- SEC-A3: **OIDC SSO:** authorization code flow with PKCE. Group claims map to Groups, which can be bound to roles. Just-in-time user provisioning.
- SEC-A4: UI sessions use secure, HttpOnly, SameSite cookies, with CSRF protection on state-changing htmx requests.
- SEC-A5: Optional enforcement: disable local login when OIDC is configured (except for a break-glass admin) *(proposed)*.

## Authorization: RBAC

Projects are the only tenancy level in v1 (D-032). There are no organizations. Roles are bound to users or **groups**, either globally or per project.

- SEC-G1: Groups can be **local** (created and managed in the Admin UI or API) or **OIDC** (membership synced from the configured group claim at each login). Both kinds bind to roles the same way.
- SEC-G2: OIDC groups are created automatically the first time a claim value is seen, and their membership is read-only in the UI.

| Role | Scope | Can |
|------|-------|-----|
| `admin` | global | Everything, including settings, workers, users and all projects |
| `project-admin` | project | Manage all resources in the project, including role bindings |
| `editor` | project | Create and edit jobs, inventories, schedules, webhooks; use credentials |
| `operator` | project | Run jobs, cancel executions, view everything in the project |
| `viewer` | project | Read-only, including execution output |

These five built-in roles are fixed in v1. There are no custom roles (D-041).

**Permission matrix**

| Permission | admin | project-admin | editor | operator | viewer |
|------------|:-----:|:-------------:|:------:|:--------:|:------:|
| View project resources and execution output | ✓ | ✓ | ✓ | ✓ | ✓ |
| Run jobs, cancel and retry executions | ✓ | ✓ | ✓ | ✓ | |
| `adhoc:run` (ad-hoc commands) | ✓ | ✓ | ✓ | | |
| Create and edit jobs, schedules, webhooks, chain rules | ✓ | ✓ | ✓ | | |
| Create and edit static and `ansible-file` inventories | ✓ | ✓ | ✓ | | |
| Reference credentials in jobs and inventories | ✓ | ✓ | ✓ | (only by running jobs) | |
| Create, replace and delete credentials | ✓ | ✓ | | | |
| Create `ansible-plugin` inventories | ✓ | ✓ | | | |
| Accept changed SSH host keys | ✓ | ✓ | | | |
| Manage repositories | ✓ | ✓ | | | |
| Manage project role bindings | ✓ | ✓ | | | |
| Create and delete projects | ✓ | | | | |
| Workers, join tokens, users, groups, settings, audit log | ✓ | | | | |

- SEC-R1: Running ad-hoc commands (`adhoc:run`, D-021) is gated separately because it allows arbitrary commands. Operators don't have it. To allow it, bind the user as `editor`.
- SEC-R2: Accepting a changed SSH host key (D-020) requires `project-admin`.

Credential secrets are never readable by any role. Roles only allow *using* a credential in a job, or managing (replacing) it.

## Credentials and secrets (D-008)

### Built-in provider
- SEC-S1: Envelope encryption. Each secret is encrypted with a random data key (AES-256-GCM), and the data key is wrapped by a master key.
- SEC-S2: The master key comes from an environment variable or file (`secrets.master_key_file`, see [configuration.md](configuration.md)). KMS-wrapped master keys come later. Master key rotation MUST be supported by rewrapping data keys.
- SEC-S3: The API never returns plaintext secrets. Updates are write-only.

### Provider interface
```go
type SecretProvider interface {
    Name() string
    Resolve(ctx context.Context, ref SecretRef) (Secret, error)
}
```
v1 ships `builtin`. `vault` (HashiCorp) is the first external provider, in v1.x or v2.

### Credential types (D-049)
| Type | Fields |
|------|--------|
| `ssh-key` | username, private key, passphrase, become method, become password |
| `ssh-password` | username, password, become method, become password |
| `ansible-vault` | vault id, vault password |
| `git` | HTTPS token or SSH key |
| `registry` | container registry host, username, password or token (for execution environment images, D-023) |
| `generic` | arbitrary key/value, injected as environment variables or files. Cloud credentials (AWS, GCP, Azure) use this type with documented env var names (for example `AWS_ACCESS_KEY_ID`) |

Typed cloud credential types are deferred.

### Secret hygiene
- SEC-H1: Known secret values (credential fields and secret options) MUST be masked in log output (`****`) before storage and streaming.
- SEC-H2: Secrets on workers live only in memory or in `0600` files inside the execution workspace, and are wiped after the execution.
- SEC-H3: Secrets never appear in execution snapshots, audit details or error messages.

## Transport

- HTTPS for the UI and API (built-in TLS, or terminated at a reverse proxy).
- mTLS for worker gRPC (D-013). Worker identities come from join-token enrollment against the server's built-in CA, with auto-renewal and revocation (D-040, see [execution.md](execution.md#worker-enrollment-d-040)).

## Audit

- SEC-AU1: Audit events are recorded for logins, token creation, RBAC changes, credential create/update/use, job create/update/delete, execution start and cancel, settings changes, and worker registration.
- SEC-AU2: The audit log is append-only through the API and filterable in the UI. Retention is configurable.
