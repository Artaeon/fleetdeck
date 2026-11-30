package releasejob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const maxBackupProviderOutput = 64 * 1024
const externalProviderSchemaVersion = 1

type externalBackupRequest struct {
	SchemaVersion  int    `json:"schema_version"`
	Operation      string `json:"operation"`
	ReleaseID      string `json:"release_id"`
	ManifestDigest string `json:"manifest_digest"`
	TargetID       string `json:"target_id"`
	Project        string `json:"project"`
	Environment    string `json:"environment"`
	BackupID       string `json:"backup_id,omitempty"`
	BackupManifest string `json:"backup_manifest_sha256,omitempty"`
}

type externalBackupResult struct {
	SchemaVersion   int    `json:"schema_version"`
	ReleaseID       string `json:"release_id"`
	TargetID        string `json:"target_id"`
	BackupID        string `json:"backup_id"`
	ManifestSHA256  string `json:"manifest_sha256"`
	Verified        bool   `json:"verified"`
	Encrypted       bool   `json:"encrypted"`
	OffsiteVerified bool   `json:"offsite_verified"`
}

type externalRollbackResult struct {
	SchemaVersion  int    `json:"schema_version"`
	ReleaseID      string `json:"release_id"`
	TargetID       string `json:"target_id"`
	BackupID       string `json:"backup_id"`
	Mode           string `json:"mode"`
	Restored       bool   `json:"restored"`
	HealthVerified bool   `json:"health_verified"`
}

type externalBackupRunner func(context.Context, string, []byte) ([]byte, error)

type ExternalProductionBackupProvider struct {
	command string
	run     externalBackupRunner
}

func NewExternalProductionBackupProvider(command string) *ExternalProductionBackupProvider {
	return &ExternalProductionBackupProvider{command: command, run: runExternalBackupCommand}
}

func (p *ExternalProductionBackupProvider) CreateAndVerify(
	ctx context.Context,
	project Project,
	request Request,
) (BackupEvidence, error) {
	command, err := validateExternalBackupCommand(p.command)
	if err != nil {
		return BackupEvidence{}, err
	}
	payload, err := json.Marshal(externalBackupRequest{
		SchemaVersion:  externalProviderSchemaVersion,
		Operation:      "create-and-verify",
		ReleaseID:      request.ReleaseID,
		ManifestDigest: request.ManifestDigest,
		TargetID:       request.Target.ID,
		Project:        project.Name,
		Environment:    request.Target.Environment,
	})
	if err != nil {
		return BackupEvidence{}, errors.New("encode production backup request")
	}
	output, err := p.run(ctx, command, append(payload, '\n'))
	if err != nil {
		return BackupEvidence{}, errors.New("production backup provider failed")
	}
	result, err := decodeExternalBackupResult(output)
	if err != nil {
		return BackupEvidence{}, err
	}
	if result.SchemaVersion != externalProviderSchemaVersion || result.ReleaseID != request.ReleaseID ||
		result.TargetID != request.Target.ID {
		return BackupEvidence{}, errors.New("production backup evidence identity mismatch")
	}
	if !identifierPattern.MatchString(result.BackupID) || !digestPattern.MatchString(result.ManifestSHA256) {
		return BackupEvidence{}, errors.New("production backup evidence is malformed")
	}
	return BackupEvidence{
		BackupID:        result.BackupID,
		ManifestSHA256:  result.ManifestSHA256,
		Verified:        result.Verified,
		Encrypted:       result.Encrypted,
		OffsiteVerified: result.OffsiteVerified,
	}, nil
}

func (p *ExternalProductionBackupProvider) Restore(
	ctx context.Context,
	project Project,
	request Request,
	backup BackupEvidence,
) (RollbackEvidence, error) {
	command, err := validateExternalBackupCommand(p.command)
	if err != nil {
		return RollbackEvidence{}, err
	}
	payload, err := json.Marshal(externalBackupRequest{
		SchemaVersion:  externalProviderSchemaVersion,
		Operation:      "restore-runtime-and-verify",
		ReleaseID:      request.ReleaseID,
		ManifestDigest: request.ManifestDigest,
		TargetID:       request.Target.ID,
		Project:        project.Name,
		Environment:    request.Target.Environment,
		BackupID:       backup.BackupID,
		BackupManifest: backup.ManifestSHA256,
	})
	if err != nil {
		return RollbackEvidence{}, errors.New("encode production rollback request")
	}
	output, err := p.run(ctx, command, append(payload, '\n'))
	if err != nil {
		return RollbackEvidence{}, errors.New("production rollback provider failed")
	}
	result, err := decodeExternalRollbackResult(output)
	if err != nil {
		return RollbackEvidence{}, err
	}
	if result.SchemaVersion != externalProviderSchemaVersion || result.ReleaseID != request.ReleaseID ||
		result.TargetID != request.Target.ID || result.BackupID != backup.BackupID ||
		result.Mode != request.Recovery.Mode {
		return RollbackEvidence{}, errors.New("production rollback evidence identity mismatch")
	}
	return RollbackEvidence{
		BackupID:       result.BackupID,
		Mode:           result.Mode,
		Restored:       result.Restored,
		HealthVerified: result.HealthVerified,
	}, nil
}

func validateExternalBackupCommand(command string) (string, error) {
	if command == "" || !filepath.IsAbs(command) {
		return "", errors.New("production backup command must be an absolute path")
	}
	resolved, err := filepath.EvalSymlinks(command)
	if err != nil {
		return "", errors.New("production backup command is unavailable")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("production backup command has unsafe ownership or permissions")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || !trustedParents(command) || !trustedParents(resolved) {
		return "", errors.New("production backup command must be owned by root")
	}
	return resolved, nil
}

// Only privileged operators may replace any directory leading to an enrolled executable.
func trustedParents(path string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
			return false
		}
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 {
			return false
		}
		if dir == "/" {
			return true
		}
	}
}

func providerCommand(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

type providerOutput struct {
	buffer bytes.Buffer
	cancel context.CancelFunc
}

func (out *providerOutput) Write(p []byte) (int, error) {
	if len(p) > maxBackupProviderOutput-out.buffer.Len() {
		out.cancel()
		return 0, errors.New("provider output exceeds limit")
	}
	return out.buffer.Write(p)
}

func runExternalBackupCommand(ctx context.Context, command string, payload []byte) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	process := providerCommand(ctx, command)
	process.Stdin = bytes.NewReader(payload)
	output := providerOutput{cancel: cancel}
	process.Stdout = &output
	if err := process.Run(); err != nil {
		return nil, err
	}
	return output.buffer.Bytes(), nil
}

func decodeExternalBackupResult(output []byte) (externalBackupResult, error) {
	var result externalBackupResult
	err := decodeBoundedJSON(output, maxBackupProviderOutput, &result)
	return result, err
}

func decodeExternalRollbackResult(output []byte) (externalRollbackResult, error) {
	var result externalRollbackResult
	err := decodeBoundedJSON(output, maxBackupProviderOutput, &result)
	return result, err
}

func decodeBoundedJSON(data []byte, limit int, dst any) error {
	if len(data) > limit {
		return errors.New("JSON response exceeds size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("decode evidence: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("evidence contains trailing JSON")
	}
	return nil
}
