---
title: Single sign-on
weight: 2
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

![Settings, with single sign-on at the top](../images/settings.webp#gh-light-mode-only)
![Settings, with single sign-on at the top](../images/settings-dark.webp#gh-dark-mode-only)

Single sign-on needs `http.public_url` in the server's configuration file (the provider sends
people back to `<public URL>/auth/oidc/callback`). Everything else is set while the server
runs, by an admin, on **Settings** (in the menu at the top right, under Admin):

1. Tick **Sign in with an OpenID Connect provider**.
2. Enter the **issuer URL**, **client ID** and **client secret**. The page shows the redirect
   URI to register with the provider.
3. Under **Claims, scopes and the button**, adjust the username claim (default
   `preferred_username`), the groups claim (default `groups`; empty ignores groups), the scopes
   (default `openid profile email`; add whatever your provider needs for groups) and the
   button label.
4. **Test connection** checks that the issuer answers with a usable discovery document,
   without saving. **Save** turns it on.

The sign-in page then has a **Sign in with …** button. Changes apply at once on the server you
saved on, and within 10 seconds on other servers. The settings are stored in the database,
encrypted with the master key; the client secret is never shown again. Once one is stored, the
form offers **Keep the stored secret** (the default), **Replace it with:** a new one, or **Remove
it** for a public client, so a password your browser fills into the box can't replace it.
Issuers must use `https://`, except a provider on the same machine.

The same settings through the API, for automation:

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{
  "enabled": true,
  "issuer": "https://idp.example.com/realms/main",
  "client_id": "command-control",
  "client_secret": "...",
  "display_name": "Example SSO",
  "scopes": ["openid", "profile", "email", "groups"],
  "username_claim": "preferred_username",
  "groups_claim": "groups",
  "local_login": true
}' https://cc.example.com/api/v1/settings/sso
```

`POST /api/v1/settings/sso/test` with the same body tests without saving, and
`GET /api/v1/settings/sso` reads the settings (without the secret).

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
they're seen; **Users & groups** (Admin, in the menu at the top right) lists them. Then give
groups roles: project admins do it on the project's **Members** page (**Add a group**, kind
*Single sign-on group*). To make a group's members **global admins**, open the group on Users &
groups and choose **Make it an admin group**. Or through the API:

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
single sign-on the only way in, set **Password sign-in** to **Only global admins** (or
`"local_login": false` in the API). Password sign-in then works only for global admins
(break-glass access if the provider is down), behind **Administrator sign-in** on the sign-in
page. API tokens keep working.

## The command line and API tokens

Single sign-on users have no password, so they get API tokens from the **Account and API
tokens** page (in the menu at the top right) and log the CLI in with one:

```sh
command-control login https://cc.example.com --token-stdin < token.txt
```

## Troubleshooting

The error page after a failed sign-in says what went wrong, and the server logs it:

| Message | Fix |
|---------|-----|
| "the identity provider sent no "preferred_username" claim" | Set the username claim to one your provider sends, such as `email`. |
| "the sign-in response doesn't match this browser's sign-in" | The sign-in was started in another browser or tab, or took over 10 minutes. Start again. |
| "exchanging the authorization code: … invalid_client" | The provider refused the client ID and secret. Check the client ID, and choose **Replace it with:** to paste the secret again (in Authentik, copy it from the provider's page). Authentik and Keycloak clients are confidential by default and need the secret; for a public client choose **Remove it**. The audit log's `settings.sso.update` events say when the secret last changed (`client_secret_changed`). |
| "reaching the identity provider: …" | Check the issuer URL (it must match the provider's discovery document exactly, including any trailing path) and the network; **Test connection** shows the error. |
| "the username X already belongs to an account that doesn't use single sign-on" | Rename or delete the local account, or map a different `username_claim`. |
| Groups don't show up | Check that the provider includes the groups claim in the ID token or userinfo, and that the groups claim setting names it. The Account page lists the groups command-control saw. |
