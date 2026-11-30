---
title: Single sign-on
description: Sign in through an OpenID Connect provider, and map its groups to project roles.
---

# Single sign-on

command-control can sign people in through an OpenID Connect (OIDC) provider such as
Keycloak, Authentik, Okta, Microsoft Entra ID, Google or Dex. Accounts are created on first
sign-in, and the provider's groups can carry roles in projects.

## Register command-control with your provider

Create an OIDC client (often called an "application") with:

- **Redirect URI:** `https://<your server>/auth/oidc/callback`, matching `http.public_url`.
- **Grant type:** authorization code. command-control always uses PKCE, so a public client
  without a secret also works, if your provider allows it.
- **Scopes:** `openid`, `profile`, `email`, plus whatever your provider needs to include
  groups in the ID token or userinfo (often a `groups` scope or a "groups" claim mapper).

## Configure command-control

```yaml
http:
  public_url: https://cc.example.com          # required for single sign-on
auth:
  oidc:
    issuer: https://idp.example.com/realms/main
    client_id: command-control
    client_secret: ...                         # better: COMMAND_CONTROL_AUTH_OIDC_CLIENT_SECRET_FILE
    display_name: Example SSO                  # the button says "Sign in with Example SSO"
    scopes: [openid, profile, email, groups]
    username_claim: preferred_username         # becomes the username
    groups_claim: groups                       # "" to ignore groups
```

Restart the server. The sign-in page gets a **Sign in with …** button. The provider is
contacted on the first sign-in, not at startup, so a provider that's down doesn't stop the
server; the button then shows an error until it's back.

## Accounts

- The first sign-in creates an account. Its username comes from `username_claim`,
  lowercased, with characters usernames can't contain replaced by `-` (`Jane.Doe@example.com`
  becomes `jane.doe-example.com`). The `name` claim becomes the display name and is updated at every sign-in.
- Later sign-ins find the account by the provider's issuer and subject, not by username, so
  renaming a user at the provider doesn't create a new account.
- If a **local** account already has that username, sign-in is refused: accounts are never
  joined by name, because that would let anyone who can choose a username at the provider take
  over an account. An admin can rename or delete the local account first.
- New accounts have no project roles until a group they're in, or an admin, gives them one.
- Disabling an account in command-control stops it from signing in, whatever the provider says.

## Groups and roles

Each sign-in reads the groups claim (from the ID token, or from userinfo if it isn't there)
and makes the user a member of exactly those groups. Groups are created the first time
they're seen. Then give groups roles:

```sh
API=https://cc.example.com/api/v1; AUTH="Authorization: Bearer $TOKEN"

curl -H "$AUTH" $API/groups                                    # see the groups sign-ins created
curl -X PUT -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"role":"editor"}' $API/projects/web/group-role-bindings/platform-team
curl -X PATCH -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"is_admin":true}' $API/groups/cc-admins                  # members become global admins
```

Group changes at the provider take effect at the user's next sign-in. If the provider sends
no groups claim at all, memberships are left as they were. See
[Users, projects and roles](../guides/users-and-projects.md#groups) for local groups.

## Passwords

By default people can still sign in with a password, if their account has one. To make
single sign-on the only way in:

```yaml
auth:
  local_login: false
```

Password sign-in then works only for global admins (break-glass access if the provider is
down), behind **Administrator sign-in** on the sign-in page. API tokens keep working.

## The command line and API tokens

Single sign-on users have no password, so they get API tokens from the **Account** page
(click your name at the top right) and log the CLI in with one:

```sh
command-control login https://cc.example.com --token-stdin < token.txt
```

## Troubleshooting

The error page after a failed sign-in says what went wrong, and the server logs it:

| Message | Fix |
|---------|-----|
| "the identity provider sent no "preferred_username" claim" | Set `username_claim` to a claim your provider sends, such as `email`. |
| "the sign-in response doesn't match this browser's sign-in" | The sign-in was started in another browser or tab, or took over 10 minutes. Start again. |
| "reaching the identity provider: …" | Check `issuer` (it must match the provider's discovery document exactly, including any trailing path) and the network. |
| "the username X already belongs to an account that doesn't use single sign-on" | Rename or delete the local account, or map a different `username_claim`. |
| Groups don't show up | Check that the provider includes the groups claim in the ID token or userinfo, and that `groups_claim` names it. The Account page lists the groups command-control saw. |
