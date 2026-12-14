# Security

## Authentication (D-007)

- SEC-A1: **Local users:** passwords are hashed with argon2id (19 MiB, 2 iterations, 1 thread, the OWASP baseline), stored as PHC strings so the parameters can change later. At most 4 hashes run concurrently, which bounds memory. Passwords must be 12–256 characters. Usernames are case-insensitive (stored lowercase, `^[a-z0-9][a-z0-9._-]{0,63}$`). Unknown usernames are verified against a dummy hash, so login timing doesn't reveal which users exist.
- SEC-A1a: **Initial admin (D-057):** on first start with no users, the server creates `admin`. Its password comes from `auth.bootstrap_admin_password` (or the `_FILE` variant), or is generated (24 characters) and logged once at WARN level. Offline `command-control admin user create|set-password|list` commands work directly on the database for headless setup and lockout recovery.
- SEC-A1b: **Login throttling:** after 10 failed logins within 10 minutes, a client IP or a username is blocked until the window passes. State is per process.
- SEC-A2: **API tokens (D-060):** format `cmdctl_<ULID>_<secret>`. The prefix is for secret scanners, the ULID for lookup, and the secret is 32 random bytes. Only a SHA-256 of the secret is stored, and the token is shown once. Tokens are per user, can have an optional expiry, and record when they were last used (at most once a minute). A disabled user's tokens stop working. Service accounts and reduced-scope tokens (a project or a role subset) are not built yet.
- SEC-A3: **OIDC SSO:** authorization code flow with PKCE. Group claims map to Groups, which can be bound to roles. Just-in-time user provisioning. *(Implemented in milestone 10, D-097, D-099: one provider, set on the Admin → Settings page; accounts are never linked by username.)*
- SEC-A4: **UI sessions (D-058):** an HMAC-SHA256-signed cookie `command_control_session` (HttpOnly, SameSite=Lax, and Secure when TLS is used or `http.public_url` is https). It carries the user ID, the user's `session_epoch`, the issue time and the login time. Sessions expire after `auth.session_ttl` (12h) of inactivity and are renewed after half of that. They expire absolutely after `auth.session_max_age` (7d).
  - **Revocation:** changing a password, "sign out everywhere" (`POST /me/revoke-sessions`) or an admin action bumps `session_epoch`, which invalidates every outstanding cookie. A disabled or deleted user's cookies stop working immediately. Sign-out only clears the browser's cookie: a copied cookie stays valid until it expires or the epoch is bumped.
  - **Signing key:** `auth.session_key` if configured, otherwise generated once and stored in the database (setting `auth.session_key`), so every replica shares it. It is stored sealed with the master key (D-064). A plaintext key left by milestone 2 is sealed on first start.
- SEC-A4a: **CSRF (D-059):** all application routes are wrapped in Go's `http.CrossOriginProtection`, which rejects cross-origin state-changing browser requests using `Sec-Fetch-Site` and `Origin`. `http.public_url` is added as a trusted origin. Non-browser clients send neither header and are unaffected. There are no CSRF tokens.
- SEC-A4b: **UI headers:** a strict CSP (`default-src 'self'`, with no inline scripts or styles), `X-Frame-Options: DENY`, `nosniff`, and `Referrer-Policy: same-origin`. Post-login redirects only go to local paths, so the login form can't be used as an open redirect.
- SEC-A5: Optional enforcement: disable local login when OIDC is configured (except for a break-glass admin). *(Implemented: the "Password sign-in: only global admins" setting, D-097, D-099.)*

## Authorization: RBAC

Projects are the only tenancy level in v1 (D-032). There are no organizations. Roles are bound to users or **groups**, either globally or per project.

As implemented in milestone 2 (D-061): the global `admin` role is a user flag (`is_admin`), and project roles are bindings of one role per user per project. They are addressed by username: `PUT /projects/{p}/role-bindings/{username}` sets or replaces the role. The last active admin can't be demoted, disabled or deleted, and admins can't delete themselves. Callers without access to a project get 404 rather than 403, so project names don't leak. Groups (SEC-G1, SEC-G2) were added with OIDC in milestone 10 (D-098): a group can hold a role in each project and can be an admin group, and members get the highest of their own and their groups' roles.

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
| Run jobs and cancel executions | ✓ | ✓ | ✓ | ✓ | |
| `adhoc:run` (ad-hoc commands and ad-hoc retries) | ✓ | ✓ | ✓ | | |
| Create and edit jobs, schedules, webhooks, chain rules | ✓ | ✓ | ✓ | | |
| Create and edit static and `ansible-file` inventories | ✓ | ✓ | ✓ | | |
| Reference credentials in jobs and inventories | ✓ | ✓ | ✓ | (only by running jobs) | |
| Create, replace and delete credentials | ✓ | ✓ | | | |
| Create `ansible-plugin` inventories | ✓ | ✓ | | | |
| Forget trusted SSH host keys | ✓ | ✓ | | | |
| Manage repositories | ✓ | ✓ | | | |
| Manage project role bindings | ✓ | ✓ | | | |
| Create and delete projects | ✓ | | | | |
| Workers, join tokens, users, groups, settings, audit log | ✓ | | | | |

