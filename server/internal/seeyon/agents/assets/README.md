# Agent plaza local worker

`worker.mjs` is the self-contained deterministic executor downloaded by an authorized task. It uses the task MAT only for same-instance `/api/seeyon/agents` requests, rejects redirects and cross-origin URLs, and never executes scripts from a capability package.

## Installation and update

1. Validate the selected product, root, runtime provider, package bytes and hashes. Require the platform's explicit `full_access` selection and probe local write/Node execution access.
2. Verify the pinned `workspace-compose.bootstrap.json` capsule before unpacking it in a private workspace cache. The capsule contains canonical compose code, generic templates and public product repository addresses; it excludes the team `assets/workspace.yaml`, personal presets and credentials.
3. Call the capsule's real `prepare`, then fetch the private task credential endpoint separately. Pass GitLab identity to `configure --input -`; never place it in YAML, argv, inherited child environment, prompts or output. Tell the service when local configuration is saved so its transient ciphertext can be cleared.
4. Call canonical `compose`. Old pinned capsules that require `--personal-identity` retain that argument; versions from `2026.10.19.1` use project personal identity by default. This reuses its `repos.yaml` selection, source checkouts, binding, setup and doctor state machine. The worker does not implement a second clone/setup flow. Existing configuration, branches, common skills and custom rules remain protected by compose.
5. Preflight all capability paths and configured client adapters. Materialize `.agents/skills`, operation-scoped guidance and a complete, discoverable `.agents/skills/workspace-compose` skill. Symlink adapters must resolve exactly to the canonical skills directory; real client directories receive missing copies without overwriting different user files.
6. Run canonical doctor, require every check to pass, re-read every installed byte and return a structured receipt with package, capsule, file, product, version and doctor evidence. The backend then registers or updates the Agent. A task's prose is not an installation receipt. `execution_permissions: full_access` records the authorized operation mode plus successful filesystem/Node probes; it does not independently attest to the model runtime's effective sandbox flags.

Explicit updates require `target_agent_id`, the server-provided previous package and `previous_operation_id`. Only files recorded as owned by that installation, still matching the original hash, may be replaced or removed. Borrowed same-byte user files never become owned merely through reuse. Write intents are journaled before filesystem mutation so an interrupted write can recover ownership on retry. Modified recipient files produce a conflict before capability writes. Old operation-scoped guidance remains available to runs started before registration switches to the new guidance.

The helper supports new empty directories and existing assembled workspaces. A nonempty directory without a workspace configuration is a conflict. Assembly can report concrete missing prerequisites; a failed compose report is filtered into `.workspace-compose/seeyon/agents/operations/<id>.diagnostic.json` for local diagnosis. It contains safe stage/reason/hint fields, never raw subprocess output. Checkout failures and actionable project conflicts report a bounded list of workspace-relative paths to the operation owner. Fix the stated prerequisite and retry the same operation, retaining selection, binding and installation journals.

Registry versions are pinned per operation; changing the capsule hash on retry is rejected. The local `compose-installation.json` ownership manifest supports cross-version upgrades without claiming equal-byte user files or overwriting recipient edits. Legacy ownership is recovered only from completed journals in the same workspace. See [bootstrap-validation.md](bootstrap-validation.md) for archive and capsule compatibility requirements.

The CLI resolves filesystem aliases such as macOS `/tmp` before choosing its entrypoint. Descriptions retain the existing Multica limit of 255 Unicode characters; they are never silently truncated. HTTP failures preserve allowlisted business codes and safe findings in a local diagnostic rather than exposing raw server responses. The observed failure and verification are recorded in [the export diagnosis](debug-log-2026-09-28-export.md).

## Export and curation

Run `node worker.mjs <operation-id> prepare`, review the local `draft.json` and exclusion list, then run `node worker.mjs <operation-id> finish`. The worker includes allowlisted Agent fields, selected platform skill snapshots, portable personal skills and custom root-rule additions. Modified common skills are reported as `modified_managed_skill_requires_personal_delta`; they must be extracted into a separate personal skill or rule supplement, not silently copied over another workspace's baseline. The trusted compose skill is referenced as a baseline and excluded from personal capability exports.

The task payload also supplies file digests from the server's embedded builtin catalog. A local skill is excluded as `runtime_builtin_excluded` only when its exact name and complete file tree match that trusted baseline. Modified, additional, or unrecognized files retain the normal preview behavior; a `multica-` prefix alone never excludes a personal skill. Runtime collision suffixes or rewritten entries that cannot be matched exactly remain for manual preview review.

