//go:build linux || darwin

// validator history reports how much of its history budget a validator's
// retained history uses, counted as every start counts it, and how much of
// each lifetime cap its attempt ledgers use, counted as the ledger's own limit
// checks count it. It only reads: it takes no lock, opens no durable owner and
// writes nothing, so it is safe to run beside the running validator.
package validator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const historyUsage = `Usage:
  validator history [--home=<dir> | --config=<path>]

Prints the bytes the retained history uses against its budget,
evidence_v2.bounds.max_history_bytes in the signed configuration. Every start
reads the whole retained history within that budget: the measurement inputs,
the settlement closures, the intent history file and its sealed segments,
and the measurement artifacts and envelopes the intents reference. A start
whose history passes the budget refuses. Nothing is ever pruned.

It then prints each operator's attempt ledger against its lifetime caps,
evidence_v2.bounds.disk: trails, records, raw record bytes, and the bytes and
files the record store holds on disk. At a cap the ledger refuses new trails
or records, and measurement stops.

Each line projects when its cap is reached at the rate of the last seven
days: the history from what it gained in them, the ledger from the record
sequences of its measurement inputs, with each cap's own use per record.

The command only reads, so it is safe while the validator runs. Run it as
the validator's account, or as root.

  --home=<dir>      Validator home [default: $HOME/.urnetwork/sn25-validator].
  --config=<path>   A configuration made by hand instead of a home.
`

// One part of the history: its bytes and the files that hold them.
type validatorHistoryPart struct {
	Bytes uint64
	Files uint64
}

func (self *validatorHistoryPart) add(bytes, files uint64) {
	self.Bytes += bytes
	self.Files += files
}

// The retained history as every start charges it against max_history_bytes.
// A start that authenticates intents it has not verified before also charges
// the client-key captures it reads for them; a home keeps verified startup
// progress, so those are only the newest intents' and are not counted here.
type validatorHistoryUsage struct {
	Limit uint64
	// measurements/inputs and settlement-closures-v2: every entry, including a
	// crash's leftover temporaries, as startup counts them.
	Inputs   validatorHistoryPart
	Closures validatorHistoryPart
	// steering-intents.json and the sealed segments it pins.
	Intents     validatorHistoryPart
	IntentCount uint64
	// The measurement artifact and envelope each retained intent references,
	// charged once per reference.
	Artifacts validatorHistoryPart
	// What each retained member added and when: an intent's artifact,
	// envelope and share of the intent files at its creation, an input or
	// closure at its write.
	samples []validatorHistorySample
}

// One retained member's bytes and the time it joined the history.
type validatorHistorySample struct {
	at    time.Time
	bytes uint64
}

// The window the projections read their rate over.
const validatorHistoryRateWindow = 7 * 24 * time.Hour

// The configuration fields the counts need.
type validatorHistoryConfig struct {
	stateDir  string
	bounds    ReleaseEvidenceV2Bounds
	operators []validatorHistoryOperator
}

type validatorHistoryOperator struct {
	noID     uint64
	stateDir string
}

// One operator's attempt ledger against its lifetime caps, as the ledger's
// own limit checks count it: the committed head of its custody checkpoint
// for trails, records and raw record bytes, and for the record store, every
// directory entry against the file cap and the metadata reserve plus every
// non-metadata file against the byte cap.
type validatorLedgerUsage struct {
	NoID         uint64
	Directory    string
	Head         AttemptLedgerHead
	StorageBytes uint64
	StorageFiles uint64
	Limits       AttemptLedgerDiskLimits
	// Records appended per day over the rate window; zero when unknown.
	RecordsPerDay float64
}

func (self validatorHistoryUsage) Total() uint64 {
	return self.Inputs.Bytes + self.Closures.Bytes + self.Intents.Bytes + self.Artifacts.Bytes
}

