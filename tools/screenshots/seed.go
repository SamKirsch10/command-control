package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/pkg/client"
)

// demoRuns are executions the screenshots show.
type demoRuns struct {
	Deploy, Failed string
	// Ports are the nodes' SSH ports, which the screenshots disguise.
	Ports []int
}

// demoResources is the project's YAML, applied like `command-control
// apply`. The steps print what real ones would; the nodes run them with
// /bin/sh on this machine. {portN} is node N's SSH port.
const demoResources = `apiVersion: command-control/v1
kind: Inventory
metadata: {name: Production, description: Shop servers in eu-west}
spec:
  default_credential: Deploy user
  nodes:
    - {name: web-01, hostname: 127.0.0.1, port: {port1}, tags: [web, eu-west-1a], attributes: {role: frontend}}
    - {name: web-02, hostname: 127.0.0.1, port: {port2}, tags: [web, eu-west-1b], attributes: {role: frontend}}
    - {name: web-03, hostname: 127.0.0.1, port: {port3}, tags: [web, eu-west-1c], attributes: {role: frontend}}
    - {name: db-01, hostname: 127.0.0.1, port: {port4}, tags: [db, eu-west-1a], attributes: {role: postgres-primary}}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Deploy web app, description: Roll out a release to the web servers}
spec:
  options:
    - {name: version, description: Release to deploy, required: true, default: 2.4.1}
    - {name: environment, type: enum, choices: [staging, production], default: production}
  targets: {inventory: Production, filter: "tags:web"}
  strategy: {parallelism: 2}
  steps:
    - id: fetch
      name: Fetch release
      command: |
        echo "Fetching app-${option.version}.tar.gz"
        sleep 0.3
        echo "Downloaded 14.2 MB, checksum OK"
    - id: install
      name: Install
      script:
        inline: |
          version="$COMMAND_CONTROL_OPTION_VERSION"
          echo "Unpacking into /srv/app/releases/$version"
          sleep 0.2
          echo "Running database migrations: 3 pending, 3 applied"
          echo "Linking /srv/app/current -> releases/$version"
          echo "::set-output version=$version"
    - id: restart
      name: Restart service
      command: |
        echo "Restarting app.service on ${node.name}"
        sleep 0.2
        echo "app.service: active (running), 4 workers"
  outputs: {version: "${steps.install.nodes.web-01.outputs.version}"}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Smoke test, description: Check the shop answers after a deploy}
spec:
  options: [{name: version, required: true}]
  targets: {inventory: Production, filter: "tags:web"}
  strategy: {parallelism: 3}
  steps:
    - command: |
        echo "GET https://${node.name}.internal/healthz -> 200 OK (38 ms)"
        echo "Serving version ${option.version}"
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Restart nginx, description: Reload or restart nginx on the web servers}
spec:
  options: [{name: mode, type: enum, choices: [reload, restart], default: reload}]
  targets: {inventory: Production, filter: "tags:web"}
  steps:
    - command: |
        echo "nginx: configuration test is successful"
        echo "nginx ${option.mode}ed"
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Disk usage report, description: Fail when a filesystem is over 90% full}
spec:
  targets: {inventory: Production}
  strategy: {parallelism: 4}
  steps:
    - name: Check disk space
      command: |
        echo "Filesystem      Size  Used Avail Use% Mounted on"
        if [ "${node.name}" = web-02 ]; then
          echo "/dev/nvme0n1p1   50G   47G  3.1G  94% /"
          echo "/ is over 90% full" >&2
          exit 1
        fi
        echo "/dev/nvme0n1p1   50G   21G   29G  42% /"
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Database backup, description: Dump the shop database to object storage}
spec:
  targets: {inventory: Production, filter: "tags:db"}
  timeout: 2h
  steps:
    - command: |
        echo "pg_dump shop | gzip > /var/backups/shop-$(date +%F).sql.gz"
        sleep 0.3
        echo "Wrote 412 MB, uploading to s3://acme-backups/shop/"
        echo "Upload complete"
---
apiVersion: command-control/v1
kind: Schedule
metadata: {name: Nightly backup}
spec: {job: Database backup, cron: "0 2 * * *", timezone: Europe/Berlin}
---
apiVersion: command-control/v1
kind: Schedule
metadata: {name: Weekly disk report}
spec: {job: Disk usage report, cron: "0 7 * * MON", timezone: Europe/Berlin}
---
apiVersion: command-control/v1
kind: Webhook
metadata: {name: Deploy on release, description: GitHub release events}
spec:
  job: Deploy web app
  auth: {type: hmac-sha256}
  filters: [{value: "${header.X-GitHub-Event}", equals: release}]
  options: {version: "${payload.release.tag_name}"}
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: Smoke test after deploy}
spec: {from: Deploy web app, to: Smoke test, on: succeeded, options: {version: "${parent.outputs.version}"}}
`

