package runtimeupgrade

// The gauges, written after every pass as one Prometheus textfile that the
// host's Fluent Bit node_exporter_metrics textfile input ships, the way the
// validator's health gauges travel. Every name starts with
// urnetwork_sn_runtime_upgrade_. A failed pass keeps the last successful
// pass's chain gauges, so a flaky endpoint cannot clear a pending upgrade;
// last_success_timestamp_seconds says how old they are. Gauges with no value
// yet (before the first successful pass) are left out, so rules can tell
// unknown from zero. Not safe for concurrent use.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const metricsPrefix = "urnetwork_sn_runtime_upgrade_"

var pendingSignals = []string{"authorized_upgrade", "scheduler", "multisig", "preimage"}

type metrics struct {
	processStart float64
	observed     *observation
	lastSuccess  float64
	lastError    float64
	lastPassOk   float64
	failures     int
}

func newMetrics(start time.Time) *metrics {
	return &metrics{processStart: float64(start.Unix())}
}

func (self *metrics) succeeded(observed observation, now time.Time) {
	self.observed = &observed
	self.lastSuccess = float64(now.Unix())
	self.lastPassOk = 1
	self.failures = 0
}

func (self *metrics) failed(now time.Time) {
	self.lastError = float64(now.Unix())
	self.lastPassOk = 0
	self.failures += 1
}

// The gauge lines, in a fixed order.
func (self *metrics) render(now time.Time) string {
	lines := []string{}
	header := func(name string, description string) {
		lines = append(lines,
			fmt.Sprintf("# HELP %s%s %s", metricsPrefix, name, description),
			fmt.Sprintf("# TYPE %s%s gauge", metricsPrefix, name))
	}
	gauge := func(name string, description string, value float64) {
		header(name, description)
		lines = append(lines, fmt.Sprintf("%s%s %s", metricsPrefix, name, formatGauge(value)))
	}
	gauge("sample_timestamp_seconds", "When this sample was written.", float64(now.Unix()))
	gauge("process_start_timestamp_seconds", "When the watch process started.", self.processStart)
	gauge("last_pass_ok", "1 when the last pass read every signal at a fresh finalized head.", self.lastPassOk)
	gauge("pass_failures", "Consecutive failed passes.", float64(self.failures))
	if self.lastSuccess != 0 {
		gauge("last_success_timestamp_seconds", "When a pass last completed; the chain gauges below are from that pass.", self.lastSuccess)
	}
	if self.lastError != 0 {
		gauge("last_error_timestamp_seconds", "When a pass last failed.", self.lastError)
	}
	if observed := self.observed; observed != nil {
		values := map[string]uint64{"authorized_upgrade": observed.authorizedUpgrade, "scheduler": observed.scheduled, "multisig": observed.multisig, "preimage": observed.preimage}
		header("pending", "On-chain signals that a runtime upgrade is pending at the finalized head, by signal; any value above zero means an upgrade can be enacted before a review ships.")
		for _, signal := range pendingSignals {
			lines = append(lines, fmt.Sprintf("%spending{signal=%q} %d", metricsPrefix, signal, values[signal]))
		}
		gauge("opaque_ops", "Recent hash-only multisig operations under the sudo key whose call is not known yet; not counted as pending.", float64(observed.opaque))
		if observed.pendingSpec != 0 {
			gauge("pending_spec_version", "The highest spec version found in pending runtime code.", float64(observed.pendingSpec))
		}
		gauge("spec_version", "The runtime spec version at the finalized head.", float64(observed.specVersion))
		gauge("finalized_block", "The finalized head the last successful pass read.", float64(observed.block))
		gauge("head_timestamp_seconds", "Timestamp.Now at that head.", float64(observed.headTime.Unix()))
		gauge("watched_accounts", "The sudo key and its proxy delegates whose multisig operations are read.", float64(observed.watched))
	}
	return strings.Join(lines, "\n") + "\n"
}

func formatGauge(value float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.6f", value), "0"), ".")
}

// Writes the sample atomically, world-readable so the shipper's group can read
// it; the directory must exist.
func (self *metrics) write(path string, now time.Time) error {
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		return err
	}
	return atomicWrite(path, []byte(self.render(now)), 0o644)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".tmp-")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	if handle, err := os.Open(directory); err == nil {
		handle.Sync()
		handle.Close()
	}
	return nil
}
