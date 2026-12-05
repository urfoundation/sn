//go:build linux || darwin

package validator

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The count is the validator's own: over a sealed intent history, with inputs,
// a closure and a crash's leftover temporary beside it, it equals what the
// startup history reader charges for the inputs and closures plus what the
// intent store's read charges for the intent file, its segments and every
// referenced artifact and envelope, all against max_history_bytes.
func TestValidatorHistoryCountsWhatTheValidatorCharges(t *testing.T) {
	history := newIntentV2SegmentTestHistory(t)
	history.sealLimit = 128 * 1024
	for len(history.live().Segments) == 0 {
		history.begin()
		if len(history.all) > 64 {
			t.Fatal("the short history never sealed")
		}
	}
	history.begin()
	store := history.store
	bounds := store.v2.runtime.cfg.EvidenceV2.Bounds
	bounds.MaxInputJournalBytes, bounds.MaxClosureBytes = 1024*1024, 1024*1024
	stateDir := store.stateDir
	// Epochs and operators the fixture's own retained inputs do not use.
	for epoch, noID := range map[uint64]uint64{900001: 77, 900002: 77, 900003: 78} {
		encoded := []byte(fmt.Sprintf("{\"opaque_history_input\":%d}\n", epoch))
		if err := writeReleaseMeasurementInputV2(releaseMeasurementInputV2Path(stateDir, epoch, noID), encoded, 1024); err != nil {
			t.Fatal(err)
		}
	}
	temporary := filepath.Join(stateDir, "measurements", "inputs", ".compact-input-"+strings.Repeat("ab", 16))
	if err := os.WriteFile(temporary, bytes.Repeat([]byte{'x'}, 333), 0o600); err != nil {
		t.Fatal(err)
	}
	closure := AttemptSettlementClosureV2Path(stateDir, 900042)
	if err := ensurePrivateStateDir(filepath.Dir(closure)); err != nil {
		t.Fatal(err)
	}
	if err := atomicStateWrite(closure, []byte("{\"opaque_closure\":true}\n"), 0o400); err != nil {
		t.Fatal(err)
	}

	files, err := readReleaseEvidenceV2HistoryFiles(t.Context(), stateDir, bounds, releaseMeasurementInputV2ReadHooks{})
	if err != nil {
		t.Fatal(err)
	}
	var immutableBytes, immutableFiles uint64
	for _, directory := range files.directories {
		for _, state := range directory.entries {
			immutableBytes += uint64(state.size)
			immutableFiles++
		}
	}
	if err := files.close(); err != nil {
		t.Fatal(err)
	}
	history.trust()
	read, err := store.readV2(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	referenceBytes := bounds.MaxHistoryBytes - read.custody.remaining
	intents := uint64(len(read.all))
	if err := read.custody.close(); err != nil {
		t.Fatal(err)
	}

	usage, err := readValidatorHistoryUsage(t.Context(), stateDir, bounds)
	if err != nil {
		t.Fatal(err)
	}
	segments := uint64(len(history.live().Segments))
	if usage.Inputs.Files < 4 || usage.Closures.Files < 1 || usage.Inputs.Files+usage.Closures.Files != immutableFiles || usage.Inputs.Bytes+usage.Closures.Bytes != immutableBytes {
		t.Fatalf("inputs and closures count %d bytes in %d+%d files, the startup reader %d in %d", usage.Inputs.Bytes+usage.Closures.Bytes, usage.Inputs.Files, usage.Closures.Files, immutableBytes, immutableFiles)
	}
	if segments == 0 || usage.Intents.Files != 1+segments || usage.IntentCount != intents || usage.IntentCount != uint64(len(history.all)) || usage.Artifacts.Files != 2*intents {
		t.Fatalf("the intent history counts %d files and %d intents, want %d and %d", usage.Intents.Files, usage.IntentCount, 1+segments, intents)
	}
	if usage.Intents.Bytes+usage.Artifacts.Bytes != referenceBytes {
		t.Fatalf("the intent history and artifacts count %d bytes, the intent store charges %d", usage.Intents.Bytes+usage.Artifacts.Bytes, referenceBytes)
	}
	if usage.Limit != bounds.MaxHistoryBytes || usage.Total() != immutableBytes+referenceBytes {
		t.Fatalf("total %d of %d, want %d of %d", usage.Total(), usage.Limit, immutableBytes+referenceBytes, bounds.MaxHistoryBytes)
	}
}

// The command finds the history through a home's configuration, or a
// configuration's relative state_dir, and only reads: it creates nothing.
func TestValidatorHistoryCommandReadsAHomeAndAConfiguration(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := validatorHome{root: filepath.Join(root, "home")}
	if err := os.MkdirAll(home.State(), 0o700); err != nil {
		t.Fatal(err)
	}
	encoded := []byte("{\"opaque_history_input\":true}\n")
	for _, epoch := range []uint64{7, 8} {
		if err := writeReleaseMeasurementInputV2(releaseMeasurementInputV2Path(home.State(), epoch, 1), encoded, 1024); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(home.Activation(), 0o700); err != nil {
		t.Fatal(err)
	}
	document := func(stateDir string) []byte {
		return []byte(fmt.Sprintf("state_dir: %s\nevidence_v2:\n  bounds:\n    max_control_bytes: 67108864\n    max_history_bytes: 34359738368\n", stateDir))
	}
	if err := os.WriteFile(home.RunConfig(), document(home.State()), 0o600); err != nil {
		t.Fatal(err)
	}
	relative := filepath.Join(home.Root(), "hand.yml")
	if err := os.WriteFile(relative, document("runtime/state"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("  measurement inputs: %d bytes in 2 files\n", 2*len(encoded))
	for _, args := range [][]string{{"--home=" + home.Root()}, {"--config=" + home.RunConfig()}, {"--config=" + relative}} {
		var stdout, stderr bytes.Buffer
		if code := runValidatorHistoryCommand(context.Background(), args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), want) || !strings.Contains(stdout.String(), "  intent history: 0 bytes in 0 files, 0 intents\n") ||
			!strings.Contains(stdout.String(), fmt.Sprintf("  total: %d of 34359738368 bytes\n", 2*len(encoded))) || !strings.HasPrefix(stdout.String(), "history: 0.00 GiB of 32.00 GiB (0.0%)\n") {
			t.Fatalf("%v printed:\n%s", args, stdout.String())
		}
	}
	for _, path := range []string{filepath.Join(home.State(), "steering-intents.json"), filepath.Join(home.State(), "settlement-closures-v2"), filepath.Join(home.State(), steeringIntentSegmentDirectory)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("the count created %s: %v", path, err)
		}
	}
	for _, args := range [][]string{{"--home=" + home.Root(), "--config=" + relative}, {"extra"}, {"--unknown"}} {
		var stdout, stderr bytes.Buffer
		if code := runValidatorHistoryCommand(context.Background(), args, &stdout, &stderr); code != 2 {
			t.Fatalf("%v: exit %d, want a usage error", args, code)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runValidatorHistoryCommand(context.Background(), []string{"--home=" + filepath.Join(root, "none")}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "no validator is set up") {
		t.Fatalf("a missing home: exit %d: %s", code, stderr.String())
	}
}