func seed(ctx context.Context, base string, nodes []*sshtest.Server) (demoRuns, error) {
	var runs demoRuns
	for _, n := range nodes {
		runs.Ports = append(runs.Ports, n.Port)
	}
	api, err := apiClient(ctx, base)
	if err != nil {
		return runs, err
	}
	// The admin's times show in a zone other than UTC (D-116).
	me, err := api.UpdateMeWithResponse(ctx, client.UpdateMeJSONRequestBody{Timezone: ptr(demoTimezone)})
	if err := check("time zone", me.StatusCode(), me.Body, err); err != nil {
		return runs, err
	}

	for _, p := range []client.CreateProjectRequest{
		{Name: project, Description: ptr("The online shop: web servers and database")},
		{Name: "data-platform", Description: ptr("ETL jobs and the warehouse")},
		{Name: "internal-tools", Description: ptr("CI runners, VPN and monitoring hosts")},
	} {
		r, err := api.CreateProjectWithResponse(ctx, p)
		if err := check("project "+p.Name, r.StatusCode(), r.Body, err); err != nil {
			return runs, err
		}
	}
	for _, u := range []client.CreateUserRequest{
		{Username: "alice", DisplayName: ptr("Alice Martin"), Password: "alice-demo-password"},
		{Username: "bob", DisplayName: ptr("Bob Chen"), Password: "bob-demo-password"},
		{Username: "carol", DisplayName: ptr("Carol Diaz"), Password: "carol-demo-password"},
	} {
		r, err := api.CreateUserWithResponse(ctx, u)
		if err := check("user "+u.Username, r.StatusCode(), r.Body, err); err != nil {
			return runs, err
		}
	}
	for user, role := range map[string]client.Role{"alice": client.RoleProjectAdmin, "bob": client.RoleEditor, "carol": client.RoleViewer} {
		r, err := api.SetRoleBindingWithResponse(ctx, project, user, client.SetRoleBindingRequest{Role: role})
		if err := check("role of "+user, r.StatusCode(), r.Body, err); err != nil {
			return runs, err
		}
	}
	g, err := api.CreateGroupWithResponse(ctx, client.CreateGroupRequest{Name: "on-call", Description: ptr("Whoever carries the pager")})
	if err := check("group", g.StatusCode(), g.Body, err); err != nil {
		return runs, err
	}
	gm, err := api.AddGroupMemberWithResponse(ctx, "on-call", "carol")
	if err := check("group member", gm.StatusCode(), gm.Body, err); err != nil {
		return runs, err
	}
	gr, err := api.SetGroupRoleBindingWithResponse(ctx, project, "on-call", client.SetRoleBindingRequest{Role: client.RoleOperator})
	if err := check("group role", gr.StatusCode(), gr.Body, err); err != nil {
		return runs, err
	}

	// Every node accepts the test servers' password.
	c, err := api.CreateCredentialWithResponse(ctx, project, client.CreateCredentialRequest{
		Name: "Deploy user", Type: "ssh-password", Description: ptr("The deploy account on the shop servers"),
		Fields: &client.StringMap{"username": "deploy"}, Secrets: &client.StringMap{"password": nodes[0].Password}})
	if err := check("credential", c.StatusCode(), c.Body, err); err != nil {
		return runs, err
	}
	yaml := strings.NewReplacer("{port1}", strconv.Itoa(nodes[0].Port), "{port2}", strconv.Itoa(nodes[1].Port),
		"{port3}", strconv.Itoa(nodes[2].Port), "{port4}", strconv.Itoa(nodes[3].Port)).Replace(demoResources)
	a, err := api.ApplyResourcesWithResponse(ctx, project, client.ApplyRequest{Files: []client.ApplyFile{{Path: "demo.yaml", Content: yaml}}})
	if err := check("apply", a.StatusCode(), a.Body, err); err != nil {
		return runs, err
	}

	// Runs, one at a time so the history reads in order.
	start := func(job string, opts client.StringMap, want client.ExecutionStatus) (string, error) {
		r, err := api.RunJobWithResponse(ctx, project, job, client.RunJobRequest{Options: &opts})
		if err := check("run "+job, r.StatusCode(), r.Body, err); err != nil {
			return "", err
		}
		id := r.JSON201.Id
		got, err := wait(ctx, api, id)
		if err == nil && got != want {
			err = fmt.Errorf("%s %s, not %s:\n%s", job, got, want, output(ctx, api, id))
		}
		return id, err
	}
	if _, err := start("Database backup", nil, client.ExecutionStatusSucceeded); err != nil {
		return runs, err
	}
	if _, err := start("Restart nginx", client.StringMap{"mode": "reload"}, client.ExecutionStatusSucceeded); err != nil {
		return runs, err
	}
	if runs.Failed, err = start("Disk usage report", nil, client.ExecutionStatusFailed); err != nil {
		return runs, err
	}
	runs.Deploy, err = start("Deploy web app", client.StringMap{"version": "2.4.1", "environment": "production"}, client.ExecutionStatusSucceeded)
	if err != nil {
		return runs, err
	}
	// The chained smoke test.
	if err := waitAll(ctx, api); err != nil {
		return runs, fmt.Errorf("%w\nthe deploy's output:\n%s", err, output(ctx, api, runs.Deploy))
	}
	return runs, nil
}