// Exit status 2 is a usage error, 1 a failed read.
func runValidatorHistoryCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("validator history", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	homePath := flags.String("home", "", "")
	configPath := flags.String("config", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *homePath != "" && *configPath != "" {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, historyUsage)
			return 0
		}
		fmt.Fprint(stderr, historyUsage)
		return 2
	}
	path := *configPath
	if path == "" {
		var err error
		if path, err = validatorHistoryHomeConfig(*homePath); err != nil {
			fmt.Fprintln(stderr, "validator history:", err)
			return 1
		}
	}
	cfg, err := readValidatorHistoryConfig(path)
	if err != nil {
		fmt.Fprintln(stderr, "validator history:", err)
		return 1
	}
	usage, err := readValidatorHistoryUsage(ctx, cfg.stateDir, cfg.bounds)
	if err != nil {
		fmt.Fprintln(stderr, "validator history:", err)
		return 1
	}
	now := time.Now()
	writeValidatorHistoryUsage(stdout, usage, now)
	for _, operator := range cfg.operators {
		ledger, err := readValidatorLedgerUsage(operator, cfg.bounds.Disk)
		if err == nil {
			ledger.RecordsPerDay, err = readValidatorLedgerRate(ctx, cfg.stateDir, operator.noID, validatorHistoryRateWindow)
		}
		if err != nil {
			fmt.Fprintf(stderr, "validator history: attempt ledger of operator %d: %v\n", operator.noID, err)
			return 1
		}
		writeValidatorLedgerUsage(stdout, ledger, now)
	}
	return 0
}

