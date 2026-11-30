package releasejob

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

// The complete request, including the policy-owned migration command, is bound
// to a fresh challenge. A signed receipt is valid for this work item only.
type rehearsalWork struct {
	Version             int      `json:"version"`
	Challenge           string   `json:"challenge"`
	SourceBoot          string   `json:"source_boot_sha256"`
	Project             string   `json:"project"`
	Job                 Request  `json:"job"`
	BackupID            string   `json:"backup_id"`
	Manifest            string   `json:"backup_manifest_sha256"`
	MigrationService    string   `json:"migration_service,omitempty"`
	MigrationEntrypoint string   `json:"migration_entrypoint,omitempty"`
	MigrationArgs       []string `json:"migration_args,omitempty"`
}

// The persisted proof retains the worker signature and its enrolled fingerprint.
type VerifiedRehearsal struct {
	RehearsalEvidence
	PreviousReleaseID string `json:"previous_release_id"`
	SourceBoot        string `json:"source_boot_sha256"`
	WorkerFingerprint string `json:"worker_fingerprint"`
	Signature         []byte `json:"signature"`
}
type RehearsalEvidence struct {
	WorkDigest string `json:"work_sha256"`
	Challenge  string `json:"challenge"`
	WorkerBoot string `json:"worker_boot_sha256"`
	RestoreMS  int64  `json:"restore_ms"`
	TotalMS    int64  `json:"total_ms"`
}
type rehearsalReceipt struct {
	Evidence  RehearsalEvidence `json:"evidence"`
	Signature []byte            `json:"signature"`
}

func bootIdentity() (string, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("Linux boot identity unavailable")
	}
	if _, err := uuid.Parse(string(bytes.TrimSpace(raw))); err != nil {
		return "", errors.New("invalid Linux boot identity")
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(bytes.TrimSpace(raw))), nil
}
func rehearsalDigest(work rehearsalWork) (string, error) {
	data, err := json.Marshal(work)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}
func receiptMessage(e RehearsalEvidence) ([]byte, error) {
	data, err := json.Marshal(e)
	return append([]byte("fleetdeck-recovery-rehearsal-v1\n"), data...), err
}

func (r *ComposeRuntime) Rehearse(ctx context.Context, job Request, backup BackupEvidence) (VerifiedRehearsal, error) {
	target, err := r.resolve(job)
	if err != nil {
		return VerifiedRehearsal{}, err
	}
	policy := target.policy.Rehearsal
	if policy == nil || job.Target.ExpectedCurrentReleaseID == nil {
		return VerifiedRehearsal{}, errors.New("missing recovery rehearsal policy")
	}
	if err := policy.Validate(); err != nil {
		return VerifiedRehearsal{}, err
	}
	boot, err := bootIdentity()
	if err != nil {
		return VerifiedRehearsal{}, err
	}
	work := rehearsalWork{Version: 1, Challenge: uuid.NewString(), SourceBoot: boot, Project: target.project.Name, Job: job, BackupID: backup.BackupID, Manifest: backup.ManifestSHA256}
	if job.Migration.Mode == "preflight-and-apply" {
		work.MigrationService = target.policy.MigrationService
		work.MigrationEntrypoint = target.policy.MigrationEntrypoint
		work.MigrationArgs = target.policy.MigrationArgs
	}
	command, err := validateExternalBackupCommand(policy.Command)
	if err != nil {
		return VerifiedRehearsal{}, err
	}
	data, err := json.Marshal(work)
	if err != nil {
		return VerifiedRehearsal{}, err
	}
	deadline, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	raw, err := runExternalBackupCommand(deadline, command, data)
	if err != nil {
		return VerifiedRehearsal{}, errors.New("recovery rehearsal transport failed")
	}
	return verifyReceipt(raw, work, policy.WorkerKey)
}
func verifyReceipt(raw []byte, work rehearsalWork, keyText string) (VerifiedRehearsal, error) {
	var receipt rehearsalReceipt
	if err := decodeBoundedJSON(raw, maxBackupProviderOutput, &receipt); err != nil {
		return VerifiedRehearsal{}, err
	}
	e := receipt.Evidence
	digest, err := rehearsalDigest(work)
	if err != nil || work.Job.Target.ExpectedCurrentReleaseID == nil || e.WorkDigest != digest || e.Challenge != work.Challenge || !digestPattern.MatchString(e.WorkerBoot) || e.WorkerBoot == work.SourceBoot || e.RestoreMS < 0 || e.TotalMS < e.RestoreMS || e.TotalMS > int64((20*time.Minute)/time.Millisecond) {
		return VerifiedRehearsal{}, errors.New("rehearsal evidence does not match the release and independent worker")
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keyText))
	if err != nil || key.Type() != ssh.KeyAlgoED25519 {
		return VerifiedRehearsal{}, errors.New("invalid rehearsal verification key")
	}
	pub := key.(ssh.CryptoPublicKey).CryptoPublicKey().(ed25519.PublicKey)
	message, err := receiptMessage(e)
	if err != nil || !ed25519.Verify(pub, message, receipt.Signature) {
		return VerifiedRehearsal{}, errors.New("invalid rehearsal signature")
	}
	return VerifiedRehearsal{RehearsalEvidence: e, PreviousReleaseID: *work.Job.Target.ExpectedCurrentReleaseID, SourceBoot: work.SourceBoot, WorkerFingerprint: ssh.FingerprintSHA256(key), Signature: receipt.Signature}, nil
}

