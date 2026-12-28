package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const repositoryRoot = "../.."

func TestParityVectorsAreCurrent(t *testing.T) {
	files, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		got, err := os.ReadFile(filepath.Join(repositoryRoot, path))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale; run `go run ./tools/parityvectors` from the repository root", path)
		}
	}
}

// The peer review scripts need the standard library alone, so their test runs
// wherever python3 is. guardian_associate_test.py needs the bittensor SDK and is
// run by hand, as its header says.
func TestPeerReviewPythonMatchesVectors(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	command := exec.Command(python, "-B", "crypto_parity_test.py", "-v")
	command.Dir = filepath.Join(repositoryRoot, "sim-testnet/peerreview/verify")
	output, err := command.CombinedOutput()
	t.Logf("%s", output)
	if err != nil {
		t.Fatal(err)
	}
}
