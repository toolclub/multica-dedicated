package protocol

import "github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"

// The registration and the claiming binary must both support this background channel.
const SeeyonMemoryExtractionCapability = "seeyon-memory-extraction-v1"

// Upload jobs carry user-supplied documents and use a separate claim channel.
const SeeyonUploadExtractionCapability = "seeyon-upload-extraction-v1"

// Archive jobs carry a single original ZIP rather than a plain text document.
const SeeyonUploadArchiveCapability = "seeyon-upload-archive-v1"

const MaxArchiveReportBytes = 8 << 20

// A coverage-capable daemon accounts for every in-scope ZIP member before completion.
const SeeyonArchiveCoverageCapability = "seeyon-upload-coverage-v1"

const MaxDetailedReviewSeconds = 90 * 60

const SeeyonArchiveDetailCapability = "seeyon-upload-detail-review-v1"

type MemoryArchiveCoverage struct {
	Detailed bool                            `json:"detailed,omitempty"`
	Reviewed []string                        `json:"reviewed"`
	Skipped  []string                        `json:"skipped"`
	Pending  map[string][]MemoryArchiveRange `json:"pending,omitempty"`
}

// MemoryExtractionOrigin is an optional attestation sent by the daemon at
// foreground start. ProjectID and Model are copied from the delivered claim.
type MemoryExtractionOrigin struct {
	OwnerInputDigest string `json:"owner_input_digest,omitempty"`
	Route            string `json:"route"`
	DaemonID         string `json:"daemon_id"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	ProjectID        string `json:"project_id"`
}

// MemoryArchiveRange refers to the new archive, never to text from a previous upload.
type MemoryArchiveRange = uploadarchive.ByteRange

// A nil delta denotes a full extraction. Paths without ranges are new or need
// a complete read. Only the named paths may be exposed by the archive tools.
type MemoryArchiveDelta struct {
	Paths  []string                        `json:"paths"`
	Ranges map[string][]MemoryArchiveRange `json:"ranges,omitempty"`
}

type MemoryExtractionCommand struct {
	QuotaBackoff         bool                `json:"quota_backoff,omitempty"`
	SourceSpans          bool                `json:"source_spans,omitempty"`
	DetailedReview       bool                `json:"detailed_review,omitempty"`
	DocumentName         string              `json:"document_name,omitempty"`
	ArchiveResultLimit   int                 `json:"archive_result_limit,omitempty"`
	ArchiveReviewSeconds int                 `json:"archive_review_seconds,omitempty"`
	ID                   string              `json:"id"`
	ClaimToken           string              `json:"claim_token"`
	AgentID              string              `json:"agent_id"`
	TaskID               string              `json:"task_id"`
	Model                string              `json:"model"`
	Route                string              `json:"route"`
	Source               string              `json:"source,omitempty"`
	Archive              []byte              `json:"archive,omitempty"`
	ArchiveDelta         *MemoryArchiveDelta `json:"archive_delta,omitempty"`
	ExpiresAt            int64               `json:"expires_at"`
}

type MemoryExtractionCandidate struct {
	Reviewed    bool                `json:"reviewed,omitempty"` // Set by the runtime after its separate evidence check.
	SourceRange *MemoryArchiveRange `json:"source_range,omitempty"`
	Title       string              `json:"title"`
	Summary     string              `json:"summary"`
	Content     string              `json:"content"`
	Evidence    string              `json:"evidence"`
	SourcePath  string              `json:"source_path,omitempty"`
}

type MemoryExtractionReport struct {
	QuotaDeferred     bool                        `json:"quota_deferred,omitempty"`
	SourceSpans       bool                        `json:"source_spans,omitempty"`
	DocumentReviewed  bool                        `json:"document_reviewed,omitempty"`
	RetryAfterSeconds int                         `json:"retry_after_seconds,omitempty"`
	ArchiveCoverage   *MemoryArchiveCoverage      `json:"archive_coverage,omitempty"`
	ClaimToken        string                      `json:"claim_token"`
	ErrorCode         string                      `json:"error_code,omitempty"`
	Candidates        []MemoryExtractionCandidate `json:"candidates,omitempty"`
}
