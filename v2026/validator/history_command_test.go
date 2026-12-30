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
	"time"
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

// The ledger report is the ledger's own count: the head its append checks
// compare with the record, trail and raw byte caps, and the record store's
// per-file accounting, every entry against the file cap and the metadata
// reserve plus every non-metadata file against the byte cap.
func TestValidatorLedgerUsageCountsWhatTheLedgerChecks(t *testing.T) {
	fixture, _, _ := newAttemptSealBatchFixture(t, 3)
	ledger := fixture.ledger
	stateDir := filepath.Dir(ledger.path)
	head, err := ledger.Head()
	if err != nil {
		t.Fatal(err)
	}
	store, ok := ledger.disk.(*attemptRecordStore)
	if !ok {
		t.Fatal("the fixture ledger has no record store")
	}
	store.disk.stateLock.Lock()
	files, stored := uint64(len(store.disk.sizes)), uint64(attemptStoreMetadataReserve)
	for name, size := range store.disk.sizes {
		if !attemptStoreMetadataName(name) {
			stored += size
		}
	}
	storeHead := store.head
	store.disk.stateLock.Unlock()
	limits := attemptLedgerDiskTestLimits()
	usage, err := readValidatorLedgerUsage(validatorHistoryOperator{noID: ledger.identity.NoID, stateDir: stateDir}, limits)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Head != head || usage.Head.LastSequence != storeHead.LastSequence || usage.Head.RecordBytes != storeHead.RecordBytes || usage.Head.TrailCount != storeHead.TrailCount {
		t.Fatalf("ledger head %+v, the ledger's own %+v", usage.Head, head)
	}
	if head.TrailCount != 3 || head.LastSequence != uint64(len(fixture.recordTs)) {
		t.Fatalf("the fixture ledger holds %d trails in %d records", head.TrailCount, head.LastSequence)
	}
	if usage.StorageFiles != files || usage.StorageBytes != stored || usage.Limits != limits {
		t.Fatalf("stored %d bytes in %d files, the record store counts %d in %d", usage.StorageBytes, usage.StorageFiles, stored, files)
	}
}

