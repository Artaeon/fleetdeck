package backup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/google/uuid"
	"github.com/hiddeco/sshsig"
	"golang.org/x/crypto/ssh"
)

// Exercise the full OpenSSH verifier with fresh test credentials and controlled
// authenticator flags. Human interaction with a physical token is a separate test.
type testCredential struct {
	public  ssh.PublicKey
	private ed25519.PrivateKey
	flags   byte
}

func credential(t *testing.T) *testCredential {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Type        string
		Public      []byte
		Application string
	}{ssh.KeyAlgoSKED25519, pub, "ssh:"}))
	if err != nil {
		t.Fatal(err)
	}
	return &testCredential{key, priv, 5}
}
func (s *testCredential) PublicKey() ssh.PublicKey { return s.public }
func (s *testCredential) Sign(_ io.Reader, data []byte) (*ssh.Signature, error) {
	app, msg := sha256.Sum256([]byte("ssh:")), sha256.Sum256(data)
	fields := ssh.Marshal(struct {
		Flags   byte
		Counter uint32
	}{s.flags, 1})
	payload := append(append(app[:], fields...), msg[:]...)
	return &ssh.Signature{Format: s.public.Type(), Blob: ed25519.Sign(s.private, payload), Rest: fields}, nil
}
func TestRegisteredRestoreRequiresTwoBoundSingleUseApprovals(t *testing.T) {
	database := newTestDB(t)
	p := createProject(t, database, "calendar")
	p.ProjectPath = t.TempDir()
	dir := t.TempDir()
	content := []byte("restored")
	comp := ComponentInfo{Type: "config", Name: ".env", Path: "config", SizeBytes: int64(len(content)), Checksum: fmt.Sprintf("%x", sha256.Sum256(content))}
	manifest, err := json.Marshal(Manifest{Version: currentManifestVersion, ProjectName: p.Name, Domain: p.Domain, Components: []ComponentInfo{comp}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"manifest.json": manifest, "config": content} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := &db.BackupRecord{ID: uuid.NewString(), ProjectID: p.ID, Path: dir, ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
	a, bob := credential(t), credential(t)
	policy := &config.RestoreApprovalPolicy{HostID: "primary", Signers: map[string]string{"alice": string(ssh.MarshalAuthorizedKey(a.public)), "bob": string(ssh.MarshalAuthorizedKey(bob.public))}}
	cfg := &config.Config{}
	cfg.Backup.RestoreApproval = policy
	opts := RestoreOptions{FilesOnly: true, NoStart: true}
	document, err := PrepareRestore(cfg, database, p, b, opts)
	if err != nil {
		t.Fatal(err)
	}
	var challenge restoreChallenge
	if err = json.Unmarshal(document, &challenge); err != nil {
		t.Fatal(err)
	}
	id := challenge.ID
	approve := func(s ssh.Signer, body []byte, namespace string) error {
		t.Helper()
		sig, err := sshsig.Sign(bytes.NewReader(body), s, sshsig.HashSHA512, namespace)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ApproveRestore(cfg, database, id, sshsig.Armor(sig))
		return err
	}
	restore := func(scope RestoreOptions) error { return RestoreRegistered(cfg, database, p, b, scope, id, "") }
	if restore(opts) == nil {
		t.Fatal("accepted unsigned restore")
	}
	for _, flags := range []byte{0, 1, 4} {
		a.flags = flags
		if approve(a, document, restoreNamespace) == nil {
			t.Errorf("accepted flags %x", flags)
		}
	}
	a.flags = 5
	if approve(a, document, "another-operation") == nil || approve(a, append(bytes.Clone(document), ' '), restoreNamespace) == nil {
		t.Fatal("accepted a signature for different work")
	}
	if approve(credential(t), document, restoreNamespace) == nil {
		t.Fatal("accepted unknown credential")
	}
	for i := 0; i < 2; i++ {
		if err := approve(a, document, restoreNamespace); err != nil {
			t.Fatal(err)
		}
	}
	if restore(opts) == nil {
		t.Fatal("one signer satisfied quorum")
	}
	if err := approve(bob, document, restoreNamespace); err != nil {
		t.Fatal(err)
	}
	if restore(RestoreOptions{NoStart: true}) == nil {
		t.Fatal("allowed broader restore")
	}
	policy.HostID = "other"
	if restore(opts) == nil {
		t.Fatal("accepted another host")
	}
	policy.HostID = "primary"
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(bytes.Clone(manifest), ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if restore(opts) == nil {
		t.Fatal("accepted changed manifest")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.ProjectPath, ".env")); !os.IsNotExist(err) {
		t.Fatal("premature write")
	}
	putFakeDockerOnPath(t, "exit 0\n")
	if err := restore(opts); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(filepath.Join(p.ProjectPath, ".env"))
	if err != nil || !bytes.Equal(content, actual) {
		t.Fatalf("restored data: %v", err)
	}
	if restore(opts) == nil || approve(bob, document, restoreNamespace) == nil {
		t.Fatal("accepted consumed request")
	}
}
