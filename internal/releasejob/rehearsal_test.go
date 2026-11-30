package releasejob

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

func rehearsalFixture(t *testing.T) rehearsalWork {
	t.Helper()
	job := validRequest(t)
	configureProductionRequest(&job)
	previous := "previous"
	job.Target.ExpectedCurrentReleaseID = &previous
	return rehearsalWork{Version: 1, Challenge: uuid.NewString(), SourceBoot: "sha256:" + strings.Repeat("1", 64), Project: "calendar", Job: job, BackupID: "backup", Manifest: "sha256:" + strings.Repeat("2", 64), MigrationService: "api", MigrationArgs: []string{"migrate"}}
}
func TestWorkerReceiptAndFailureBoundaries(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pinned := string(ssh.MarshalAuthorizedKey(verifier))
	work := rehearsalFixture(t)
	workerBoot := "sha256:" + strings.Repeat("b", 64)
	phases := []string{"restore-offsite", "apply-candidate", "check-candidate", "start-previous", "check-previous", "cleanup"}
	run := func(w rehearsalWork, boot, fail string) ([]byte, []string, error) {
		t.Helper()
		data, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		var receipt bytes.Buffer
		var calls []string
		err = runRehearsal(context.Background(), bytes.NewReader(data), &receipt, work.Job.Target.ID, work.Project, boot, private, func(_ context.Context, phase string, _ []byte) error {
			calls = append(calls, phase)
			if phase == fail {
				return errors.New("failed")
			}
			return nil
		})
		return receipt.Bytes(), calls, err
	}
	receipt, calls, err := run(work, workerBoot, "")
	if err != nil || !slices.Equal(calls, phases) {
		t.Fatalf("calls=%v err=%v", calls, err)
	}
	if _, err := verifyReceipt(receipt, work, pinned); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*rehearsalWork){
		func(w *rehearsalWork) { w.Challenge = uuid.NewString() }, func(w *rehearsalWork) { w.SourceBoot = workerBoot }, func(w *rehearsalWork) { w.Manifest += "0" },
		func(w *rehearsalWork) { w.Job.ReleaseID = "other" }, func(w *rehearsalWork) { v := "other"; w.Job.Target.ExpectedCurrentReleaseID = &v }, func(w *rehearsalWork) { w.MigrationArgs = []string{"different"} },
	} {
		w := work
		change(&w)
		if _, err := verifyReceipt(receipt, w, pinned); err == nil {
			t.Fatal("accepted different work")
		}
	}
	var parsed rehearsalReceipt
	if err := json.Unmarshal(receipt, &parsed); err != nil {
		t.Fatal(err)
	}
	parsed.Signature[0] ^= 1
	tampered, _ := json.Marshal(parsed)
	if _, err := verifyReceipt(tampered, work, pinned); err == nil {
		t.Fatal("invalid signature accepted")
	}
	for i, phase := range phases {
		raw, steps, err := run(work, workerBoot, phase)
		want := slices.Clone(phases[:i+1])
		if phase != "cleanup" {
			want = append(want, "cleanup")
		}
		if err == nil || len(raw) != 0 || !slices.Equal(steps, want) {
			t.Fatalf("%s calls=%v err=%v", phase, steps, err)
		}
	}
	wrong := work
	wrong.Project = "another"
	for _, x := range []struct {
		work rehearsalWork
		boot string
	}{{wrong, workerBoot}, {work, work.SourceBoot}} {
		_, calls, err := run(x.work, x.boot, "")
		if err == nil || len(calls) != 0 {
			t.Fatal("accepted wrong worker or project")
		}
	}
}
func (r *fakeRuntime) Rehearse(context.Context, Request, BackupEvidence) (VerifiedRehearsal, error) {
	return VerifiedRehearsal{RehearsalEvidence: RehearsalEvidence{Challenge: "fixture"}}, r.step("rehearsal")
}
func TestExecutorRequiresRehearsalBeforeApplyingProduction(t *testing.T) {
	for _, failure := range []string{"backup", "rehearsal", ""} {
		e, store, r := readyHarness(t)
		w := rehearsalFixture(t)
		store.current = w.Job.Target.ExpectedCurrentReleaseID
		r.preflight.RehearsalRequired = true
		r.failStep = failure
		result, err := e.Execute(context.Background(), w.Job)
		if failure == "" {
			if err != nil || result.Rehearsal == nil || strings.Join(r.calls, ",") != "preflight,backup,rehearsal,apply,health" {
				t.Fatalf("result=%+v calls=%v err=%v", result, r.calls, err)
			}
		} else if err == nil || slices.Contains(r.calls, "apply") || slices.Contains(r.calls, "rollback") || store.failed == nil || result.FailedStep != failure {
			t.Fatalf("result=%+v calls=%v", result, r.calls)
		}
	}
}
