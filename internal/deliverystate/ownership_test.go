package deliverystate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivatePolicyRejectsReplaceableParents(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	if !OwnedDir(private) {
		t.Fatal("private tree rejected")
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(private, alias); err != nil {
		t.Fatal(err)
	}
	if OwnedDir(alias) {
		t.Fatal("followed directory symlink")
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if OwnedDir(private) {
		t.Fatal("replaceable parent accepted")
	}
}
