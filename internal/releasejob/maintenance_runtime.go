package releasejob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func matchesQualification(req Request, policy *config.MaintenanceQualification) bool {
	q := req.Qualification
	if q == nil || policy == nil || q.ProductionTargetID != policy.ProductionTargetID || q.StagingTargetID != policy.StagingTargetID {
		return false
	}
	switch q.ApprovalMode {
	case "":
		return q.ApprovedBy != q.ExecutedBy
	case SingleOperatorMode:
		return q.ApprovedBy == q.ExecutedBy && req.ReleaseID == policy.SingleOperatorReleaseID && req.ManifestDigest == policy.SingleOperatorManifestDigest
	default:
		return false
	}
}

// Each mutable runtime phase re-resolves its exact target. Historical receipt
// retrieval does not reopen a window or invoke a provider.
func withinOperatorWindow(req Request, policy *config.MaintenanceQualification, now time.Time) bool {
	if req.Qualification.ApprovalMode != SingleOperatorMode {
		return true
	}
	deadline, err := policy.SingleOperatorDeadline()
	return err == nil && deadline.After(now) && deadline.Sub(now) <= 2*time.Hour
}

type guardRequest struct {
	SchemaVersion int             `json:"schema_version"`
	Operation     string          `json:"operation"`
	Project       string          `json:"project"`
	RequestSHA256 string          `json:"request_sha256"`
	Request       Request         `json:"request"`
	Backup        *BackupEvidence `json:"backup,omitempty"`
}

// A present mode always names the exception. In particular legacy guards
// cannot supply a null or empty field that used to be an unknown member.
type guardApprovalMode string

func (m *guardApprovalMode) UnmarshalJSON(raw []byte) error {
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil || mode != SingleOperatorMode {
		return errors.New("invalid explicit guard approval mode")
	}
	*m = guardApprovalMode(mode)
	return nil
}

type guardResult struct {
	ApprovalMode          guardApprovalMode `json:"approval_mode,omitempty"`
	SchemaVersion         int               `json:"schema_version"`
	Operation             string            `json:"operation"`
	Project               string            `json:"project"`
	RequestSHA256         string            `json:"request_sha256"`
	BackupManifestSHA256  string            `json:"backup_manifest_sha256,omitempty"`
	Verified              bool              `json:"verified"`
	QualificationVerified *bool             `json:"qualification_verified,omitempty"`
	StagingReceiptSHA256  *string           `json:"staging_receipt_sha256,omitempty"`
}

// The provider is host policy, never a path or command from the release job.
// Require immutable ancestors as well as root ownership of the executable.
func validatedMaintenanceCommand(command string) (string, error) {
	resolved, err := validateExternalBackupCommand(command)
	if err != nil || resolved != command || filepath.Clean(command) != command {
		return "", errMaintenancePolicy
	}
	for path := filepath.Dir(command); ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return "", errMaintenancePolicy
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 {
			return "", errMaintenancePolicy
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	return resolved, nil
}

func (r *ComposeRuntime) MaintenanceGuard(ctx context.Context, req Request, op string, backup *BackupEvidence) error {
	target, err := r.resolve(req)
	if err != nil || !target.maintenance {
		return errMaintenancePolicy
	}
	command, err := validatedMaintenanceCommand(target.policy.Maintenance.GuardCommand)
	if err != nil {
		return err
	}
	hash, err := RequestSHA256(req)
	if err != nil {
		return err
	}
	schema := externalProviderSchemaVersion
	if req.SchemaVersion == QualifiedMaintenanceSchemaVersion {
		schema = qualifiedProviderSchemaVersion
	}
	in := guardRequest{schema, op, target.project.Name, hash, req, backup}
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	out, err := runExternalBackupCommand(ctx, command, append(data, '\n'))
	if err != nil {
		return errors.New("maintenance guard unavailable or rejected operation")
	}
	return validateGuardResponse(in, out)
}

func validateGuardResponse(in guardRequest, out []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(out))
	decoder.DisallowUnknownFields()
	var evidence guardResult
	backupHash := ""
	if in.Backup != nil {
		backupHash = in.Backup.ManifestSHA256
	}
	if err := decoder.Decode(&evidence); err != nil {
		return errors.New("invalid maintenance guard response")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) ||
		evidence.SchemaVersion != in.SchemaVersion || !evidence.Verified || evidence.Operation != in.Operation ||
		evidence.Project != in.Project || evidence.RequestSHA256 != in.RequestSHA256 || evidence.BackupManifestSHA256 != backupHash {
		return errors.New("unverified maintenance evidence")
	}
	if in.SchemaVersion == qualifiedProviderSchemaVersion {
		q := in.Request.Qualification
		if !exactWireJSON(out, evidence) || q == nil || string(evidence.ApprovalMode) != q.ApprovalMode || evidence.QualificationVerified == nil || !*evidence.QualificationVerified ||
			(q.StagingReceiptSHA256 == nil) != (evidence.StagingReceiptSHA256 == nil) ||
			(q.StagingReceiptSHA256 != nil && *q.StagingReceiptSHA256 != *evidence.StagingReceiptSHA256) {
			return errors.New("unverified maintenance qualification")
		}
	} else if evidence.ApprovalMode != "" || evidence.QualificationVerified != nil || evidence.StagingReceiptSHA256 != nil {
		return errors.New("qualification evidence is outside this guard contract")
	}
	return nil
}