// The run configuration once the home is activated, the initial one before.
// Both name the same state directory and bounds.
func validatorHistoryHomeConfig(homePath string) (string, error) {
	home, err := resolveValidatorHome(homePath)
	if err != nil {
		return "", err
	}
	for _, path := range []string{home.RunConfig(), home.InitialConfig()} {
		if _, err := os.Lstat(path); err == nil {
			return path, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no validator is set up in %s: %s does not exist (see validator/README.md), or pass --config=<path>", home.Root(), home.InitialConfig())
}

// Only the fields the counts need. The validator authenticates the whole
// signed document when it runs; this report trusts the operator's own file.
// The ledger caps' YAML keys are their lowercased Go names (maxtrailcount).
func readValidatorHistoryConfig(path string) (validatorHistoryConfig, error) {
	var none validatorHistoryConfig
	abs, raw, err := readReleaseConfigFile(path)
	if err != nil {
		return none, err
	}
	var document struct {
		StateDir  string `yaml:"state_dir"`
		Operators []struct {
			NoID     uint64 `yaml:"no_id"`
			StateDir string `yaml:"state_dir"`
		} `yaml:"operators"`
		EvidenceV2 struct {
			Bounds struct {
				MaxControlBytes uint64            `yaml:"max_control_bytes"`
				MaxHistoryBytes uint64            `yaml:"max_history_bytes"`
				Disk            map[string]uint64 `yaml:"disk"`
			} `yaml:"bounds"`
		} `yaml:"evidence_v2"`
	}
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return none, fmt.Errorf("%s: %w", abs, err)
	}
	disk := map[string]uint64{}
	for key, value := range document.EvidenceV2.Bounds.Disk {
		disk[strings.ReplaceAll(strings.ToLower(key), "_", "")] = value
	}
	cfg := validatorHistoryConfig{bounds: ReleaseEvidenceV2Bounds{MaxControlBytes: document.EvidenceV2.Bounds.MaxControlBytes, MaxHistoryBytes: document.EvidenceV2.Bounds.MaxHistoryBytes,
		Disk: AttemptLedgerDiskLimits{MaxRecordCount: disk["maxrecordcount"], MaxTrailCount: disk["maxtrailcount"], MaxRawRecordBytes: disk["maxrawrecordbytes"],
			MaxStorageBytes: disk["maxstoragebytes"], MaxStorageFiles: disk["maxstoragefiles"]}}}
	if document.StateDir == "" || cfg.bounds.MaxControlBytes == 0 || cfg.bounds.MaxHistoryBytes == 0 {
		return none, fmt.Errorf("%s names no state_dir or no evidence_v2 history and control bounds", abs)
	}
	limits := cfg.bounds.Disk
	if len(document.Operators) != 0 && (limits.MaxRecordCount == 0 || limits.MaxTrailCount == 0 || limits.MaxRawRecordBytes == 0 || limits.MaxStorageBytes == 0 || limits.MaxStorageFiles == 0) {
		return none, fmt.Errorf("%s names operators but not every evidence_v2 attempt ledger cap", abs)
	}
	// Relative paths resolve against the configuration's directory, as the
	// loader resolves them.
	if cfg.stateDir, err = configPath(filepath.Dir(abs), document.StateDir); err != nil {
		return none, err
	}
	for _, operator := range document.Operators {
		stateDir, err := configPath(filepath.Dir(abs), operator.StateDir)
		if err != nil {
			return none, fmt.Errorf("%s: operator %d: %w", abs, operator.NoID, err)
		}
		cfg.operators = append(cfg.operators, validatorHistoryOperator{noID: operator.NoID, stateDir: stateDir})
	}
	return cfg, nil
}

// Counts the history in stateDir with plain reads. The live intent file is
// read once, whole; a seal publishes a segment before the live file that pins
// it, and nothing is ever deleted, so every segment a read file pins exists.
func readValidatorHistoryUsage(ctx context.Context, stateDir string, bounds ReleaseEvidenceV2Bounds) (validatorHistoryUsage, error) {
	usage := validatorHistoryUsage{Limit: bounds.MaxHistoryBytes}
	if ctx == nil || !filepath.IsAbs(stateDir) || bounds.MaxHistoryBytes == 0 {
		return usage, errors.New("history count needs an absolute state directory and a history budget")
	}
	for _, part := range []struct {
		directory string
		into      *validatorHistoryPart
	}{
		{directory: filepath.Join(stateDir, "measurements", "inputs"), into: &usage.Inputs},
		{directory: filepath.Join(stateDir, "settlement-closures-v2"), into: &usage.Closures},
	} {
		if err := countValidatorHistoryDirectory(ctx, part.directory, part.into, &usage.samples); err != nil {
			return usage, err
		}
	}
	limit := bounds.IntentFileLimit()
	encoded, err := readValidatorHistoryFile(filepath.Join(stateDir, "steering-intents.json"), limit)
	if errors.Is(err, os.ErrNotExist) {
		return usage, ctx.Err()
	}
	if err != nil {
		return usage, err
	}
	usage.Intents.add(uint64(len(encoded)), 1)
	file, err := decodeSteeringIntentFileV2(ctx, encoded, limit)
	if err != nil {
		return usage, fmt.Errorf("steering-intents.json: %w", err)
	}
	logical, err := readSteeringIntentHistoryV2(ctx, file, limit, func(name string, maximum uint64) ([]byte, error) {
		segment, err := readValidatorHistoryFile(filepath.Join(stateDir, filepath.FromSlash(name)), maximum)
		if err == nil {
			usage.Intents.add(uint64(len(segment)), 1)
		}
		return segment, err
	})
	if err != nil {
		return usage, err
	}
	for _, intent := range logical.all {
		usage.IntentCount++
		usage.Artifacts.add(intent.MeasurementArtifactSize+intent.MeasurementEnvelopeSize, 2)
	}
	// Each intent also brings its share of the intent files.
	share := usage.Intents.Bytes / max(usage.IntentCount, 1)
	for _, intent := range logical.all {
		if at, err := time.Parse(time.RFC3339Nano, intent.CreatedAt); err == nil {
			usage.samples = append(usage.samples, validatorHistorySample{at: at, bytes: intent.MeasurementArtifactSize + intent.MeasurementEnvelopeSize + share})
		}
	}
	return usage, ctx.Err()
}

// Bytes per day the history gained over the last window before its newest
// member, or over its whole life when that is shorter; zero under a day.
func (self validatorHistoryUsage) PerDay(window time.Duration) float64 {
	return validatorHistoryRate(self.samples, window)
}

func validatorHistoryRate(samples []validatorHistorySample, window time.Duration) float64 {
	if len(samples) < 2 {
		return 0
	}
	newest, oldest := samples[0].at, samples[0].at
	for _, sample := range samples[1:] {
		if sample.at.After(newest) {
			newest = sample.at
		}
		if sample.at.Before(oldest) {
			oldest = sample.at
		}
	}
	span := min(window, newest.Sub(oldest))
	if span < 24*time.Hour {
		return 0
	}
	var gained uint64
	for _, sample := range samples {
		if sample.at.After(newest.Add(-span)) {
			gained += sample.bytes
		}
	}
	return float64(gained) / span.Hours() * 24
}

// The committed head the ledger's custody checkpoint holds, and the record
// store directory as the store's own accounting counts it when it opens.
func readValidatorLedgerUsage(operator validatorHistoryOperator, limits AttemptLedgerDiskLimits) (validatorLedgerUsage, error) {
	usage := validatorLedgerUsage{NoID: operator.noID, Directory: operator.stateDir, Limits: limits}
	directory, err := os.Open(operator.stateDir)
	if err != nil {
		return usage, err
	}
	raw, err := readAttemptLedgerCustodyAttribute(directory)
	if err := errors.Join(err, directory.Close()); err != nil {
		return usage, err
	}
	var checkpoint attemptLedgerCustodyCheckpoint
	if err := attemptStoreDecode(raw, &checkpoint); err != nil || checkpoint.Schema != attemptLedgerCustodySchema {
		return usage, errors.Join(errors.New("the attempt ledger custody checkpoint is not readable"), err)
	}
	usage.Head = checkpoint.Committed
	entries, err := os.ReadDir(filepath.Join(operator.stateDir, attemptLedgerStoreName))
	if err != nil {
		return usage, err
	}
	usage.StorageBytes = attemptStoreMetadataReserve
	for _, entry := range entries {
		usage.StorageFiles++
		if attemptStoreMetadataName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			// A compaction removed it after the listing.
			usage.StorageFiles--
			continue
		}
		if err != nil {
			return usage, err
		}
		if info.Mode().IsRegular() {
			usage.StorageBytes += uint64(info.Size())
		}
	}
	return usage, nil
}

