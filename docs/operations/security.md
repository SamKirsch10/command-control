---
title: Security
weight: 3
description: The master key, secrets, access and network exposure.
---

# Security

## The master key

Every secret command-control stores (credentials, webhook secrets, the session signing key,
the worker CA's private key) is encrypted with the **master key**, a base64-encoded 32-byte
key.

- With SQLite and no key configured, `data_dir/master.key` is generated on first start.
- With Postgres, configure one (`secrets.master_key_file`); the server won't start without it.
- Starting with the wrong key fails immediately, naming the key IDs involved.

**Back it up separately from the database.** A database backup without its key can't be
decrypted, which is also the point: keep them apart.

### Rotating it

```sh
command-control admin secrets generate-key > new.key
# config: secrets.master_key_file: new.key
#         secrets.previous_master_key_files: [old.key]
command-control admin secrets rewrap        # re-encrypts everything with the new key
# then remove the old key from the config
```

## Secrets in runs

- Credential secrets and secret options are masked as `****` in output before it's stored
  or streamed (values shorter than 4 characters aren't masked; multi-line secrets are masked
  line by line).
- Run output is stored masked, wherever `logs.store` keeps it: on disk, in the database, or in
  an S3 or GCS bucket. Output can still contain things that weren't stored as secrets, so
  limit who can read the bucket as you would the database.
- Workers receive only the secrets for the run they're running, keep them in memory or in
  `0600` files in the run's workspace, and delete the workspace afterwards.
- Values substituted into commands are shell-quoted, so option values (including ones from
  webhooks) can't inject commands. `${raw:…}` turns that off for one reference; use it only
  with trusted values.

## Access

- Roles are per project; see [Users, projects and roles](../guides/users-and-projects.md).
- Passwords are hashed with argon2id. Failed sign-ins are throttled.
- [Single sign-on](single-sign-on.md) uses the authorization code flow with PKCE, and never
  joins an SSO identity to an existing account by username. The "Password sign-in: only
  global admins" setting keeps passwords for break-glass access.
- Browser requests are protected against cross-site request forgery by origin checks, and
  the UI sends a strict Content Security Policy.
- API tokens are stored as hashes and shown once.

## What can run code

Be deliberate about who has these:

- **Editors** can write jobs and run ad-hoc commands on every node their project's
  credentials reach.
- **Anyone who can push to a synced repository branch** can change what its jobs run and
  which hosts its inventories list.
- **Project admins** can create `ansible-plugin` inventories, which run plugin code on
  workers with stored credentials, and can give anyone (including themselves, through a
  group) any role in their project on its **Members** page.
- **Webhook secrets** let whoever holds them start that job with options they choose
  (still validated and quoted).

## Network exposure

- The web port serves the UI, the API, the webhook endpoints and the API reference at
  `/api/docs` (public, like the OpenAPI document it shows; calling the API still needs a
  session or token).
- Webhook endpoints (`/api/v1/hooks/…`, `/api/v1/repositories/…/sync-hook`) need no user:
  their secret is the authentication. Job webhooks are rate-limited per webhook.
- The worker gateway accepts only workers with certificates from the server's CA; revoked
  and deleted workers are refused on every call. Enrollment needs a join token.
- Targets are reached over SSH from workers. Use `tofu` (default) or `strict` host key
  checking; `insecure` logs a warning on every run.

## Auditing

Every change, sign-in and credential use is recorded in the [audit log](audit-log.md).
