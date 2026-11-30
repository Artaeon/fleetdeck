package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/deploy"
	"github.com/google/uuid"
	"github.com/hiddeco/sshsig"
	"golang.org/x/crypto/ssh"
)

const restoreNamespace = "fleetdeck-restore-v1"

var ErrRestoreApproval = errors.New("a matching unexpired two-person restore approval is required")

type restoreAction struct {
	Operation   string `json:"operation"`
	Host        string `json:"host"`
	Project     string `json:"project"`
	ProjectID   string `json:"project_id"`
	Domain      string `json:"domain"`
	Destination string `json:"destination"`
	BackupID    string `json:"backup_id"`
	Manifest    string `json:"manifest_sha256"`
	FilesOnly   bool   `json:"files_only"`
	VolumesOnly bool   `json:"volumes_only"`
	DBOnly      bool   `json:"db_only"`
	NoStart     bool   `json:"no_start"`
	Policy      string `json:"policy_sha256"`
}
type restoreChallenge struct {
	ID      string        `json:"id"`
	Expires int64         `json:"expires_unix"`
	Action  restoreAction `json:"action"`
}

func digestJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
func boundRestore(cfg *config.Config, p *db.Project, b *db.BackupRecord, o RestoreOptions) (restoreAction, error) {
	policy := cfg.Backup.RestoreApproval
	if policy == nil || p.ID != b.ProjectID {
		return restoreAction{}, ErrRestoreApproval
	}
	enrolled, err := policy.Enrolled()
	if err != nil {
		return restoreAction{}, err
	}
	manifest, digest, err := readManifestDigest(b.Path, b.ManifestSHA256)
	if err != nil {
		return restoreAction{}, err
	}
	if manifest.Version != currentManifestVersion || manifest.ProjectName != p.Name || manifest.Domain != p.Domain {
		return restoreAction{}, fmt.Errorf("protected restores require a v2 backup matching project and domain")
	}
	policyHash, err := digestJSON(enrolled)
	if err != nil {
		return restoreAction{}, err
	}
	return restoreAction{Operation: restoreNamespace, Host: policy.HostID, Project: p.Name, ProjectID: p.ID, Domain: p.Domain, Destination: p.ProjectPath, BackupID: b.ID, Manifest: digest, FilesOnly: o.FilesOnly, VolumesOnly: o.VolumesOnly, DBOnly: o.DBOnly, NoStart: o.NoStart, Policy: policyHash}, nil
}

func PrepareRestore(cfg *config.Config, d *db.DB, p *db.Project, b *db.BackupRecord, o RestoreOptions) ([]byte, error) {
	action, err := boundRestore(cfg, p, b, o)
	if err != nil {
		return nil, err
	}
	binding, err := digestJSON(action)
	if err != nil {
		return nil, err
	}
	challenge := restoreChallenge{ID: uuid.NewString(), Expires: time.Now().Add(15 * time.Minute).Unix(), Action: action}
	data, err := json.MarshalIndent(challenge, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	return data, d.CreateRestoreRequest(challenge.ID, data, binding, challenge.Expires)
}

func ApproveRestore(cfg *config.Config, d *db.DB, id string, armor []byte) (string, error) {
	policy := cfg.Backup.RestoreApproval
	if policy == nil || len(armor) > 16<<10 {
		return "", ErrRestoreApproval
	}
	enrolled, err := policy.Enrolled()
	if err != nil {
		return "", err
	}
	data, err := d.RestoreRequest(id)
	if err != nil {
		return "", ErrRestoreApproval
	}
	var challenge restoreChallenge
	policyHash, err := digestJSON(enrolled)
	if err != nil || json.Unmarshal(data, &challenge) != nil || challenge.ID != id || challenge.Action.Host != policy.HostID || challenge.Action.Policy != policyHash {
		return "", ErrRestoreApproval
	}
	sig, err := sshsig.Unarmor(armor)
	if err != nil {
		return "", ErrRestoreApproval
	}
	fp := ssh.FingerprintSHA256(sig.PublicKey)
	owner := enrolled[fp]
	// FIDO signs both the user-presence (UP) and user-verification (UV) flags.
	var sk struct {
		Flags   byte
		Counter uint32
	}
	if owner == "" || ssh.Unmarshal(sig.Signature.Rest, &sk) != nil || sk.Flags&0x05 != 0x05 || sshsig.Verify(bytes.NewReader(data), sig, sig.PublicKey, sig.HashAlgorithm, restoreNamespace) != nil {
		return "", ErrRestoreApproval
	}
	binding, err := digestJSON(challenge.Action)
	if err != nil {
		return "", err
	}
	return owner, d.SignRestoreRequest(id, binding, fp, owner, string(sshsig.Armor(sig)))
}

// RestoreRegistered is the common entry point for all native project restores.
func RestoreRegistered(cfg *config.Config, d *db.DB, p *db.Project, b *db.BackupRecord, o RestoreOptions, approval, snapshotTrigger string) error {
	if p.ID != b.ProjectID {
		return fmt.Errorf("backup belongs to another project")
	}
	o.ManifestSHA256 = b.ManifestSHA256
	if cfg.Backup.RestoreApproval != nil {
		// Reject unknown or spent requests before touching the backup store.
		// Consumption below still checks the binding and quorum atomically.
		if uuid.Validate(approval) != nil {
			return ErrRestoreApproval
		}
		if _, err := d.RestoreRequest(approval); err != nil {
			return ErrRestoreApproval
		}
		action, err := boundRestore(cfg, p, b, o)
		if err != nil {
			return err
		}
		binding, err := digestJSON(action)
		if err != nil {
			return err
		}
		if err := d.ConsumeRestoreRequest(approval, binding); err != nil {
			return fmt.Errorf("%w: %v", ErrRestoreApproval, err)
		}
		o.ManifestSHA256 = action.Manifest
	} else if approval != "" {
		return ErrRestoreApproval
	}
	lock, err := deploy.AcquireLock(p.ProjectPath)
	if err != nil {
		return fmt.Errorf("cannot lock project for restore: %w", err)
	}
	defer lock.Release()
	if snapshotTrigger != "" {
		if _, err := CreateBackup(cfg, d, p, "snapshot", snapshotTrigger, Options{}); err != nil {
			return fmt.Errorf("creating safety snapshot before restore: %w", err)
		}
	}
	return restoreBackup(b.Path, p.ProjectPath, o)
}
