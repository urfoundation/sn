//go:build linux || darwin

// validator history reports how much of its history budget a validator's
// retained history uses, counted as every start counts it. It only reads: it
// takes no lock, opens no durable owner and writes nothing, so it is safe to
// run beside the running validator.
package validator

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
	stateDir, bounds, err := readValidatorHistoryConfig(path)
	if err != nil {
		fmt.Fprintln(stderr, "validator history:", err)
		return 1
	}
	usage, err := readValidatorHistoryUsage(ctx, stateDir, bounds)
	if err != nil {
		fmt.Fprintln(stderr, "validator history:", err)
		return 1
	}
	writeValidatorHistoryUsage(stdout, usage)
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

// Only the fields the count needs. The validator authenticates the whole
// signed document when it runs; this report trusts the operator's own file.
func readValidatorHistoryConfig(path string) (string, ReleaseEvidenceV2Bounds, error) {
	abs, raw, err := readReleaseConfigFile(path)
	if err != nil {
		return "", ReleaseEvidenceV2Bounds{}, err
	}
	var document struct {
		StateDir   string `yaml:"state_dir"`
		EvidenceV2 struct {
			Bounds struct {
				MaxControlBytes uint64 `yaml:"max_control_bytes"`
				MaxHistoryBytes uint64 `yaml:"max_history_bytes"`
			} `yaml:"bounds"`
		} `yaml:"evidence_v2"`
	}
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return "", ReleaseEvidenceV2Bounds{}, fmt.Errorf("%s: %w", abs, err)
	}
	bounds := ReleaseEvidenceV2Bounds{MaxControlBytes: document.EvidenceV2.Bounds.MaxControlBytes, MaxHistoryBytes: document.EvidenceV2.Bounds.MaxHistoryBytes}
	if document.StateDir == "" || bounds.MaxControlBytes == 0 || bounds.MaxHistoryBytes == 0 {
		return "", ReleaseEvidenceV2Bounds{}, fmt.Errorf("%s names no state_dir or no evidence_v2 history and control bounds", abs)
	}
	// A relative state_dir resolves against the configuration's directory, as
	// the loader resolves it.
	stateDir, err := configPath(filepath.Dir(abs), document.StateDir)
	if err != nil {
		return "", ReleaseEvidenceV2Bounds{}, err
	}
	return stateDir, bounds, nil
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
		if err := countValidatorHistoryDirectory(ctx, part.directory, part.into); err != nil {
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
	return usage, ctx.Err()
}

// Startup charges every entry of these directories, temporaries included.
func countValidatorHistoryDirectory(ctx context.Context, directory string, into *validatorHistoryPart) error {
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

func writeValidatorHistoryUsage(stdout io.Writer, usage validatorHistoryUsage) {
	const gib = float64(1 << 30)
	total := usage.Total()
	fmt.Fprintf(stdout, "history: %.2f GiB of %.2f GiB (%.1f%%)\n", float64(total)/gib, float64(usage.Limit)/gib, 100*float64(total)/float64(usage.Limit))
	fmt.Fprintf(stdout, "  measurement inputs: %d bytes in %d files\n", usage.Inputs.Bytes, usage.Inputs.Files)
	fmt.Fprintf(stdout, "  settlement closures: %d bytes in %d files\n", usage.Closures.Bytes, usage.Closures.Files)
	fmt.Fprintf(stdout, "  intent history: %d bytes in %d files, %d intents\n", usage.Intents.Bytes, usage.Intents.Files, usage.IntentCount)
	fmt.Fprintf(stdout, "  measurement artifacts and envelopes: %d bytes\n", usage.Artifacts.Bytes)
	fmt.Fprintf(stdout, "  total: %d of %d bytes\n", total, usage.Limit)
}
