package service

import (
	"encoding/json"

	"github.com/multica-ai/multica/server/internal/variables"
)

// A message can outlive its running turn. Store only the sealed envelope
// and the audit identifiers resolved at send time, never plaintext values.
type supplementCredentials struct {
	Overlay json.RawMessage      `json:"overlay,omitempty"`
	Uses    []variables.AuditUse `json:"uses"`
}

func encodeSupplementCredentials(sealed []byte, uses []variables.AuditUse) ([]byte, error) {
	if len(sealed) == 0 && len(uses) == 0 {
		return nil, nil
	}
	return json.Marshal(supplementCredentials{Overlay: sealed, Uses: uses})
}

func decodeSupplementCredentials(raw []byte) (supplementCredentials, error) {
	var c supplementCredentials
	if len(raw) == 0 {
		return c, nil
	}
	err := json.Unmarshal(raw, &c)
	return c, err
}