Publishers can select workspace Markdown entries and agent-library experiences separately. The workspace option reads regular Markdown files directly under `.memory/entries/` into the private review draft. The review shows the entries individually. Publication preserves each selected body and serves it through the listing notebook. The worker rejects unsafe paths and oversized selections before submission. Limits for this draft are 1,024 workspace entries, 32 KiB per entry and 8 MiB for the serialized package.

The library picker returns titles, categories and checksums. The server validates the selected revisions and public content in the publication transaction. A later publication preserves manual listing edits and deletions. Clients omitting the library selection retain the previous library publication. Existing operations requesting `distill` keep their reviewed-summary workflow.

## Interrupted operations and locks

A workspace lock prevents concurrent export/install/update operations. Child commands stay in the invoking task's process group; the worker never detaches them from LDAP execution control. A three-second authenticated heartbeat aborts local commands when the task is no longer authorized. A timeout or unverified stop retains `workspace.lock`: a dead worker PID alone does not prove that clone/setup descendants stopped. Automatic stale-lock deletion is deliberately unsupported.

For manual recovery, open the selected workspace locally and inspect `.workspace-compose/seeyon/agents/workspace.lock` (operation ID, PID and creation time). On macOS/Linux inspect `ps -p <pid> -o pid,ppid,pgid,command` and the corresponding process group; on Windows inspect the PID and child processes with Task Manager or `Get-CimInstance Win32_Process`. Confirm that the old task and every clone/setup/index descendant have stopped. Only then preserve the lock as recovery evidence, for example from the workspace root:

```sh
node -e "const fs=require('node:fs'); const p='.workspace-compose/seeyon/agents/workspace.lock'; fs.renameSync(p,p+'.verified-stopped.'+Date.now())"
```

Retry the original operation with its existing journal. Do not delete binding, selection, credentials or owned manifests to force a retry. Graceful failures and completed operations release their lock automatically.

## Local verification and regeneration

No test resolves or runs a real Agent CLI. The integration fixture uses the canonical compose code and the actual toolkit setup/doctor with synthetic skills; repository acquisition becomes local `git init`, and CLI/MCP downloads and indexing are disabled in the fixture only.

From the Multica root:

```sh
WORKSPACE_TOOLKIT_SOURCE=/absolute/path/to/ai-toolkit-core node --experimental-test-coverage --test server/internal/seeyon/agents/assets/worker.test.mjs
node server/internal/seeyon/agents/assets/build-bootstrap.mjs /absolute/path/to/ai-toolkit-core/workspace-skills/workspace-compose
```

Generate the actual Node-to-Go receipt contract fixture using:

```sh
WORKSPACE_TOOLKIT_SOURCE=/absolute/path/to/ai-toolkit-core AGENT_PLAZA_CONTRACT_OUTPUT=server/internal/seeyon/agents/testdata/worker-installation-contract.json node --test --test-name-pattern='new workspace executes real' server/internal/seeyon/agents/assets/worker.test.mjs
```

The fixture is produced after real worker materialization and doctor success; only its temporary requested/resolved root is normalized. Without `WORKSPACE_TOOLKIT_SOURCE`, integration tests explicitly skip rather than reporting real compose coverage. Packaging changes must regenerate the capsule and its SHA file, re-embed the new bytes, and regenerate the contract fixture. The service computes the advertised SHA from the embedded bytes.

The embedded capsule is `2026.12.04.1`. It combines the reviewed Plaza baseline from ai-toolkit-core `451d2fd06f4943ed3a90de52bdb45f75214c1a65` with semantic titles and Chinese recall from `40d4791d95b5d7f9d551198e9a5eb9d47f346630`. The recorder accepts a short Chinese title in a business-experience handoff, uses it in the filename and heading, and matches colloquial Chinese queries against the title and body. Version 4 records retain the existing business-only filter, size limits and idempotent task IDs. Queued records from both version 3 layouts keep their original paths. The capsule also retains missing-source retries, legacy index compatibility, platform-managed Cursor MCP and existing owner/edit protection.

To reproduce this capsule, run the following from the Multica repository, with `TOOLKIT_GIT` pointing to an ai-toolkit-core checkout containing the Plaza baseline. The patch applies only to the exported source copy.

```sh
compose_source=$(mktemp -d)
git -C "$TOOLKIT_GIT" archive 451d2fd06f4943ed3a90de52bdb45f75214c1a65 workspace-skills/workspace-compose | tar -x -C "$compose_source"
patch -s -d "$compose_source" -p1 < server/internal/seeyon/agents/assets/patches/compose-semantic-business.patch
node server/internal/seeyon/agents/assets/build-bootstrap.mjs "$compose_source/workspace-skills/workspace-compose"
```