// Records per day over the last window, from the ledger sequence each of the
// operator's measurement inputs cut at and the time its file was written:
// the newest input and the newest one at least a window older, or the oldest
// when the history is shorter. Zero under a day of inputs.
func readValidatorLedgerRate(ctx context.Context, stateDir string, noID uint64, window time.Duration) (float64, error) {
	directory := filepath.Join(stateDir, "measurements", "inputs")
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	type input struct {
		path string
		at   time.Time
	}
	var inputs []input
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		_, inputNoID, legacy, err := releaseEvidenceV2HistoryInputName(entry.Name())
		if err != nil || legacy || inputNoID != noID {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		inputs = append(inputs, input{path: filepath.Join(directory, entry.Name()), at: info.ModTime()})
	}
	if len(inputs) < 2 {
		return 0, nil
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].at.Before(inputs[j].at) })
	newest, older := inputs[len(inputs)-1], inputs[0]
	for _, candidate := range inputs {
		if !candidate.at.After(newest.at.Add(-window)) {
			older = candidate
		}
	}
	elapsed := newest.at.Sub(older.at)
	if elapsed < 24*time.Hour {
		return 0, nil
	}
	var sequences [2]uint64
	for index, path := range []string{older.path, newest.path} {
		raw, err := readValidatorHistoryFile(path, 64<<20)
		if err != nil {
			return 0, err
		}
		var journal struct {
			MeasurementInput struct {
				AttemptCutV2 *struct {
					LastSequence uint64 `json:"last_sequence"`
				} `json:"attempt_cut_v2"`
			} `json:"measurement_input"`
		}
		if err := json.Unmarshal(raw, &journal); err != nil {
			return 0, fmt.Errorf("%s: %w", path, err)
		}
		if journal.MeasurementInput.AttemptCutV2 == nil {
			return 0, nil
		}
		sequences[index] = journal.MeasurementInput.AttemptCutV2.LastSequence
	}
	if sequences[1] <= sequences[0] {
		return 0, nil
	}
	return float64(sequences[1]-sequences[0]) / elapsed.Hours() * 24, nil
}

// Days until used reaches limit at perDay; zero at the cap, below zero when
// the rate is unknown.
func validatorDaysToCap(used, limit uint64, perDay float64) float64 {
	if used >= limit {
		return 0
	}
	if perDay <= 0 {
		return -1
	}
	return float64(limit-used) / perDay
}

func validatorCapProjection(used, limit uint64, perDay float64, now time.Time) string {
	days := validatorDaysToCap(used, limit, perDay)
	switch {
	case used >= limit:
		return ", at the cap"
	case days < 0:
		return ""
	case days > 3650:
		return ", full in more than ten years"
	}
	return fmt.Sprintf(", full in about %.0f days, around %s", days, now.Add(time.Duration(days*float64(24*time.Hour))).UTC().Format("2006-01-02"))
}

