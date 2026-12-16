# Native application authorization

This package is the execution-machine side of the Agent Applications feature.
The caller must authorize the operator and fence the current Agent, runtime,
daemon and binding revision before dispatching a command or preparing a task.

Figma defaults to an installed Claude Code connector on the execution machine. The execution CLI is a
separate choice: Codex, Claude, OpenCode, Pi and other runtimes can consume the
same authorized connector on the same daemon. Connector registration and daemon capability advertisement are independent of OS and CPU architecture. OpenCode connector accounts are
also supported. Pi does not register with Figma itself. Existing direct Codex
accounts keep their original runtime scope. Older daemons receive tasks without applications they cannot support, with an availability warning. This package receives an explicitly
resolved authorizer executable; it does not search the user's PATH.

## Authorization

`Manager.Handle` supports `connect_start`, `connect_poll`, `connect_callback`,
`catalog` and `disconnect`. The lifecycle is `pending`,
`awaiting_authorization`, then `connected` or a terminal error. Login runs in a
dedicated native home scoped by runtime, provider, Agent, plugin and account.

Each login first runs in an operation-specific staging home. It does not copy
the durable OAuth store: even a cancelled login must not rotate the old grant's
refresh token. Discovery must succeed before credentials and catalog are
published under the account lock. A commit journal makes partial publication
fail closed, and a bounded previous-grant snapshot permits compensation.

A `disconnect` carrying `OperationID` cancels only that operation. It can
compensate a published grant only while the grant marker still names that
operation. A cancelled reauthorization restores the previous grant and clears
its compensation owner; delayed cleanup cannot delete a newer or restored
grant. Only `disconnect` with an empty operation ID disconnects the account.

Codex uses `mcpServer/oauth/login`; Claude uses its stream-JSON MCP control
protocol, and OpenCode uses its private native HTTP control API. Only
the adapter's exact authorization host/path, resource and a valid callback are
accepted. The native client performs registration, PKCE and token exchange with
its own identity. No client identifier from another application is supplied.

When `OAuthRedirectURI` is supplied, the host must construct it from trusted
deployment configuration. It validates the target and forwards the callback to
the original native listener (Codex) or callback control API (Claude/OpenCode).
The authenticated poll rechecks permissions before publishing the account.
Runtime validation binds origin, path and state to the original operation.
Uncertain delivery keeps the operation pending; a logged-in operator can
retry the same canonical callback without storing the authorization code.
Codes and tokens never enter logs, process arguments, reports or task payloads.

The platform callback accepts `/callback` and the opaque `/callback/<nativeID>` suffix issued by newer Codex clients. The configured origin stays fixed; encoded paths, traversal and additional path segments are rejected. Forwarding preserves the exact native-issued path. Local Docker verification accepted `http://127.0.0.1:18278/callback`; macOS verification also completed a real suffixed Codex callback. The tested API subpath and an example
non-loopback HTTPS callback were rejected by the native authorization flow.
Support for a real production HTTPS origin still requires provider validation;
the existence of a native override setting does not grant provider admission.

## Task credentials and refresh

Claude and OpenCode use `nativeAccountDriver` strategies. Their native helpers
own registration, account state and refresh in private scratch directories.
Model processes keep their ordinary HOME, XDG roots and model configuration.
The task retains its execution runtime and provider as authorization fences,
and carries separate `authorization_runtime_id` / `authorization_provider`
references to the original connector scope. Only the same Agent, owner and
daemon can reuse that scope. Model processes receive a task-lifetime loopback
MCP endpoint, which advertises only the
selected tools and rejects every unselected tool call. An empty selection exposes
no tools. Claude executes through its native `mcp_call`; OpenCode's native API
does not expose raw tool calls, so its driver uses the native-managed account
token only against the fixed official MCP endpoint. A 401 refresh is delegated
back to OpenCode before one retry. Long-lived credentials never enter the model
task configuration.

