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
   │                         └─ worker lost ──> lost  (proposed: no auto-retry once running)
   └─ cancel ──> canceled
```

- EXE-1: State transitions MUST be persisted atomically, and only the forward transitions shown above are allowed.
- EXE-2: An execution that a worker has accepted but not started MAY be re-dispatched when its lease expires.
- EXE-3: An execution that was `running` when its worker disappeared MUST be marked `lost` and not re-run automatically, because steps may not be idempotent *(proposed)*.
- EXE-4: Cancellation MUST reach the worker within a few seconds. The worker sends SIGTERM to remote and local processes, then SIGKILL after a grace period.
- EXE-5: Timeouts (per step and per job) MUST be enforced on the worker and double-checked by the server.

## Dispatch

- The dispatcher matches a queued execution to a worker on these criteria:
  1. `worker_selector` labels on the job are a subset of the worker's labels.
  2. The required capabilities (`ssh`, `ansible-host`, `ansible-container`) are supported.
  3. The worker has free capacity.
- Among eligible workers, pick the least-loaded *(proposed)*.
- If no worker is eligible, the execution stays `queued`, and the UI shows why ("no worker with label zone=dmz").
- Queue ordering is FIFO per priority. Priority is open (Q-008).

## Worker protocol (gRPC, D-013)

The worker always initiates the connection to the server, using mTLS.

| RPC | Direction | Purpose |
|-----|-----------|---------|
| `Register` | W→S | Announce name, labels, capabilities, capacity, version. Returns a worker ID |
| `Session` (bidi stream) | W↔S | Heartbeats, lease offers, accept/reject, cancel signals |
| `GetExecutionPlan` | W→S | Fetch the job snapshot, the resolved node list and credential material for a leased execution |
| `StreamLogs` (client stream) | W→S | Ordered log chunks `{seq, ts, step, node, stream(stdout/stderr/system), data}` |
| `ReportResult` | W→S | Step and node results and the final status |

- Workers enroll with a one-time **join token**, which is exchanged for a client certificate *(proposed)*. The server acts as the CA, or the operator brings their own.
- Secrets are sent only for the leased execution, held in memory, and written to the per-execution workspace with mode `0600` when a tool needs a file. The workspace is wiped on completion.
- Log delivery is at least once with sequence numbers. The server de-duplicates.
- If the connection is lost mid-execution, the worker keeps running, buffers logs to local disk up to a limit, and resumes streaming after it reconnects *(proposed)*.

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
- Scripts are uploaded over SFTP or `cat > file` to a temp path, run, then removed.
- Connections may be pooled for each node within an execution (multiple steps reuse one connection).
- Each node's output is tagged with the node name. Exit codes are captured per node.
- The worker scans stdout for `::set-output` marker lines (D-022), strips them from the log stream, and reports captured outputs alongside step and node results.

## Ansible runner (D-005)

- **Runtime selection (D-028):** an Ansible step's `runtime` is `auto` (default) | `host` | `container`.
  - `auto` uses the host's `ansible-playbook` if the worker has `ansible-host`. Otherwise it uses a container with the step's `image`, or, if none is set, the **default execution environment** image.
  - The default EE image is published by the project and versioned with the release, for example `<registry>/command-control-ee:<version>` (registry TBD). It contains `ansible-core` plus a small set of common collections (`ansible.posix`, `community.general`) *(proposed)*. The worker config can override it.
  - A worker with neither Ansible on PATH nor a container runtime does **not** advertise Ansible capabilities. The UI explains why queued Ansible work isn't being picked up ("no worker can run Ansible: install ansible-core or podman/docker").
  - This applies in every mode. In standalone mode it means Ansible works out of the box on any machine with podman or docker.
- **Host runtime:** `ansible-playbook` from the worker's PATH, run in the execution workspace.
- **Container runtime (D-023):** the worker shells out to a container CLI. There is no SDK dependency.
  - Worker config `container_runtime: auto | podman | docker | nerdctl`. `auto` looks for `podman`, then `docker`, on PATH *(proposed order)*. The worker advertises the `ansible-container` capability only when a runtime is found.
  - Invocation shape: `<rt> run --rm --name command-control-<exec-id> --network host -v <workspace>:/runner:Z -w /runner <image> ansible-playbook …` *(proposed)*.
  - The pull policy is set per step: `always | missing | never` (default `missing`). Private registries use a `registry` credential, applied through a per-execution auth file, never through a global `login`.
  - Cancellation runs `<rt> stop -t <grace> command-control-<exec-id>`, then `kill`.
  - Rootless Podman is supported. The `:Z` relabel is only applied where SELinux is detected.
- The worker generates an inventory file from the resolved node list (node attributes become host vars), or passes the original Ansible inventory file when the inventory came from Git.
- Credentials are materialized as an SSH key file, a vault password file and a become password, all passed to Ansible.
- Structured events: a JSON callback plugin is used *(proposed)*, so the UI can show per-task and per-host results, not just raw text.
- Ansible's exit codes map to execution status (0 = success, 2 = host failures, 4 = unreachable, and so on).

## System executions

Some internal work runs on workers as executions of `kind: system`. They are visible in an admin view but not in the project history *(proposed)*.
- **Inventory sync** (D-024, D-029): runs `ansible-inventory -i <file> --list` in a workspace with the repo checked out at the synced commit, and returns the JSON to the server. For `ansible-file` inventories, `ANSIBLE_INVENTORY_ENABLED=ini,yaml` is set. For `ansible-plugin` inventories, the configured plugin is enabled and credentials are injected as environment variables. Runtime selection follows the same `auto` rules as Ansible steps. See [inventory.md](inventory.md#ansible-inventory-files).

Execution kinds: `job` | `adhoc` | `system`.

## Workspace

Each execution gets `<data-dir>/work/<execution-id>/` containing the repo checkout (a shallow clone at the synced commit), the rendered inventory and credential files. The directory is removed afterwards, whatever the outcome.