// The ledger's rate is the record sequence its measurement inputs cut at, over
// the newest input and the newest one a window older; each cap's projection
// grows at that cap's own use per record.
func TestValidatorHistoryCommandProjectsTheLedgerCaps(t *testing.T) {
	fixture, _, _ := newAttemptSealBatchFixture(t, 3)
	ledgerDir := filepath.Dir(fixture.ledger.path)
	noID := fixture.ledger.identity.NoID
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	inputs := filepath.Join(stateDir, "measurements", "inputs")
	if err := os.MkdirAll(inputs, 0o700); err != nil {
		t.Fatal(err)
	}
	// Whole seconds keep each input exactly its age from the newest.
	now := time.Now().Truncate(time.Second)
	for index, input := range []struct {
		epoch, sequence uint64
		age             time.Duration
	}{{100, 1000, 10 * 24 * time.Hour}, {101, 2000, 7 * 24 * time.Hour}, {102, 5000, 3 * 24 * time.Hour}, {103, 9000, 0}} {
		path := releaseMeasurementInputV2Path(stateDir, input.epoch, noID)
		raw := []byte(fmt.Sprintf("{\"schema\":\"opaque\",\"measurement_input\":{\"no_id\":%d,\"attempt_cut_v2\":{\"last_sequence\":%d}}}\n", noID, input.sequence))
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-input.age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatalf("input %d: %v", index, err)
		}
	}
	// Another operator's input is not this ledger's.
	if err := os.WriteFile(releaseMeasurementInputV2Path(stateDir, 104, noID+1), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rate, err := readValidatorLedgerRate(t.Context(), stateDir, noID, validatorHistoryRateWindow)
	if err != nil || rate < 999.99 || rate > 1000.01 {
		t.Fatalf("records a day %v: %v", rate, err)
	}
	limits := attemptLedgerDiskTestLimits()
	config := filepath.Join(root, "validator.yml")
	document := fmt.Sprintf("state_dir: %s\noperators:\n  - no_id: %d\n    state_dir: %s\nevidence_v2:\n  bounds:\n    max_control_bytes: 67108864\n    max_history_bytes: 34359738368\n    disk:\n      maxrecordcount: %d\n      maxtrailcount: %d\n      maxrawrecordbytes: %d\n      maxstoragebytes: %d\n      maxstoragefiles: %d\n",
		stateDir, noID, ledgerDir, limits.MaxRecordCount, limits.MaxTrailCount, limits.MaxRawRecordBytes, limits.MaxStorageBytes, limits.MaxStorageFiles)
	if err := os.WriteFile(config, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runValidatorHistoryCommand(t.Context(), []string{"--config=" + config}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	usage, err := readValidatorLedgerUsage(validatorHistoryOperator{noID: noID, stateDir: ledgerDir}, limits)
	if err != nil {
		t.Fatal(err)
	}
	head := usage.Head
	for _, want := range []string{
		fmt.Sprintf("attempt ledger of operator %d: %s\n", noID, ledgerDir),
		"  rate: about 1000 records a day over the last seven days\n",
		fmt.Sprintf("  trails: %d of %d (%.1f%%), full in about %.0f days, around ", head.TrailCount, limits.MaxTrailCount, 100*float64(head.TrailCount)/float64(limits.MaxTrailCount), validatorDaysToCap(head.TrailCount, limits.MaxTrailCount, 1000*float64(head.TrailCount)/float64(head.LastSequence))),
		fmt.Sprintf("  records: %d of %d (%.1f%%), full in about %.0f days, around ", head.LastSequence, limits.MaxRecordCount, 100*float64(head.LastSequence)/float64(limits.MaxRecordCount), validatorDaysToCap(head.LastSequence, limits.MaxRecordCount, 1000)),
		fmt.Sprintf("  record bytes: %d of %d (", head.RecordBytes, limits.MaxRawRecordBytes),
		fmt.Sprintf("  stored bytes: %d of %d (", usage.StorageBytes, limits.MaxStorageBytes),
		fmt.Sprintf("  stored files: %d of %d (", usage.StorageFiles, limits.MaxStorageFiles),
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, stdout.String())
		}
	}
	if days := validatorDaysToCap(head.LastSequence, limits.MaxRecordCount, 1000); days <= 0 || days > 1 {
		t.Fatalf("records at 1000 a day reach a cap of %d in %v days", limits.MaxRecordCount, days)
	}
	if validatorDaysToCap(5, 5, 1000) != 0 || validatorDaysToCap(1, 5, 0) >= 0 || !strings.Contains(validatorCapProjection(5, 5, 1, now), "at the cap") {
		t.Fatal("a cap reached or an unknown rate is not reported as such")
	}
}

// The history rate counts what joined in the last window before the newest
// member, or over the history's whole life when that is shorter.
func TestValidatorHistoryRateCountsTheWindow(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var samples []validatorHistorySample
	for day := 0; day <= 10; day++ {
		samples = append(samples, validatorHistorySample{at: base.Add(time.Duration(day) * 24 * time.Hour), bytes: 50_000_000})
	}
	if rate := validatorHistoryRate(samples, validatorHistoryRateWindow); rate < 49_999_999 || rate > 50_000_001 {
		t.Fatalf("ten days at 50 MB a day read as %v a day over a week", rate)
	}
	if rate := validatorHistoryRate(samples[:3], validatorHistoryRateWindow); rate < 49_999_999 || rate > 50_000_001 {
		t.Fatalf("two days at 50 MB a day read as %v a day", rate)
	}
	if rate := validatorHistoryRate([]validatorHistorySample{{at: base, bytes: 1}, {at: base.Add(time.Hour), bytes: 1}}, validatorHistoryRateWindow); rate != 0 {
		t.Fatalf("an hour of history projected %v a day", rate)
	}
}
