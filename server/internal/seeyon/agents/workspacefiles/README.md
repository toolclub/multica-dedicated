# Workspace guidance IO

This module performs deterministic file operations without a model or shell.
The server derives the root from the Plaza installation or the owner’s explicit directory link. The editable path is the root `AGENTS.md`. A separate capability imports only regular, single-link Markdown files directly under `.memory/entries/`. Additional paths, generated composer guidance,
imported entry points, symbolic links and tool/script files are not editable.

The server persists operations in `seeyon_workspace_file_operation`. IDs are
client-generated UUID idempotency keys. Reusing an ID with different input is a
conflict. Heartbeats carry IDs only, and the daemon must claim the operation
before receiving a body. Claims are single-use and grant at most 15 seconds.
The daemon starts a 14-second monotonic deadline before its claim request.

Each permit rechecks Agent owner, workspace membership, runtime ownership,
the exact bound directory and generation, runtime/daemon identity and the initiating LDAP
epoch. Task control credentials cannot operate this API. The filesystem engine
requests permission again immediately before replacement, verifies the root
inode, compares the original file inode and SHA-256, and writes by temporary
file plus atomic rename. Reads and writes are limited to 64 KiB of UTF-8 text.

Only a verified result report marks the operation completed. An expired claim
is an unconfirmed result, not evidence that a write failed. The UI can query
the same ID for a late result; the runtime retries its report independently
of the short execution lease. Neither server nor daemon re-executes an
expired or already claimed write. A daemon/process crash before delivery can
leave an operation unconfirmed; the user must reread the file before issuing
a new write. No operation commits or pushes Git.

Transient file operation bodies and metadata are retained for 24 hours, then removed in bounded batches
by the existing maintenance scheduler. No additional memory version history
is created. The current confirmed AGENTS.md snapshot and the owner’s imported experience entries have independent durable storage. Old runtimes keep their existing task behavior and do not receive
file bodies; the UI exposes the missing capability as read-only. Windows does
not advertise this capability until equivalent handle-level confinement has
been implemented and tested. Native macOS can read but reports
`workspace_file_metadata_unsupported` for writes because its ACL-preserving
replacement is not implemented. Linux writes admit plain files and directories
without extended attributes/ACLs, preserve UID, GID and permission bits, and
reject metadata that cannot be preserved. A privileged Docker runtime may edit
host-owned bound files only when it can preserve their ownership exactly.

Kernel file locks serialize Multica writers. External editors do not take that
lock; the final digest and inode check rejects changes observed before rename.
This is not an OS sandbox against arbitrary code running as the same user.
