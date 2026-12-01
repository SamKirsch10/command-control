---
title: Credentials
weight: 2
description: Store SSH keys, passwords and other secrets, encrypted, for jobs to use.
---

# Credentials

A credential holds secrets for jobs and inventories to use. Secrets are encrypted with the
server's master key, are never returned by the UI or API after saving, and are masked as
`****` wherever they appear in job output.

Create them on the project's **Credentials** page with **New credential** (project admins). Editing one
replaces only the secrets you fill in; blank secret fields keep their stored value.

## Types

| Type | Use it for | Fields (secret ones in bold) |
|------|------------|------------------------------|
| `ssh-key` | Connecting to nodes | username, **private key**, **passphrase**, become method, **become password** |
| `ssh-password` | Connecting to nodes | username, **password**, become method, **become password** |
| `ansible-vault` | Decrypting Ansible Vault data | vault ID, **vault password** |
| `git` | Private repositories | username, **HTTPS token** or **SSH private key** (+ **passphrase**) |
| `registry` | Pulling private execution environment images | registry host, username, **password or token** |
| `generic` | Anything else: any number of `NAME=value` secrets | **secrets** |

Private keys are checked when saved; an encrypted key must come with its passphrase.

## Which credential connects to a node

For each node, command-control uses:

- **credential:** the node's own, else the inventory's default credential;
- **username:** the node's, else the inventory's default, else the credential's username;
- **port:** the node's, else the inventory's default (22).

The node form shows the inherited values in grey.

## Privilege escalation (become)

A job or a step can set `become: true` (and `become_user`, default `root`). How it escalates
comes from the credential:

- `sudo`: runs `sudo -u <user>`, sending the become password on stdin if one is set
  (otherwise `sudo -n`, which needs passwordless sudo).
- `doas`: passwordless only.
- `su` isn't supported yet.

For Ansible steps, `become` maps to `--become --become-user` and the credential supplies
`ansible_become_method` and `ansible_become_password`.

## Generic credentials

Generic credentials carry arbitrary secrets, such as cloud API keys:

- An `ansible-plugin` inventory exports them to the plugin as environment variables, for
  example `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`.
- A webhook can use one as its secret (`auth.credential`, plus `auth.key` when it holds
  several secrets).

## Deleting

A credential that a node, inventory, repository or webhook still uses can't be deleted; the
error says how many references remain.
