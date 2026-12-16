package appsruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type grantMarker struct {
	GrantID     string `json:"grant_id"`
	OperationID string `json:"operation_id"`
	Previous    bool   `json:"previous"`
}

type grantSnapshot struct {
	Credentials bool `json:"credentials"`
	Catalog     bool `json:"catalog"`
	Config      bool `json:"config"`
	Marker      bool `json:"marker"`
}

type grantFile struct {
	name, path string
	present    *bool
}

func snapshotFiles(scope string, snapshot *grantSnapshot) []grantFile {
	return []grantFile{
		{name: "credentials.json", path: filepath.Join(scope, "home", ".credentials.json"), present: &snapshot.Credentials},
		{name: "catalog.json", path: filepath.Join(scope, "catalog.json"), present: &snapshot.Catalog},
		{name: "config.toml", path: filepath.Join(scope, "home", "config.toml"), present: &snapshot.Config},
		{name: "grant.json", path: filepath.Join(scope, "grant.json"), present: &snapshot.Marker},
	}
}

func captureGrant(scope, backup string) (grantSnapshot, error) {
	var snapshot grantSnapshot
	if err := os.MkdirAll(backup, 0o700); err != nil {
		return snapshot, err
	}
	for _, file := range snapshotFiles(scope, &snapshot) {
		raw, err := readPrivateFile(file.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return snapshot, err
		}
		if err = atomicWrite(filepath.Join(backup, file.name), raw); err != nil {
			return snapshot, err
		}
		*file.present = true
	}
	return snapshot, writeJSON(filepath.Join(backup, "snapshot.json"), snapshot)
}

func restoreGrant(scope, backup string, snapshot grantSnapshot) error {
	if err := os.MkdirAll(filepath.Join(scope, "home"), 0o700); err != nil {
		return err
	}
	for _, file := range snapshotFiles(scope, &snapshot) {
		if *file.present {
			raw, err := readPrivateFile(filepath.Join(backup, file.name))
			if err != nil {
				return err
			}
			if err = atomicWrite(file.path, raw); err != nil {
				return err
			}
		} else if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// commitGrant publishes a completed native login only after discovery succeeded.
// The account lock is held throughout. A journal prevents use of a partially
// published grant after process/storage failure; compensating cleanup keeps a
// pre-existing durable grant instead of deleting it.
func commitGrant(scope, operationID, stage string, a adapter, catalog protocol.AgentAppResult) error {
	credentials, err := readCredentialEntries(filepath.Join(stage, ".credentials.json"), a)
	if err != nil {
		return errors.New("native_credentials_unavailable")
	}
	raw, err := json.Marshal(credentials)
	if err != nil {
		return errors.New("native_credentials_unavailable")
	}
	return publishGrant(scope, operationID, raw, catalog, func(home string) error {
		_, err := prepareNativeHome(home, a, "")
		return err
	})
}

func publishGrant(scope, operationID string, credentials json.RawMessage, catalog protocol.AgentAppResult, prepare func(string) error) error {
	if !validCredentialDocument(credentials) {
		return errors.New("native_credentials_unavailable")
	}
	backup := filepath.Join(scope, "operations", operationID, "previous")
	snapshot, err := captureGrant(scope, backup)
	if err != nil {
		return errors.New("grant_backup_failed")
	}
	journal := filepath.Join(scope, "grant-commit.json")
	if err = writeJSON(journal, grantMarker{OperationID: operationID}); err != nil {
		return errors.New("grant_commit_failed")
	}
	commit := func() error {
		home := filepath.Join(scope, "home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			return err
		}
		if prepare != nil {
			if err := prepare(home); err != nil {
				return err
			}
		}
		if err := atomicWrite(filepath.Join(home, ".credentials.json"), credentials); err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(scope, "catalog.json"), catalog); err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(scope, "grant.json"), grantMarker{GrantID: operationID, OperationID: operationID, Previous: snapshot.Credentials}); err != nil {
			return err
		}
		return os.Remove(journal)
	}
	if err = commit(); err != nil {
		if restoreGrant(scope, backup, snapshot) != nil {
			return errors.New("credential_recovery_required")
		}
		if removeErr := os.Remove(journal); removeErr != nil && !os.IsNotExist(removeErr) {
			return errors.New("credential_recovery_required")
		}
		return errors.New("grant_commit_failed")
	}
	// Older operation backups are no longer needed: if this reauthorization is
	// rolled back, its restored grant becomes stable and old cleanup IDs lose
	// ownership. Never retain a chain of historical refresh tokens.
	pruneGrantOperations(scope, operationID)
	return nil
}

func compensateGrant(scope, operationID string) error {
	var marker grantMarker
	if err := readPrivateJSON(filepath.Join(scope, "grant.json"), &marker); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errors.New("credential_recovery_required")
	}
	if marker.OperationID != operationID {
		return nil
	}
	journal := filepath.Join(scope, "grant-commit.json")
	if err := writeJSON(journal, marker); err != nil {
		return errors.New("disconnect_failed")
	}
	if marker.Previous {
		backup := filepath.Join(scope, "operations", operationID, "previous")
		var snapshot grantSnapshot
		if readPrivateJSON(filepath.Join(backup, "snapshot.json"), &snapshot) != nil || !snapshot.Credentials {
			return errors.New("credential_recovery_required")
		}
		if restoreGrant(scope, backup, snapshot) != nil {
			return errors.New("credential_recovery_required")
		}
		var previous grantMarker
		if snapshot.Marker {
			if readPrivateJSON(filepath.Join(backup, "grant.json"), &previous) != nil || previous.GrantID == "" {
				return errors.New("credential_recovery_required")
			}
		}
		// This grant existed before the cancelled reauthorization. Clearing its
		// operation owner prevents a delayed, older cleanup deleting it later.
		if snapshot.Marker && writeJSON(filepath.Join(scope, "grant.json"), grantMarker{GrantID: previous.GrantID}) != nil {
			return errors.New("credential_recovery_required")
		}
	} else {
		if err := os.RemoveAll(filepath.Join(scope, "home")); err != nil {
			return errors.New("disconnect_failed")
		}
		for _, name := range []string{"catalog.json", "grant.json"} {
			if err := os.Remove(filepath.Join(scope, name)); err != nil && !os.IsNotExist(err) {
				return errors.New("disconnect_failed")
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(scope, "operations", operationID)); err != nil {
		return errors.New("disconnect_failed")
	}
	if err := os.Remove(journal); err != nil && !os.IsNotExist(err) {
		return errors.New("credential_recovery_required")
	}
	return nil
}

func readGrantID(scope string) (string, error) {
	var marker grantMarker
	if err := readPrivateJSON(filepath.Join(scope, "grant.json"), &marker); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", errors.New("credential_recovery_required")
	}
	if _, err := util.ParseUUID(marker.GrantID); err != nil {
		return "", errors.New("credential_recovery_required")
	}
	return marker.GrantID, nil
}

func pruneGrantOperations(scope, keep string) {
	entries, err := os.ReadDir(filepath.Join(scope, "operations"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() == keep {
			continue
		}
		if _, err := util.ParseUUID(entry.Name()); err != nil {
			continue
		}
		_ = os.RemoveAll(filepath.Join(scope, "operations", entry.Name()))
	}
}