- SEC-R1: Running ad-hoc commands (`adhoc:run`, D-021) is gated separately because it allows arbitrary commands. Operators don't have it. To allow it, bind the user as `editor`.
- SEC-R2: Forgetting a trusted SSH host key (D-020, D-076) requires `project-admin`.

Credential secrets are never readable by any role. Roles only allow *using* a credential in a job, or managing (replacing) it.

## Credentials and secrets (D-008)

### Built-in provider
- SEC-S1: **Envelope encryption (D-064):** each value is encrypted with a random 256-bit data key (AES-256-GCM), and the data key is wrapped by the master key (AES-256-GCM). The sealed format is `v1.<key id>.<wrapped DEK>.<ciphertext>`. Associated data binds each value to its record (`credential:<id>`, `setting:<key>`), so ciphertexts can't be moved between rows. Credentials store their non-secret fields as plain JSON and all secrets as one sealed JSON object (D-065).
- SEC-S2: **Master key (D-063):** a base64 32-byte key from `secrets.master_key_file` (or `secrets.master_key`). With SQLite and nothing configured, `<data_dir>/master.key` (0600) is generated on first start, with a back-up warning. Postgres refuses to start without a configured key, because replicas must share it. A sealed canary setting makes a server started with the wrong key fail at startup with the key IDs involved. **Rotation:** set the new key, list the old one in `secrets.previous_master_key_files`, run `command-control admin secrets rewrap`, then remove the old key. `admin secrets generate-key` prints a new key. *(KMS-wrapped master keys come later.)*
- SEC-S3: The API and UI never return secret values, only `secrets_set` (which secret fields are set). Updates are write-only and merge: omitted or blank secrets keep their stored value, and an explicit empty value (or the UI's remove checkbox) deletes an optional one. SSH private keys are parsed on save, and encrypted keys must come with a passphrase that decrypts them.

### Provider interface *(planned)*
```go
type SecretProvider interface {
    Name() string
    Resolve(ctx context.Context, ref SecretRef) (Secret, error)
}
```
v1 ships `builtin` (`Keyring`). External providers (`vault`, etc.) are planned for v1.x or v2.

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
- SEC-H1: Known secret values (credential secrets and secret options) MUST be masked in log output (`****`) before storage and streaming. *(Implemented on the worker: values shorter than 4 characters aren't masked, because they would mask ordinary text, and multi-line secrets such as private keys are also masked line by line. Step outputs are masked too.)*
- SEC-H2: Secrets on workers live only in memory or in `0600` files inside the execution workspace, and are wiped after the execution.
- SEC-H3: Secrets never appear in execution snapshots, audit details or error messages.

## Transport

- HTTPS for the UI and API (built-in TLS, or terminated at a reverse proxy).
- mTLS for worker gRPC (D-013). Worker identities come from join-token enrollment against the server's built-in CA (overridable via `grpc.ca.cert_file`/`key_file`, D-084), with auto-renewal and revocation (D-040, see [execution.md](execution.md#worker-enrollment-d-040)).
  - TLS 1.3 only. Workers verify the server against the pinned or stored CA and the `command-control://server` identity in its certificate (D-084). The server checks the worker's certificate against its CA and looks the worker up on every call, refusing revoked and deleted workers.
  - Webhook endpoints (`/repositories/{id}/sync-hook`, `/hooks/{token}`) need no user; their secret is the authentication. Job webhooks are rate-limited per webhook after authenticating, so the URL alone can't exhaust a webhook's budget, and recorded refusals are capped (D-093). Referencing a credential as a webhook's secret needs `credential:use`.
  - Repository and job webhook secrets are random, shown once, sealed with the master key (and re-sealed by `admin secrets rewrap`), and checked in constant time. Job webhooks may instead read their secret from a generic credential. Webhook payloads are untrusted: mapped values pass the option's validation and are quoted where commands use them (TRG-W4a). Repository URLs must be remote (`https`, `ssh`); the server refuses paths on its own disk.
- Whoever can push to a synced repository can change what its jobs run and which hosts its inventories contain, including which of the project's credentials those use; the repository page says so. Adding the repository is the authorization (`repository:manage`): syncs resolve the credentials its resources name without checking a user, because interval, webhook and job-step syncs run without one. Workers receive only the repository commits their own executions pinned.
- Join tokens are shown once and stored as SHA-256 hashes; they carry the CA fingerprint so enrollment can't be intercepted. The CA key is sealed with the master key.

## Audit

- SEC-AU1: Audit events are recorded for logins, token creation, RBAC changes, credential create/update/use, job create/update/delete, execution start and cancel, settings changes, and worker registration.
- SEC-AU2: The audit log is append-only through the API and filterable in the UI. Retention is configurable.

*Implemented in milestone 10 (D-100):* every SEC-AU1 event plus changes to triggers, inventories, nodes, repositories, groups and settings, read by admins on Admin → Audit log, `GET /api/v1/audit` and `command-control audit list`, kept for 365 days by default (Settings page).
