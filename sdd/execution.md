# Execution

## Lifecycle

```
           ┌────────── cancel ───────────┐
           ▼                             │
queued ──> dispatched ──> running ──> succeeded
   │            │            ├──────> failed
   │            │            ├──────> timed_out
   │            │            ├──────> canceled
   │            └─ lease expired ──> queued (re-dispatch)
   │                         └─ worker lost ──> lost  (auto-retry only if the job opts in, D-037)
   └─ cancel ──> canceled
```

- EXE-1: State transitions MUST be persisted atomically, and only the forward transitions shown above are allowed.
- EXE-2: An execution that a worker has accepted but not started MAY be re-dispatched when its lease expires.
- EXE-3: An execution that was `running` when its worker disappeared (heartbeat timeout) MUST be marked `lost`. It is retried automatically only when the job opts in with `idempotent: true` and `retry_lost` (D-037). See [jobs.md](jobs.md#lost-execution-retry-d-037).
- EXE-4: Cancellation MUST reach the worker within a few seconds. The worker sends SIGTERM to remote and local processes, then SIGKILL after a grace period.
- EXE-5: Timeouts (per step and per job) MUST be enforced on the worker and double-checked by the server.

## Dispatch

*Implemented in milestone 4 as a claim model (D-072):* a worker asks for work, and the engine picks the oldest queued execution that passes the job's concurrency limits, then marks it `dispatched` with a conditional update (`WHERE status = 'queued'`), so it can never be dispatched twice. It builds the plan (resolved nodes, effective settings, decrypted credentials, secret option values, trusted host keys) and records the target nodes. Plan errors (missing inventory, no matching nodes) fail the execution with a message in its output. The embedded worker claims through an in-process gateway; remote workers will make the same call over gRPC (milestone 6). Label and capability matching below arrives with remote workers.

- The dispatcher matches a queued execution to a worker on these criteria:
  1. `worker_selector` labels on the job are a subset of the worker's labels.
  2. The required capabilities (`ssh`, `ansible-host`, `ansible-container`) are supported.
  3. The worker has free capacity.
- Among eligible workers, pick the least-loaded *(proposed)*.
- If no worker is eligible, the execution stays `queued`, and the UI shows why ("no worker with label zone=dmz").
- Queue ordering is global FIFO. There are no priority levels in v1 (D-033).
- Concurrency limits (D-033): an execution is only eligible for dispatch while its project's `max_concurrent` and its job's `max_concurrent` (both optional, unlimited by default) aren't reached. Executions held back by a limit stay `queued`, and the UI shows the reason ("project limit 5/5 reached"). They don't block unrelated executions behind them.
- System executions (inventory sync) don't count toward project limits *(proposed)*.

## Worker protocol (gRPC, D-013)

The worker always initiates the connection to the server, using mTLS.

| RPC | Direction | Purpose |
|-----|-----------|---------|
| `Enroll` | W→S | One-time: join token + CSR → signed client certificate (D-040). Plain TLS, server verified via the CA fingerprint |
| `RenewCertificate` | W→S | New CSR → fresh certificate, over the existing mTLS session |
| `Register` | W→S | Announce name, labels, capabilities, capacity, version. Returns a worker ID |
| `Session` (bidi stream) | W↔S | Heartbeats, lease offers, accept/reject, cancel signals |
| `GetExecutionPlan` | W→S | Fetch the job snapshot, the resolved node list and credential material for a leased execution |
| `StreamLogs` (client stream) | W→S | Ordered log chunks `{seq, ts, step, node, stream(stdout/stderr/system), data}` |
| `ReportResult` | W→S | Step and node results and the final status |

- Worker identity (D-040). See [Worker enrollment](#worker-enrollment-d-040).
- Secrets are sent only for the leased execution, held in memory, and written to the per-execution workspace with mode `0600` when a tool needs a file. The workspace is wiped on completion.
- Log delivery is at least once with sequence numbers. The server de-duplicates.
- Disconnects (D-052): if the connection is lost mid-execution, the worker **keeps running**.
  - Logs and results are buffered to `<data_dir>/buffer/<exec-id>/`, capped at 512 MiB per execution. Past the cap, further output is dropped and a truncation marker is recorded. Step and node results are always kept.
  - Buffered data is flushed in sequence on reconnect. The server de-duplicates by `seq`.
  - The server shows the execution as `running` with a "worker disconnected" flag. If the worker doesn't reconnect within the heartbeat grace period (default `5m`), the execution becomes `lost`, which may trigger an opt-in retry (D-037).
  - If a worker reconnects after its execution was marked `lost`, the buffered logs are still accepted and appended, and the late final result is recorded as an annotation. The status stays `lost` *(proposed)*.
  - Cancel requests can't reach a disconnected worker. They are delivered on reconnect, and step and job timeouts are still enforced locally.

## Worker enrollment (D-040)

1. An admin creates a **join token** in the UI or with `command-control worker token create [--uses N] [--ttl 1h] [--labels zone=dmz]`. The token is shown once and stored hashed. It is short-lived (default TTL 1h *(proposed)*), single-use by default, or multi-use for autoscaling groups.
2. On first start the worker generates a key pair locally and calls `Enroll(join_token, CSR)` over TLS. It verifies the server through the CA fingerprint embedded in the token (`<secret>.<ca-sha256>`, in the style of k3s and kubeadm), so it isn't trust-on-first-use.
3. The server validates the token and issues a client certificate signed by its **built-in CA**, with the worker ID in the subject. The worker stores its key and certificate in `data_dir`. The private key never leaves the worker.
4. All further connections use mTLS with that certificate. Labels pinned in the token can't be overridden by the worker *(proposed)*.
5. **Renewal:** certificates are short-lived (default 30 days *(proposed)*), and the worker renews automatically over its existing mTLS session at 2/3 of the lifetime.
6. **Revocation:** an admin revokes a worker in the UI. The server rejects its certificate serial immediately (a deny list checked on every connection), and the worker's active session is closed. Its running executions become `lost`.
7. **Built-in CA:** generated on first server start. The CA key is stored **encrypted with the master key in the DB**, so all server replicas share it *(proposed)*. File-based `grpc.ca.cert_file`/`key_file` overrides it. Bring-your-own-PKI is not in v1.

## Shutdown and recovery (D-077)

- On shutdown a worker stops taking work and gives running executions `drain_timeout` (default 30s) to finish, then cancels them ("canceled: the worker shut down…").
- On startup, standalone mode marks anything its embedded worker was running as `lost`.
- In plain `server` mode there is no embedded worker: executions stay `queued` (the UI says "Waiting for a worker…") until remote workers exist (milestone 6).

## Executor interface

Node-scoped steps run through an `Executor` interface, so Windows (D-035) and possibly agent executors can be added in v2 without touching the runner. The node's `transport` attribute (`ssh` default, later `winrm`) selects the executor, and the step's `shell` (`sh` default, later `powershell`) selects the command wrapping, quoting rules (D-025 needs a PowerShell variant) and script upload method.

```go
type Executor interface {
    Connect(ctx context.Context, node Node, cred Credential, hk HostKeyPolicy) (Session, error)
}
type Session interface {
    Run(ctx context.Context, cmd Command, out OutputSink) (exitCode int, err error)
    Upload(ctx context.Context, path string, r io.Reader, mode fs.FileMode) error
    Close() error
}
```

## SSH executor

- Uses `golang.org/x/crypto/ssh` *(proposed)*.
- Supports key and password auth, with key passphrases.
- Become/sudo: via credential fields (`become_method`, `become_password`) *(proposed)*.
- Host key verification (D-020), with the policy set per inventory (`host_key_policy`):
  - `tofu` (default): on first contact the presented key is accepted and reported back to the server, which stores it in `known_host_keys` (keyed by hostname and port). Later mismatches fail that node with a clear "host key changed" error.
  - `strict`: only keys that were loaded ahead of time are accepted (through the UI/API, a node's `host_key` field in YAML, or a known_hosts file in a repo). Unknown hosts fail.
  - `insecure`: no verification. Each execution logs a warning, and the inventory shows a warning badge.
  - Known keys for the target nodes are delivered in the execution plan. If two concurrent first contacts race, the first stored key wins and the other is treated as a mismatch.
  - A `project-admin` can accept a changed key in the UI. This is audit-logged.
- Script steps take three execs (D-075): upload with `cat` into a `mktemp` file as the login user, run it (possibly escalated), and remove it as the login user, even after a failure or cancel.
- Become with sudo (D-048): `sudo -S -p '' -u <user> -- sh -c 'exec </dev/null; …'` with the become password on stdin (`sudo -n` without one). `exec </dev/null` keeps the password from reaching the command if sudo didn't need it.
- Every command runs through `sh -c '…'`, whatever the user's login shell, prefixed with `export COMMAND_CONTROL_*=…` (TPL-9).
- Cancellation sends SIGTERM over the channel, then closes the session after 5s (servers without signal support only see the close).
- Connections may be pooled for each node within an execution (multiple steps reuse one connection).
- Each node's output is tagged with the node name. Exit codes are captured per node.
- The worker scans stdout for `::set-output` marker lines (D-022), strips them from the log stream, and reports captured outputs alongside step and node results.

## Ansible runner (D-005)

- **Runtime selection (D-028):** an Ansible step's `runtime` is `auto` (default) | `host` | `container`.
  - `auto` uses the host's `ansible-playbook` if it is on PATH. Otherwise it uses a container with the step's `image`, or, if none is set, the worker's `ansible.default_image`.
  - The default EE image is built from `ee/` and published by CI as `ghcr.io/samkirsch10/command-control-ee:latest` and `:<version>` (D-039). It contains `ansible-core`, OpenSSH, `sshpass`, git and rsync. Collections go in images built on top of it.
  - A worker with neither Ansible nor a container runtime fails Ansible steps with "this worker can't run Ansible: install ansible-core, or docker/podman for execution environments". Advertising capabilities, so the dispatcher skips such workers, comes with remote workers.
  - This applies in every mode. In standalone mode it means Ansible works on any machine with ansible-core, podman or docker.
- **Workspace:** each run gets a private 0700 directory under the worker's `data_dir/runs`, removed afterwards. It holds the generated inventory, extra vars, key files, vault password files and the callback plugin.
- **Host runtime:** `ansible-playbook` from the worker's PATH, run in the playbook's directory, so that `ansible.cfg`, `roles/` and `group_vars/` next to it apply. OpenSSH control sockets go in a short directory under `/tmp` (socket paths are limited to about 100 bytes), and the persistent connections are closed after the run.
- **Container runtime (D-023):** the worker shells out to a container CLI. There is no SDK dependency.
  - Worker config `container_runtime: auto | podman | docker | nerdctl`. `auto` looks for `podman`, then `docker`, on PATH, then in Docker Desktop's install locations.
  - Invocation shape: `<rt> run --rm --name command-control-<exec-id>-<step>-<try> --pull <policy> [--network <n>] [--user <uid>:0] -v <workspace>:/runner -v <playbook dir>:/runner/project:ro -w /runner/project <image> ansible-playbook …`.
  - Docker and nerdctl run the container as the worker's UID with group 0, so the 0600 workspace files are readable. The image's entrypoint adds a passwd entry for that UID, which OpenSSH needs. Rootless Podman maps the worker's user to root and gets no `--user`.
  - Control sockets live in the container's `/tmp`, not the bind mount (Docker Desktop's mounts can't hold sockets).
  - The pull policy is set per step: `always | missing | never` (default `missing`). Private registries use a `registry` credential, applied through a per-run auth file (`DOCKER_CONFIG` or `REGISTRY_AUTH_FILE`), never through a global `login`.
  - Cancellation runs `<rt> stop -t 10 <name>`, then kills the CLI process.
  - The `:Z` relabel is only applied where SELinux is detected.
- **Inventory:** the worker generates a JSON inventory from the resolved nodes. Node attributes become host variables, node tags become groups (sanitized to valid group names), and `ansible_host`, `ansible_port`, `ansible_user` and the credential come from the effective connection settings. Inventories from Git pass through unchanged (milestone 7).
- **Host keys (D-020):** each node's `ansible_ssh_common_args` carries the inventory's policy: a generated `known_hosts` with `StrictHostKeyChecking=accept-new` for `tofu`, `=yes` for `strict`, and no checking for `insecure`. Keys OpenSSH learns during the run are recorded like the SSH executor's, and later steps of the same execution trust them.
- **Credentials:** SSH keys are written as files (decrypted if they have a passphrase). Passwords become `ansible_password`, which needs `sshpass` on the controller (it is in the default EE). Vault credentials become `--vault-password-file` or `--vault-id <id>@<file>`. All secret values are masked in output.
- **Structured events:** an embedded callback plugin (`command_control`) writes task results and the play recap as JSON lines next to the normal output. Per-node step status comes from the recap: failures or unreachable means `failed`. `set_stats` data becomes step outputs (OUT-5). If ansible-playbook dies before the recap, a non-zero exit fails every node. Showing per-task results in the UI is a later addition.
- **Output attribution:** a run for several nodes is one stream, so the worker tags lines for the node filter (UI-4): a host result line (`ok: [web-01]`, `fatal: [web-02]: …`) and the indented lines that continue it belong to that host, as does its PLAY RECAP row. Headers, warnings, `[ERROR]` blocks and blank lines belong to no node. A run for a single node (node-first order) tags everything with that node.
- **Retries:** `on_error: retry` re-runs the playbook only on the nodes that failed.

## System executions

Some internal work runs on workers as executions of `kind: system`. They are visible in an admin view but not in the project history *(proposed)*.
- **Inventory sync** (D-024, D-029): runs `ansible-inventory -i <file> --list` in a workspace with the repo checked out at the synced commit, and returns the JSON to the server. For `ansible-file` inventories, `ANSIBLE_INVENTORY_ENABLED=ini,yaml` is set. For `ansible-plugin` inventories, the configured plugin is enabled and credentials are injected as environment variables. Runtime selection follows the same `auto` rules as Ansible steps. See [inventory.md](inventory.md#ansible-inventory-files).

Execution kinds: `job` | `adhoc` | `system`.

## Workspace

Each execution gets `<data-dir>/work/<execution-id>/` containing the repo checkout (a shallow clone at the synced commit), the rendered inventory and credential files. The directory is removed afterwards, whatever the outcome.