var containerID = regexp.MustCompile("^[0-9a-f]{64}$")

const containerIdentity = "{{index .Config.Labels \"com.docker.compose.project\"}}|{{index .Config.Labels \"com.docker.compose.service\"}}|{{.State.Status}}"

// Only containers whose Compose labels match the explicit target may be
// stopped. Keep the same database container running through the entire drain.
func (r *ComposeRuntime) StopAndCheckWriters(ctx context.Context, req Request) error {
	target, err := r.resolve(req)
	if err != nil || !target.maintenance {
		return errMaintenancePolicy
	}
	m := target.policy.Maintenance
	base := []string{"compose", "--project-name", target.project.Name, "-f", target.baseFile}
	ids := func(service string) ([]string, error) {
		args := append(slices.Clone(base), "ps", "--all", "--no-trunc", "--quiet", service)
		raw, err := r.commands.Run(ctx, target.projectPath, "docker", args...)
		if err != nil {
			return nil, err
		}
		found := strings.Fields(raw)
		if len(found) == 0 {
			return nil, errors.New("maintenance service has no existing containers")
		}
		for _, id := range found {
			if !containerID.MatchString(id) {
				return nil, errors.New("invalid runtime container identifier")
			}
		}
		slices.Sort(found)
		return found, nil
	}
	check := func(service string, list []string, states ...string) error {
		for _, id := range list {
			raw, err := r.commands.Run(ctx, target.projectPath, "docker", "inspect", "--type", "container", "--format", containerIdentity, id)
			parts := strings.Split(raw, "|")
			if err != nil || len(parts) != 3 || parts[0] != target.project.Name || parts[1] != service || !slices.Contains(states, parts[2]) {
				return errors.New("container identity or state does not match maintenance target")
			}
		}
		return nil
	}
	db, err := ids(m.DatabaseService)
	if err != nil || len(db) != 1 || check(m.DatabaseService, db, "running") != nil {
		return errors.New("protected database is not healthy before stopping writers")
	}
	writers := make(map[string][]string, len(m.WriterServices))
	for _, service := range m.WriterServices {
		list, err := ids(service)
		if err != nil || check(service, list, "running", "exited", "created") != nil {
			return errors.New("unverified writer containers")
		}
		writers[service] = list
	}
	stop := append(slices.Clone(base), "stop", "--timeout", "30")
	stop = append(stop, m.WriterServices...)
	if _, err := r.commands.Run(ctx, target.projectPath, "docker", stop...); err != nil {
		return err
	}
	for _, s := range m.WriterServices {
		list, err := ids(s)
		if err != nil || !slices.Equal(list, writers[s]) || check(s, list, "exited", "created") != nil {
			return errors.New("writer freeze could not be verified")
		}
	}
	now, err := ids(m.DatabaseService)
	if err != nil || !slices.Equal(now, db) || check(m.DatabaseService, now, "running") != nil {
		return errors.New("protected database changed during writer freeze")
	}
	return nil
}
