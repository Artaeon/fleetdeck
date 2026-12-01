package db

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/releasejob"
)

func TestMaintenanceRecoveryHoldsTargetAndReturnsOnlyBoundTerminalReceipt(t *testing.T) {
	for _, code := range []string{releasejob.MaintenanceRecoveryRequired, releasejob.MaintenanceReleaseStateUnknown} {
		t.Run(code, func(t *testing.T) {
			db := openReleaseJobDB(t)
			ctx := context.Background()
			req := releaseJobRequest()
			req.SchemaVersion = 3
			hash, _ := releasejob.RequestSHA256(req)
			q := releasejob.StatusQuery{SchemaVersion: 3, JobID: req.JobID, RequestSHA256: hash}
			now := time.Now().UTC()
			if _, err := db.Reserve(ctx, req, hash, now); err != nil {
				t.Fatal(err)
			}
			if _, err := db.MaintenanceReceipt(ctx, q); err == nil {
				t.Fatal("running job must have no terminal receipt")
			}
			result := releasejob.Result{SchemaVersion: 3, RequestSHA256: hash, JobID: req.JobID, IdempotencyKey: req.IdempotencyKey,
				TargetID: req.Target.ID, ReleaseID: req.ReleaseID, Status: "failed", ErrorCode: code, FinishedAt: &now}
			if err := db.CompleteFailure(ctx, result); err != nil {
				t.Fatal(err)
			}
			raw, err := db.MaintenanceReceipt(ctx, q)
			expected, _ := json.Marshal(result)
			if err != nil || string(raw) != string(expected) {
				t.Fatal("failed receipt changed on read", err)
			}
			q.RequestSHA256 = "sha256:" + strings.Repeat("a", 64)
			if _, err := db.MaintenanceReceipt(ctx, q); err == nil {
				t.Fatal("wrong hash returned receipt")
			}
			next := releaseJobRequest()
			next.IdempotencyKey = "next-key"
			next.JobID = "next-job"
			nextHash, _ := releasejob.RequestSHA256(next)
			if _, err := db.Reserve(ctx, next, nextHash, now); !errors.Is(err, releasejob.ErrTargetBusy) {
				t.Fatal("v2 job bypassed v3 hold", err)
			}
			replay, err := db.Reserve(ctx, req, hash, now)
			if err != nil || replay.Result.ErrorCode != code {
				t.Fatal("failure not replayable", err)
			}
		})
	}
}

func TestQualifiedReceiptRejectsForgedDowngradeAndRetainsTarget(t *testing.T) {
	db := openReleaseJobDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	req := releaseJobRequest()
	req.SchemaVersion = 4
	hash, _ := releasejob.RequestSHA256(req)
	if _, err := db.Reserve(ctx, req, hash, now); err != nil {
		t.Fatal(err)
	}
	r := releasejob.Result{SchemaVersion: 4, RequestSHA256: hash, JobID: req.JobID, IdempotencyKey: req.IdempotencyKey, TargetID: req.Target.ID, ReleaseID: req.ReleaseID, Status: "failed", ErrorCode: releasejob.MaintenanceRecoveryRequired, FinishedAt: &now}
	for _, old := range []int{2, 3} {
		spoof := r
		spoof.SchemaVersion = old
		if db.CompleteFailure(ctx, spoof) == nil {
			t.Fatal("lower version cleared reservation")
		}
		spoof.Status = "succeeded"
		if db.CompleteSuccess(ctx, spoof, req.ManifestDigest) == nil {
			t.Fatal("lower version forged success")
		}
	}
	if err := db.CompleteFailure(ctx, r); err != nil {
		t.Fatal(err)
	}
	q := releasejob.StatusQuery{SchemaVersion: 3, JobID: req.JobID, RequestSHA256: hash}
	if _, err := db.MaintenanceReceipt(ctx, q); err == nil {
		t.Fatal("cross-schema receipt accepted")
	}
	q.SchemaVersion = 4
	raw, err := db.MaintenanceReceipt(ctx, q)
	expected, _ := json.Marshal(r)
	if err != nil || string(raw) != string(expected) {
		t.Fatal("terminal receipt changed", err)
	}
	for _, version := range []int{2, 3, 4} {
		next := req
		next.SchemaVersion = version
		next.JobID = "other"
		next.IdempotencyKey = "other"
		nextHash, _ := releasejob.RequestSHA256(next)
		if _, err := db.Reserve(ctx, next, nextHash, now); !errors.Is(err, releasejob.ErrTargetBusy) {
			t.Fatal("job bypassed durable hold", version, err)
		}
	}
}