// wait waits for an execution to finish and returns its status.
func wait(ctx context.Context, api *client.ClientWithResponses, id string) (client.ExecutionStatus, error) {
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		r, err := api.GetExecutionWithResponse(ctx, project, id)
		if err := check("execution "+id, r.StatusCode(), r.Body, err); err != nil {
			return "", err
		}
		switch st := r.JSON200.Status; st {
		case client.ExecutionStatusQueued, client.ExecutionStatusDispatched, client.ExecutionStatusRunning:
		default:
			return st, nil
		}
	}
	return "", fmt.Errorf("execution %s didn't finish", id)
}

// output is an execution's stored output, for errors.
func output(ctx context.Context, api *client.ClientWithResponses, id string) string {
	r, err := api.GetExecutionOutputWithResponse(ctx, project, id, nil)
	if err != nil || r.JSON200 == nil {
		return "(no output)"
	}
	var b strings.Builder
	for _, c := range r.JSON200.Items {
		b.WriteString(c.Data)
	}
	return b.String()
}

// waitAll waits until the chained smoke test has run and nothing is queued
// or running.
func waitAll(ctx context.Context, api *client.ClientWithResponses) error {
	var states []string
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		r, err := api.ListExecutionsWithResponse(ctx, project, nil)
		if err := check("executions", r.StatusCode(), r.Body, err); err != nil {
			return err
		}
		busy, smoke := false, false
		states = states[:0]
		for _, ex := range r.JSON200.Items {
			s := string(ex.Status)
			busy = busy || s == "queued" || s == "dispatched" || s == "running"
			if ex.Job != nil {
				smoke = smoke || *ex.Job == "Smoke test"
				states = append(states, *ex.Job+": "+s)
			}
		}
		if !busy && smoke {
			return nil
		}
	}
	return fmt.Errorf("executions didn't finish: %v", states)
}
