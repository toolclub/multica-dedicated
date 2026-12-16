# Agent applications: ownership and extension boundaries

Seeyon-only integration code lives here. Community handlers and daemon entry
points retain authentication, payload conversion and feature calls only.

| Location | Owns | Must not own |
| --- | --- | --- |
| `catalog/plugins/*.json` | Code-reviewed application metadata, endpoint, OAuth policy, default/fallback authorizers, pinned skills, task instructions | Tokens, arbitrary user URLs, runtime task state |
| `catalog/connectors.json` | Authorization client IDs used internally, display names, executable names, OS-specific install help | Provider OAuth client IDs/secrets or model credentials |
| `catalog/*.go` | Registry validation, manifest loading, per-application capability names | Network access or credential storage |
| `resources/<app>/<revision>/` | Vendored skill body/support files and provenance; embedded in the binary | Runtime downloads or workspace-wide skill installation |
| `resources.go`, `skills.go` | Offline resource loading and manifest/content validation | Provider authentication |
| `service.go`, `service_types.go`, `store.go` | Agent/account bindings, tool grants, CAS revisions and view state | Native process management |
| `authorization_start.go`, `authorization_poll.go`, `http.go`, `command_queue.go` | Ephemeral OAuth operations, authenticated polling, callback dispatch | Durable tokens or unverified callback destinations |
| `task_policy.go`, `warnings.go`, `removal.go` | Optional-application degradation, structured execution warnings, explicit server-only removal | Bypassing task execution leases, granting stale tools |
| `runtime/` | Native clients, private credential scopes, locks, refresh journals and bounded task tool brokers | Platform membership or workspace ownership decisions |
| `taskbridge/`, `cli/` | Task-scoped application tool commands and broker configuration | Global MCP configuration or global credentials |
| `callbackurl/` | Bounded loopback redirect matching | Registration or permission decisions |
| `docs/` | Behavior, support boundaries and validation | Secrets or operational credentials |

The matching UI is under `packages/core/seeyon/agentapps/` (schemas, API, Query,
generated catalog) and `packages/views/seeyon/agentapps/` (components and platform
adapter). Desktop callbacks live in `apps/desktop/src/main/seeyon/agentapps/`;
preload/main entry files only register the IPC interface.

## Adding an application

1. Add one reviewed manifest under `catalog/plugins/`. Reuse an existing native
   connector where its actual MCP/authentication protocol is compatible. Provider
   registration admission must be verified; supporting MCP does not grant OAuth
   registration permission.
2. Vendor any declared skills at the pinned revision under `resources/`, retain
   available notices and record upstream source/revision/archive digest. A tool-only
   application declares an empty skill list. Never fetch resources at task claim.
3. Run `pnpm generate:agent-apps`. The generated desktop authorization allowlist
   comes from these manifests; `pnpm typecheck` checks it is current.
4. The daemon advertises `seeyon-agent-app:<id>` plus an exact application version/resource revision capability. Task claim checks the requesting client header as well as registered metadata. New applications must not set
   `legacy_connector_support`: that exception is only for previously shipped
   Figma clients. Unknown applications are omitted with an upgrade warning.
5. Add synthetic tests for authorization policy, zero-skill operation, isolation,
   unavailable application degradation, and actual provider-authorized smoke tests.
6. Ship matching backend, CLI and desktop artifacts when daemon behavior/catalog
   changes. No dynamic loading of arbitrary server-supplied executables or URLs.

## Operational limits

- Active authorization operations and command queues are process-local. Deploy a
  single backend for this feature. Multiple backend replicas are unsupported until
  routing/state ownership is implemented; sticky browser sessions alone do not
  route daemon reports. A restart requires restarting unfinished authorization,
  but does not delete saved account bindings or runtime credentials.
- Same-machine duplicate daemon processes are not made safe by this module. Run
  one daemon for the same account/server/machine. Process incarnation fencing is
  a separate execution-lifecycle change; capability negotiation is not a substitute.
- Same-account OAuth stores remain mutually exclusive. A busy account is omitted
  from a new task with a warning instead of waiting through task preparation.
- Server-only removal prevents future grants; it does not revoke the provider
  token or stop an already-running task. Stop active tasks and revoke at the
  provider/clean the original machine when immediate revocation is required.
- Shared-workspace tasks continue without OAuth applications. This does not widen
  credential sharing. The source workspace remains the connection management boundary.

## Task context and visible warnings

New daemons advertise `seeyon-agent-app-context-v1`. The backend then sends
application instructions and availability warnings in separate task fields,
without mixing application-specific instructions into the user-owned persona.
Installed older daemons retain the existing inline brief representation.

Application skills are deferred until native acquisition and StartTask fencing
finish. A single-application omission removes its binding, instruction entry and
skills; whole-task omission uses the same operation. Ordinary skills are prepared
as before. The executor's generic append-skill primitive records new sidecars
without overwriting user files or OAuth credentials.

Availability warnings are emitted before model output through the existing
persisted task-message API (`multica.app.unavailable`). The shared transcript
dialog renders a localized banner from the structured event, so reloading the
page does not depend on the model repeating the warning.

Account-lock contention and unsafe credential cleanup use exported sentinel
errors with `errors.Is`, including wrapped errors. Cleanup failure remains fatal;
ordinary account contention can omit the application.

Application warning events are excluded before ordinary response text coalescing.
Task-detail consumers explicitly retain standalone metadata for the warning
banner; step rendering still omits those records. Web/desktop chat renders a
separate banner from raw events, and mobile owns an equivalent native banner.
The raw English diagnostic is never concatenated with model prose by these
updated clients. Mobile imports only the pure Seeyon warning parser/predicate.
