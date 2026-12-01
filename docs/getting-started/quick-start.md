---
title: Quick start
weight: 2
description: Start command-control, sign in, and run a first job on your servers.
---

# Quick start

This walks through a standalone install: one process, SQLite, and the built-in worker.

## 1. Start it

```sh
./bin/command-control standalone --log-format text
```

With no configuration everything is stored under `./data`. On the first start:

- an `admin` user is created, and its generated password is **logged once** (look for a
  warning line mentioning the password). To choose it yourself, set
  `COMMAND_CONTROL_AUTH_BOOTSTRAP_ADMIN_PASSWORD` before the first start.
- `./data/master.key` is generated. It encrypts every stored secret. **Back it up**: without
  it, credentials can't be decrypted.

Open http://localhost:8080 and sign in as `admin`.

## 2. Create a project

![The Projects page](../images/home.webp#gh-light-mode-only)
![The Projects page](../images/home-dark.webp#gh-dark-mode-only)

Projects hold everything else: inventories, credentials, jobs and their history. Creating
projects and users is done through the API for now (there's no admin screen for them yet).
Get an API token first, then create the project:

```sh
curl -c cookies -d 'username=admin&password=<the password>' localhost:8080/login
curl -b cookies -H 'Content-Type: application/json' -d '{"name":"cli"}' \
  localhost:8080/api/v1/me/tokens            # prints a token: cmdctl_...

export TOKEN=cmdctl_...
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"web","description":"Web servers"}' localhost:8080/api/v1/projects
```

Reload the home page and open the **web** project.

## 3. Add a credential

In the project's sidebar open **Credentials** and choose **New credential**, type **SSH private key**. Give it a name
(`deploy-key`), a username and the private key. Secrets are encrypted and never shown again.

## 4. Add an inventory and nodes

Choose **New inventory**, name it `prod` and set `deploy-key` as its default credential.
Then **Add node** for each server: a name (`web-01`), its hostname or IP, and optional tags
(`web`) and attributes (`env=prod`).

The first time command-control connects to a node it remembers its SSH host key (trust on
first use); later changes are refused. See [Inventories](../guides/inventories.md).

## 5. Run a command

Choose **Run command**, pick the `prod` inventory, type a filter such as `tags:web` (the
matching nodes appear as you type) and a command such as `uptime`. The output streams in
live, with a status per node.

## 6. Create a job

![A project's Jobs page, with its jobs and recent runs](../images/project-jobs.webp#gh-light-mode-only)
![A project's Jobs page, with its jobs and recent runs](../images/project-jobs-dark.webp#gh-dark-mode-only)

Choose **New job**. A job is a reusable, named piece of work:

- **Targets:** inventory `prod`, filter `tags:web`.
- **Options:** add `service`, type `enum`, choices `nginx` and `php-fpm`.
- **Steps:** a command step: `sudo systemctl restart ${option.service}`.

Values like `${option.service}` are quoted for the shell automatically. Save, then **Run…**:
pick a service and watch it run. The **YAML** tab shows the same job as a file you could keep
in Git:

```yaml
apiVersion: command-control/v1
kind: Job
metadata:
  name: restart-service
spec:
  options:
    - name: service
      type: enum
      choices: [nginx, php-fpm]
      required: true
  targets:
    inventory: prod
    filter: "tags:web"
  steps:
    - name: Restart
      command: sudo systemctl restart ${option.service}
```

## 7. From the command line

The same binary is a client for the server:

```sh
./bin/command-control login http://localhost:8080 -p web
./bin/command-control job run restart-service --opt service=nginx --follow
./bin/command-control job get restart-service -o yaml
```

See the [command line reference](../reference/cli.md).

## Next steps

- Run it on a timer, from a webhook or after another job: [Schedules](../guides/schedules.md),
  [Webhooks](../guides/webhooks.md), [Job chaining](../guides/job-chaining.md).
- Run playbooks: [Ansible](../guides/ansible.md).
- Keep jobs in Git: [Git repositories](../guides/git-repositories.md).
- Give teammates access: [Users, projects and roles](../guides/users-and-projects.md).
