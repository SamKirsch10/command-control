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
- Host key verification policy is open (Q-005): strict known_hosts, trust on first use (TOFU) stored in the DB, or disabled per inventory.
- Scripts are uploaded over SFTP or `cat > file` to a temp path, run, then removed.
- Connections may be pooled for each node within an execution (multiple steps reuse one connection).
- Each node's output is tagged with the node name. Exit codes are captured per node.

## Ansible runner (D-005)

- **Host runtime:** `ansible-playbook` from the worker's PATH, run in the execution workspace.
- **Container runtime:** runs the configured image through Docker or Podman. The workspace is bind-mounted in and the network is the host's or configurable. Container runtime support is open (Q-006).
- The worker generates an inventory file from the resolved node list (node attributes become host vars), or passes the original Ansible inventory file when the inventory came from Git.
- Credentials are materialized as an SSH key file, a vault password file and a become password, all passed to Ansible.
- Structured events: a JSON callback plugin is used *(proposed)*, so the UI can show per-task and per-host results, not just raw text.
- Ansible's exit codes map to execution status (0 = success, 2 = host failures, 4 = unreachable, and so on).

## Workspace

Each execution gets `<data-dir>/work/<execution-id>/` containing the repo checkout (a shallow clone at the synced commit), the rendered inventory and credential files. The directory is removed afterwards, whatever the outcome.