Native MCP adapters project that endpoint into the execution CLI's existing
Multica MCP configuration. Other runtimes and custom execution profiles use
`multica app list`, `multica app tools`, and `multica app call`. These commands
read the task identity and a private, temporary connection file, with no owner
profile fallback. Both paths enforce the same tool selection and lifecycle.

`nativeAccountLease` holds the account lock through helper shutdown, final
credential export, durable write-back and scratch removal. All native helpers
own their complete process tree. Failed shutdown or write-back keeps the journal
and blocks subsequent use. A pending login must not reconnect or start another
OAuth flow during catalog polling, because that can replace PKCE state.

For Codex, `AcquireTask` checks a persisted account catalog and the explicitly selected
tools, takes an account-scoped OS lock, and materializes only that account's
native credential entries in the task's `CODEX_HOME`. The returned MCP fragment
restricts `enabled_tools`. Multiple plugin leases must be acquired in a stable
plugin/account order.

Both direct and managed capability versions require the backend-persisted `GrantID`
to equal the durable native marker before credentials are read. A native login
can complete before its backend binding update; the previous DB snapshot must
not use that replacement external account. Catalog reports the durable grant
ID rather than generating or adopting an operation ID. An empty ID is accepted
only for an existing unmarked direct Codex scope.

The lease spans the entire native task. `Close` writes refreshed native
credentials back under the same lock, removes the completed task's credential
entries, and releases the lock. Other plugin entries in the task store are
preserved. A file symlink alone would be insufficient because native clients
can replace the credential file atomically.

An unfinished `active-task.json` journal fails closed with
`credential_recovery_required`; it is never silently cleared. A released OS lock
does not establish that an orphaned native CLI has stopped. After a crash, the
operator must stop the old execution before recovering its latest credential
store locally, or create a separately authorized account. There is deliberately
no remote automatic-recovery endpoint.
An unfinished `grant-commit.json` likewise blocks catalog, task use and destructive
cleanup until the interrupted publication is resolved.

Disconnecting an actively leased account returns `busy`; a caller must not
erase its backend binding or report successful revocation. Native authorization
processes can be cancelled and their directory removed after they stop. Runtime
machine changes never cause credential migration. Switching the execution CLI
on the same daemon reuses the original managed scope without copying it.

## Verification

Default tests use only the compiled test executable as a fake native client and
local callback listeners. They do not discover installed CLIs or access an
account. They cover callback state/scope, platform-to-loopback delivery, duplicate
operations, account locks, refresh write-back, stale-journal rejection, and
runtime/tool isolation.

Real tests are gated by `agentintegration` and
`MULTICA_RUN_REAL_AGENT_SMOKE=1`. Set `MULTICA_CODEX_EXECUTABLE` explicitly.
`TestNativeCodexAuthorizationProtocol` verifies native login URL creation without
approving an account; `TestNativeCodexPlatformRedirectProtocol` verifies the
platform callback configuration. `TestNativeCodexExistingAccountCatalog` also
requires the intentionally authorized `MULTICA_FIGMA_NATIVE_HOME` and lists
tools/resources without a model turn.

Native Windows npm launchers use the existing PowerShell stdin-preserving path. Claude MCP configuration travels in a private file so launcher quoting cannot corrupt its JSON. Windows application-data roots are scoped to the connection alongside HOME and XDG roots. macOS native Claude authorization passed real Figma browser consent and grant restoration after Manager restart. Native refresh also passed an isolated synthetic OAuth server. On macOS, Claude retains the OS user HOME and username needed by Security.framework while both configuration and secure-storage directories are explicitly scoped. Only the native hashed Keychain item for that scope is read. After the native writer exits, its latest MCP grant is filtered into the private file and the ephemeral scoped Keychain item is removed. Export or cleanup failures require credential recovery. Windows validation includes cross-compilation; real Windows OAuth remains an environment-specific verification step.
