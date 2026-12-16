package protocol

// SeeyonWorkflowContextV2 enables compact, role-trimmed workflow turn context:
// static rules are loaded on demand via the `seeyon-workflow` skill and full
// plan/state/discussion payloads are written to task-local sidecar files.
const SeeyonWorkflowContextV2 = "seeyon-workflow-context-v2"
