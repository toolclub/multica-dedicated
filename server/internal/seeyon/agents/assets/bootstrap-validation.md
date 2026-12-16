# Workspace skill archive and capsule validation

The registry serves a normalized JSON capsule derived from an administrator-selected source `.skill` archive. Capability packages are separate and never provide executable bootstrap scripts. Operations use their server-pinned content URL, version and SHA-256; the worker never substitutes the current registry default.

## Archive parser requirements

- Accept exactly one `workspace-compose/` root. Reject entries outside it, traversal, absolute/drive paths, control characters, reserved Windows names, normalized/case duplicate paths, file-directory collisions, symlinks and special files. Normalize portable slash paths independently of the backend OS.
- Bound upload bytes, declared and actual uncompressed bytes, entry counts and per-file bytes; verify the ZIP parser's CRC/integrity errors. The worker permits at most 512 capsule files, 4 MiB per UTF-8 text file and a 16 MiB encoded capsule, so the backend must enforce the final encoded size as well. Never execute archive code during validation.
- Discard the legacy `workspace-compose/assets/workspace.yaml` team preset without storing or logging its content. Reject hidden/private-state paths, login/credential files and personal/team preset files elsewhere. Keep the generic `assets/workspace.yaml.template`. Persist the clean capsule, not the original credential-bearing archive.
- Require UTF-8 without NULs and hash the exact UTF-8 file content. Detect known credential markers. Automated checks do not establish the trustworthiness of arbitrary executable code: source review and administrator authorization remain necessary.
- Require `SKILL.md`, config/actions/tools/compose/integration entrypoints, package-version metadata, the generic workspace template and the vendored YAML module. Relative static imports must resolve to included files. The compose entry must support `--personal-identity` for old pinned capsules, or declare project-personal identity and reject YAML credentials in versions from `2026.10.19.1`.
- The package-version declaration must name `workspace-compose` and match the registered dated version. The capsule schema is `format: "seeyon.workspace-compose-bootstrap/v1"`, `compose_version`, `files: [{path,content,sha256}]`.

Normalize the archive in memory; do not materialize uploaded paths in the backend filesystem. Archive directory entries may be ignored after their path/type validation. An activation changes subsequent operation selection only. Existing retries keep their pinned immutable version.

## Worker verification

`validateBootstrapCapsule(metadata, bytes)` is an exported pure verifier in `worker.mjs`; `build-bootstrap.mjs` calls it before output. It verifies the full capsule hash before writes, then file hashes, paths, collisions, bounds, required files, static imports, version consistency and personal-identity compatibility. Same-instance fetching rejects redirects and cross-origin credential forwarding.

Each operation journal records its bootstrap hash; changing it on retry returns `bootstrap_pin_changed`. `.workspace-compose/seeyon/agents/compose-installation.json` records actual trusted compose ownership. A later version replaces or removes only recorded owned files whose current bytes match their original hash. Equal unowned user files may be reused but do not become owned. Modified files conflict; silent downgrades are refused. Legacy ownership can be recovered only from completed journals within the same workspace.

Canonical compose still handles repositories, setup, resident integration and doctor. The worker mirrors the verified package as a discoverable `.agents/skills/workspace-compose` skill and configured client adapters. File writes share full preflight and durable intent rules. Receipts report the pinned capsule hash, actual materialized hashes, compose version and doctor result.

## Offline compatibility checks

Node tests cover missing imports, injected presets, path collisions, missing personal-identity support, hash tampering, pin drift, cross-version upgrades, recipient modifications and legacy ownership migration. Integration tests execute actual canonical compose/setup/doctor against synthetic repositories and skills, with no corporate network or real Agent CLI.

A backend-generated capsule can be tested by importing `validateBootstrapCapsule`, reading its bytes, and supplying its exact format/version/SHA metadata. This does not execute the capsule code. The existing embedded capsule need not be regenerated when only the worker changes.
