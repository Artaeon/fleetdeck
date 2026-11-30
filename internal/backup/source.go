package backup

import (
	"fmt"
	"os"
	"path/filepath"
)

// Capture previous versions of replaced files before publishing the manifest.
func addSourceFiles(projectPath, backupPath string, names []string, manifest *Manifest) error {
	root, err := os.OpenRoot(projectPath)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	for _, c := range manifest.Components {
		if c.Type == "config" {
			seen[c.Name] = true
		}
	}
	for _, name := range names {
		if seen[name] {
			continue
		}
		if info, err := root.Lstat(name); err == nil && info.IsDir() {
			continue
		}
		if err = checkPath(root, name, false, false); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		dest := filepath.Join("config", name)
		size, checksum, err := copyOpenedFileWithChecksum(f, filepath.Join(backupPath, dest), false)
		f.Close()
		if err != nil {
			return fmt.Errorf("snapshot source file: %w", err)
		}
		manifest.Components = append(manifest.Components, ComponentInfo{Type: "config", Name: name, Path: dest, SizeBytes: size, Checksum: checksum})
		seen[name] = true
	}
	return nil
}