type rehearsalStep func(context.Context, string, []byte) error

// RunRehearsal runs on a dedicated Linux VM. The service selects all paths and
// the exact target at enrollment. The incoming request supplies data only.
func RunRehearsal(ctx context.Context, input io.Reader, out io.Writer, target, project, adapter, keyFile string) error {
	boot, err := bootIdentity()
	if err != nil {
		return err
	}
	executable, err := validateExternalBackupCommand(adapter)
	if err != nil {
		return err
	}
	resolvedKey, err := filepath.EvalSymlinks(keyFile)
	if err != nil || resolvedKey != keyFile || !filepath.IsAbs(keyFile) || !trustedParents(keyFile) {
		return errors.New("unsafe worker key path")
	}
	f, err := os.OpenFile(keyFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return errors.New("worker signing key must be private")
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || (owner.Uid != 0 && int(owner.Uid) != os.Geteuid()) {
		return errors.New("untrusted worker key owner")
	}
	data, err := io.ReadAll(io.LimitReader(input, MaxRequestSize+1))
	if err != nil {
		return err
	}
	if len(data) > MaxRequestSize {
		return errors.New("rehearsal request exceeds size limit")
	}
	// One worker credential serves one rehearsal at a time. The kernel
	// releases the lock if the worker exits during a restore or migration.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("rehearsal worker is busy")
	}
	keyBytes, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(keyBytes) > 16384 {
		return errors.New("invalid worker signing key")
	}
	key, err := ssh.ParseRawPrivateKey(keyBytes)
	if err != nil {
		return errors.New("cannot load worker signing key")
	}
	ed, ok := key.(*ed25519.PrivateKey)
	if !ok {
		return errors.New("worker requires an Ed25519 signing key")
	}
	run := func(stepCtx context.Context, phase string, body []byte) error {
		cmd := providerCommand(stepCtx, executable, phase)
		cmd.Stdin = bytes.NewReader(body)
		// A nil stream connects the adapter to the null device.
		return cmd.Run()
	}
	return runRehearsal(ctx, data, out, target, project, boot, *ed, run)
}
func runRehearsal(ctx context.Context, data []byte, out io.Writer, target, project, boot string, key ed25519.PrivateKey, step rehearsalStep) error {
	var work rehearsalWork
	if err := decodeBoundedJSON(data, MaxRequestSize, &work); err != nil {
		return err
	}
	nonce, err := uuid.Parse(work.Challenge)
	if err != nil || nonce.String() != work.Challenge || work.Version != 1 || !digestPattern.MatchString(work.SourceBoot) || work.SourceBoot == boot || work.Job.Target.ID != target || work.Job.Target.Environment != "production" || work.Job.Target.ExpectedCurrentReleaseID == nil || work.Project != project || !identifierPattern.MatchString(work.Project) || !identifierPattern.MatchString(work.BackupID) || !digestPattern.MatchString(work.Manifest) {
		return errors.New("invalid or local recovery rehearsal target")
	}
	if err := work.Job.Validate(); err != nil {
		return err
	}
	if work.Job.Migration.Mode == "preflight-and-apply" && (!identifierPattern.MatchString(work.MigrationService) || len(work.MigrationArgs) == 0 || len(work.MigrationArgs) > 128) {
		return errors.New("missing migration policy")
	}
	if work.MigrationEntrypoint != "" && !config.ValidMigrationEntrypoint(work.MigrationEntrypoint) {
		return errors.New("invalid migration entrypoint")
	}
	if work.Job.Migration.Mode == "none" && (work.MigrationService != "" || work.MigrationEntrypoint != "" || len(work.MigrationArgs) != 0) {
		return errors.New("unexpected migration policy")
	}
	for _, arg := range work.MigrationArgs {
		if arg == "" || len(arg) > 512 || strings.ContainsRune(arg, 0) {
			return errors.New("invalid migration argument")
		}
	}
	digest, err := rehearsalDigest(work)
	if err != nil {
		return err
	}
	evidence := RehearsalEvidence{WorkDigest: digest, Challenge: work.Challenge, WorkerBoot: boot}
	start := time.Now()
	deadline, cancel := context.WithTimeout(ctx, 18*time.Minute)
	defer cancel()
	phases := []string{"restore-offsite", "apply-candidate", "check-candidate", "start-previous", "check-previous"}
	for _, phase := range phases {
		if err = step(deadline, phase, data); err != nil {
			err = fmt.Errorf("rehearsal failed during %s", phase)
			break
		}
		if phase == "restore-offsite" {
			evidence.RestoreMS = time.Since(start).Milliseconds()
		}
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer stop()
	if cleanErr := step(cleanup, "cleanup", data); cleanErr != nil {
		return errors.Join(err, errors.New("rehearsal cleanup failed"))
	}
	if err != nil {
		return err
	}
	if err := deadline.Err(); err != nil {
		return err
	}
	evidence.TotalMS = time.Since(start).Milliseconds()
	message, err := receiptMessage(evidence)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(rehearsalReceipt{Evidence: evidence, Signature: ed25519.Sign(key, message)})
}
