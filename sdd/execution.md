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
- EXE-6: When a job execution finishes, the server evaluates its declared outputs (D-026) and then its chain rules (D-092), and writes what they did (absent outputs, started runs, "chain trigger failed: …") as `[command-control]` lines at the end of its output, before the output is closed.

## Dispatch

*Implemented in milestone 4 as a claim model (D-072):* a worker asks for work, and the engine picks the oldest queued execution that passes the job's concurrency limits, then marks it `dispatched` with a conditional update (`WHERE status = 'queued'`), so it can never be dispatched twice. It builds the plan (resolved nodes, effective settings, decrypted credentials, secret option values, trusted host keys) and records the target nodes. Plan errors (missing inventory, no matching nodes) fail the execution with a message in its output. The embedded worker claims through an in-process gateway; remote workers make the same claim through the worker gateway (D-083).

- The dispatcher matches a queued execution to a worker on these criteria:
  1. `worker_selector` labels on the job are a subset of the worker's labels. Every worker also has the built-in label `worker=<its name>`, so `worker_selector: {worker: dmz-1}` picks one worker (D-086).
  2. The required capabilities (`ssh`, `ansible-host`, `ansible-container`) are supported.
  3. The worker has free capacity.
- Workers pull: each free slot asks for work, and the first eligible worker to ask gets the oldest eligible execution. There is no least-loaded placement.
- Required capabilities come from the steps: command and script steps need `ssh`, Ansible steps `ansible-host` or `ansible-container` by runtime (`auto` accepts either). Workers detect theirs at startup (`ansible-playbook` on PATH, a container CLI).
- If no connected worker is eligible, the execution stays `queued`, and the execution view says why ("no connected worker can run it: no label zone=dmz").
- Queue ordering is global FIFO. There are no priority levels in v1 (D-033).
- Concurrency limits (D-033): an execution is only eligible for dispatch while its job's `max_concurrent` (optional, unlimited by default) isn't reached *(project-level `max_concurrent` is not yet implemented on `main`)*. Executions held back by a limit stay `queued`, and the UI shows the reason. They don't block unrelated executions behind them.
- System executions (inventory sync) don't count toward concurrency limits.

## Worker protocol (gRPC, D-013)

The worker always initiates the connection to the server, using mTLS. The contract is `api/proto/commandcontrol/worker/v1/worker.proto` (D-083).

| RPC | Direction | Purpose |
|-----|-----------|---------|
| `Enroll` | W→S | One-time: join token + CSR → signed client certificate (D-040). Plain TLS, server verified through the CA fingerprint in the token |
| `RenewCertificate` | W→S | New CSR → fresh certificate, over mTLS |
| `Register` | W→S | Labels, capabilities, capacity, version, and the executions it is still running. Returns the effective labels. Executions assigned to the worker that it doesn't list are marked `lost` (it restarted) |
| `Session` (bidi stream) | W↔S | Worker: heartbeats (with running executions) and work requests, one per free slot. Server: leases (carrying the execution plan) and cancel signals |
| `Report` | W→S | One progress event: started, node status, step result, output batch `{seq, ts, step, node, stream, data}`, learned host key, finished |
| `FetchSnapshot` | W→S | Streams a gzipped tar of a pinned repository commit (D-087) |
| `StepAction` | W→S | Executes or polls a server-side `job`, `sync`, or `refresh` step action (D-111) |

- Every call except `Enroll` needs a client certificate. The server looks the worker up by the ID in it on every call and refuses deleted or revoked workers.
- A lease is confirmed by the `started` report. If no confirmation arrives within `grpc.lease_timeout` (default 1m), the execution is queued again (EXE-2), and a late `started` is refused, so the worker drops it. The worker confirms synchronously and never runs an execution it couldn't confirm.
- Secrets are sent only for the leased execution, held in memory, and written to the per-execution workspace with mode `0600` when a tool needs a file. The workspace is wiped on completion.
- Reports are delivered in order and at least once. The server de-duplicates output by `seq`, and results are upserts.
- Disconnects (D-052, D-085): if the connection is lost mid-execution, the worker **keeps running**.
  - Every report goes to `<data_dir>/buffer/<exec-id>/events.jsonl` first, and a sender delivers it, retrying with backoff while the server is unreachable. Delivered entries are compacted away. Undelivered output is capped at 512 MiB per execution; past the cap, output is dropped and a truncation marker is recorded. Results are always kept.
  - An execution counts as running (in heartbeats and `Register`) until its reports are delivered, so a reconnect never makes the server mark it lost.
  - Buffers left by a worker restart are delivered before the worker registers.
  - The server shows the execution as `running` with "worker disconnected". If the worker doesn't reconnect within `grpc.heartbeat_grace` (default 5m, counted from no earlier than the server's own start), the execution becomes `lost`, which may trigger an opt-in retry (D-037).
  - If a worker reconnects after its execution was marked `lost`, the buffered output is still appended, and the late final result is recorded as a note. The status stays `lost`; the output is finalized then.
  - Cancel requests can't reach a disconnected worker. They are delivered on reconnect (the server checks the executions listed in heartbeats), and step and job timeouts are still enforced locally.

