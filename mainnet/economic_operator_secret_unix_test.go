//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The secret file is the monitor's own regular file, with one link and mode
// 0600 or narrower, holding one line; a final link is not followed.
func TestEconomicOperatorSecretFileCustody(t *testing.T) {
	directory := t.TempDir()
	write := func(name string, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	secret := write("operator-secret", "synthetic-operator-secret\n", 0o600)
	if value, err := readEconomicOperatorSecret(secret); err != nil || value != "synthetic-operator-secret" {
		t.Fatal("the private secret file was not read", value, err)
	}
	if value, err := readEconomicOperatorSecret(write("owner-only", "synthetic-operator-secret", 0o400)); err != nil || value != "synthetic-operator-secret" {
		t.Fatal("a read-only secret without a line break was not read", value, err)
	}
	link := filepath.Join(directory, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"group readable": write("group-readable", "synthetic-operator-secret\n", 0o640),
		"world readable": write("world-readable", "synthetic-operator-secret\n", 0o604),
		"empty":          write("empty", "", 0o600),
		"a bare newline": write("newline", "\n", 0o600),
		"two lines":      write("two-lines", "synthetic\noperator-secret\n", 0o600),
		"oversized":      write("oversized", string(make([]byte, economicOperatorSecretMaximumBytes+1)), 0o600),
		"a final link":   link,
		"a directory":    directory,
		"missing":        filepath.Join(directory, "missing"),
	} {
		if value, err := readEconomicOperatorSecret(path); err == nil || value != "" {
			t.Fatalf("%s was read as the operator secret", name)
		}
	}
	if err := os.Link(secret, filepath.Join(directory, "second-link")); err != nil {
		t.Fatal(err)
	}
	if value, err := readEconomicOperatorSecret(secret); err == nil || value != "" {
		t.Fatal("a secret file with a second link was read")
	}
}