## Export completeness and report recovery

Every unsupported file or excluded subtree inside a personal skill is listed in the local `local-review.json` and the prepare response. A draft retaining that skill cannot finish (`incomplete_skill_export`). Remove the whole skill from the draft, or make its source portable and prepare again; do not edit review findings to bypass the check. Hidden files, unsupported binary formats and `.lock` files remain excluded; supported JSON/YAML lock files remain allowed. No source file is deleted. This gate prevents packaging a silently incomplete skill; it does not certify the skill's behavior.

Running-stage reports, heartbeats and final receipts retry transport errors, HTTP 408/429 and 5xx at most three times after the initial attempt (500/1500/3000 ms backoff, each request retains its 30-second timeout). Authentication, permission and state errors are not retried. Exhaustion reports `operation_connection_lost` and stops the active command; a stop still does not attest that every descendant process has exited. Final completion drains the last heartbeat before submitting the receipt, so a delayed running report cannot collide with registration. A permanently lost connection requires explicit recovery, not unlimited background execution.

## Raster image resources

Personal skill assets may include PNG, JPEG/JPG, GIF and WebP. Export encodes their exact bytes as canonical Base64 in a `seeyon.agent-package/v2` file with `encoding: "base64"`; SHA-256 always describes decoded bytes. Old text-only v1 packages remain supported. Raster extensions must match their format signatures; text files cannot use Base64, and SVG/other executable or unsupported binary types remain excluded. Signature checks are not a full image-decoder or OCR validation.

Each image is limited to 4 MiB, text files retain 256 KiB, and the complete serialized JSON package (including Base64 overhead) remains limited to 8 MiB / 200 files. Images are previewed and downloadable during human review rather than edited as Base64 text. Their pixels and metadata require human inspection: text secret scanning does not inspect raster content. Original metadata is preserved along with all original bytes. Recipients need a multimodal-capable client/model to interpret images; assembly only installs the resource.

Installation, client directory copies, updates, ownership recovery, conflicts, removals and receipts hash/write the decoded bytes. A saved hash is evidence of bytes received, not proof that the source skill has all of its dependencies. This change affects Plaza packages; it does not change workspace-compose `.skill` archives or the native Multica Skills service.

## Agent memory workspace contract

The compose capsule includes `workspace-memory.mjs check/context` and `assets/agent-memory.md`. The independent entry works in a single repository without `workspace.yaml` or fabric. Its current-memory doctor check is optional when no memory has been installed; it verifies manifest identity, safe paths, SHA-256 and bounded regular files without changing content.

The `multica.agent-memory/v1` manifest lives under `.agents/multica/memory/<agent-id>/`. Registration can materialize direct `index.md`, `rules/<id>.md` and `experiences/<id>.md` files. Runtime tasks use immutable `runs/<task-id>/` snapshots; the current manifest may point at that snapshot through `index_path` and prefixed `files` keys. Only an explicitly selected Agent's index is returned as a context entry. Memory content is never embedded in the generic compose skill or capsule.

Go-to-Node interoperability was checked with an actual `agentmemory.Materialize` fixture: 150 experiences were written, a later empty-memory task advanced the current pointer, and compose verified both the current view and the retained prior task snapshot. This establishes file/manifest compatibility, not model reading or task effectiveness; those require the separate real-runtime acceptance.

`TestActualNodeWorkerReceiptAcceptedByStrictHTTPContract` checks the generated receipt for the current embedded capsule. The worker fixture uses local repositories and does not verify real model behavior.

### Recovery and private data

Runtime delivery uses kernel file locks and per-snapshot shared leases; process death releases them. Locally changed prior snapshots are retained and reported while new task pointers advance. A same-task repair writes `runs/<task-id>/generations/<generation-id>/`; the compose validator accepts only that single bounded UUID hierarchy. Ordinary snapshots retain the latest ten, plus current, active and locally changed snapshots. Crash staging is collected only when its manifest and remaining files prove ownership; a staging directory without a manifest or with unknown files is retained.

Both registration and runtime delivery add private Git ignore rules before memory files are written, preserving local ignore content and refusing already-tracked memory paths. The independent recovery checks exercised an actual `git add -A`, process termination while holding the lock, consecutive tasks after local edits, same-task generation reuse and Go-to-Node validation of a 17 × 32 KiB snapshot. These checks do not claim operating-system sandbox isolation between full-access invokers sharing a directory.