## Worker enrollment (D-040)

1. An admin creates a **join token** on the Workers page, through the API, or with `command-control worker token create [--uses N] [--ttl 1h] [--labels zone=dmz]` (D-084). The token is shown once and only its hash is stored. The default lifetime is 1h (at most 30 days), single use by default, `--uses 0` for unlimited (autoscaling groups).
2. On first start the worker generates an ECDSA key locally and calls `Enroll(join_token, CSR, name)` over TLS. It verifies the server through the CA fingerprint embedded in the token, so it isn't trust-on-first-use.
3. The server checks the token (hash, expiry, uses, revocation), refuses a name that is already enrolled, and issues a client certificate signed by its **built-in CA**, with the worker ID in a URI SAN. The worker stores the certificate and key together in `data_dir/worker.pem` (0600) and the CA in `ca.crt`. The private key never leaves the worker.
4. All further connections use mTLS with that certificate. Workers check the server's certificate against the stored CA and its server identity, not a host name (D-084). Labels pinned in the token override the worker's own.
5. **Renewal:** certificates last `grpc.worker_cert_ttl` (default 30 days), and the worker renews at 2/3 of the lifetime with a new key, replacing `worker.pem` atomically.
6. **Revocation:** an admin revokes a worker on the Workers page or through the API. The server refuses its certificate from then on (checked on every call, so no serial deny list is needed), closes its session, and marks its executions `lost`. **Delete** revokes and removes the worker, so the name can be enrolled again.
7. **Built-in CA:** generated on first server start (ECDSA, 10 years). The certificate is the `worker_ca.cert` setting and the key the `worker_ca.key` setting, sealed with the master key and included in `admin secrets rewrap`, so all server replicas share it. `grpc.ca.cert_file`/`key_file` override it (the server still signs worker certificates from that CA; full external PKI is not in v1).

## Shutdown and recovery (D-077)

- On shutdown a worker stops taking work and gives running executions `drain_timeout` (default 30s) to finish, then cancels them ("canceled: the worker shut down…").
- On startup, standalone mode marks anything its embedded worker was running as `lost`.
- In plain `server` mode there is no embedded worker: executions stay `queued` (the UI says "Waiting for a worker…" and why) until a remote worker that can run them connects.
- A remote worker that restarts registers with what it still runs (nothing, after a restart), so the server marks the rest `lost` right away instead of after the grace period.
- On shutdown, a remote worker keeps its connection until running executions have drained, then gives buffered reports 10s; anything left is delivered on its next start.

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
- **Credentials:** a step's or inventory's first vault credential also becomes `ANSIBLE_VAULT_PASSWORD_FILE`, overriding a repository `ansible.cfg` that points at an uncommitted password file. SSH keys are written as files (decrypted if they have a passphrase). Passwords become `ansible_password`, which needs `sshpass` on the controller (it is in the default EE). Vault credentials become `--vault-password-file` or `--vault-id <id>@<file>`. All secret values are masked in output.
- **Structured events:** an embedded callback plugin (`command_control`) writes task results and the play recap as JSON lines next to the normal output. Per-node step status comes from the recap: failures or unreachable means `failed`. `set_stats` data becomes step outputs (OUT-5). If ansible-playbook dies before the recap, a non-zero exit fails every node. Showing per-task results in the UI is a later addition.
- **Output attribution:** a run for several nodes is one stream, so the worker tags lines for the node filter (UI-4): a host result line (`ok: [web-01]`, `fatal: [web-02]: …`) and the indented lines that continue it belong to that host, as does its PLAY RECAP row. Headers, warnings, `[ERROR]` blocks and blank lines belong to no node. A run for a single node (node-first order) tags everything with that node.
- **Retries:** `on_error: retry` re-runs the playbook only on the nodes that failed.

## System executions

Some internal work runs on workers as executions of `kind: system`. They appear in the project's history (as `inventory/<name>`), with their output, so a failed sync can be read like any run. Their spec carries an internal `inventory_sync` task, so they use the same queue, leases, eligibility (by runtime capability and the inventory's `worker_selector`) and lost handling as jobs (D-088).
- **Inventory sync** (D-024, D-029): runs `ansible-inventory -i <file> --list` in a workspace with the repo checked out at the synced commit, and returns the JSON to the server. For `ansible-file` inventories, `ANSIBLE_INVENTORY_ENABLED=ini,yaml` is set. For `ansible-plugin` inventories, the configured plugin is enabled and credentials are injected as environment variables. Runtime selection follows the same `auto` rules as Ansible steps. See [inventory.md](inventory.md#ansible-inventory-files).

Execution kinds: `job` | `adhoc` | `system`.

## Workspace

Each Ansible step or inventory sync gets a private directory under `<data_dir>/runs/<execution-id>/` with the rendered inventory, credential files and plugin config. It is removed afterwards, whatever the outcome. Repository content is unpacked once per commit into `<data_dir>/repos/<repository-id>-<commit>/` (regular files only; the 20 most recently used commits are kept) and shared read-only by executions.