// Startup charges every entry of these directories, temporaries included.
func countValidatorHistoryDirectory(ctx context.Context, directory string, into *validatorHistoryPart, samples *[]validatorHistorySample) error {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			into.add(uint64(info.Size()), 1)
			*samples = append(*samples, validatorHistorySample{at: info.ModTime(), bytes: uint64(info.Size())})
		}
	}
	return nil
}

// A whole regular file of at most limit bytes.
func readValidatorHistoryFile(path string, limit uint64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || uint64(info.Size()) > limit {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", path, limit)
	}
	var buffer bytes.Buffer
	if _, err := io.Copy(&buffer, io.LimitReader(file, int64(limit)+1)); err != nil {
		return nil, err
	}
	if uint64(buffer.Len()) > limit {
		return nil, fmt.Errorf("%s grew past %d bytes", path, limit)
	}
	return buffer.Bytes(), nil
}

func writeValidatorHistoryUsage(stdout io.Writer, usage validatorHistoryUsage, now time.Time) {
	const gib = float64(1 << 30)
	total := usage.Total()
	rate := ""
	if perDay := usage.PerDay(validatorHistoryRateWindow); perDay > 0 {
		rate = fmt.Sprintf(", about %.0f MB a day", perDay/1e6) + validatorCapProjection(total, usage.Limit, perDay, now)
	}
	fmt.Fprintf(stdout, "history: %.2f GiB of %.2f GiB (%.1f%%)%s\n", float64(total)/gib, float64(usage.Limit)/gib, 100*float64(total)/float64(usage.Limit), rate)
	fmt.Fprintf(stdout, "  measurement inputs: %d bytes in %d files\n", usage.Inputs.Bytes, usage.Inputs.Files)
	fmt.Fprintf(stdout, "  settlement closures: %d bytes in %d files\n", usage.Closures.Bytes, usage.Closures.Files)
	fmt.Fprintf(stdout, "  intent history: %d bytes in %d files, %d intents\n", usage.Intents.Bytes, usage.Intents.Files, usage.IntentCount)
	fmt.Fprintf(stdout, "  measurement artifacts and envelopes: %d bytes\n", usage.Artifacts.Bytes)
	fmt.Fprintf(stdout, "  total: %d of %d bytes\n", total, usage.Limit)
}

// Each cap's use grows with the records the ledger appends, at that cap's own
// use per record so far.
func writeValidatorLedgerUsage(stdout io.Writer, usage validatorLedgerUsage, now time.Time) {
	fmt.Fprintf(stdout, "attempt ledger of operator %d: %s\n", usage.NoID, usage.Directory)
	if usage.RecordsPerDay > 0 {
		fmt.Fprintf(stdout, "  rate: about %.0f records a day over the last seven days\n", usage.RecordsPerDay)
	} else {
		fmt.Fprintln(stdout, "  rate: less than a day of measurement inputs, so no projection")
	}
	records := usage.Head.LastSequence
	perRecord := func(used uint64) float64 {
		if records == 0 {
			return 0
		}
		return usage.RecordsPerDay * float64(used) / float64(records)
	}
	for _, line := range []struct {
		name        string
		used, limit uint64
		perDay      float64
	}{
		{name: "trails", used: usage.Head.TrailCount, limit: usage.Limits.MaxTrailCount, perDay: perRecord(usage.Head.TrailCount)},
		{name: "records", used: records, limit: usage.Limits.MaxRecordCount, perDay: usage.RecordsPerDay},
		{name: "record bytes", used: usage.Head.RecordBytes, limit: usage.Limits.MaxRawRecordBytes, perDay: perRecord(usage.Head.RecordBytes)},
		{name: "stored bytes", used: usage.StorageBytes, limit: usage.Limits.MaxStorageBytes, perDay: perRecord(usage.StorageBytes)},
		{name: "stored files", used: usage.StorageFiles, limit: usage.Limits.MaxStorageFiles, perDay: perRecord(usage.StorageFiles)},
	} {
		percent := 0.0
		if line.limit != 0 {
			percent = 100 * float64(line.used) / float64(line.limit)
		}
		fmt.Fprintf(stdout, "  %s: %d of %d (%.1f%%)%s\n", line.name, line.used, line.limit, percent, validatorCapProjection(line.used, line.limit, line.perDay, now))
	}
}
