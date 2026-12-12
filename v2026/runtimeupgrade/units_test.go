package runtimeupgrade

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docopt/docopt-go"
)

// The two recorded first approvals decode with runtime 499's metadata: CI's
// hash-only approval on the deployment multisig, and the triumvirate's on the
// sudo multisig.
func TestRecordedApprovalsDecode(t *testing.T) {
	fixture := loadFinneyFixture(t)
	runtime := testRegistry(t, 499)
	for block, want := range map[string]string{"9693847": "Multisig.approve_as_multi", "9693915": "Multisig.approve_as_multi"} {
		found, err := runtime.decodeExtrinsicCall(hexBytes(t, fixture.Blocks[block].Extrinsic))
		if err != nil {
			t.Fatalf("%s: %v", block, err)
		}
		if got := found.pallet + "." + found.name; got != want {
			t.Fatalf("%s decodes to %s, want %s", block, got, want)
		}
		facts := callFacts{}
		inspect(found, &facts)
		if facts.upgrade || !facts.hashOnly {
			t.Fatalf("%s facts %+v", block, facts)
		}
	}
}

// An upgrade call is found at any nesting: as_multi(sudo(set_code)),
// proxy(sudo_unchecked_weight(set_code)) and batch_all([remark, authorize_upgrade]).
func TestUpgradeCallsAreFoundNested(t *testing.T) {
	runtime := testRegistry(t, 502)
	code := runtimeCode(t, 505)
	weight := []byte{0, 0}
	proxied := concat(callPrefix(t, runtime, "Proxy", "proxy"), []byte{0}, bytes.Repeat([]byte{0x44}, 32), []byte{0},
		callPrefix(t, runtime, "Sudo", "sudo_unchecked_weight"), setCodeCall(t, runtime, code), weight)
	remark := concat(callPrefix(t, runtime, "System", "remark"), compactBytes(1), []byte("x"))
	authorize := concat(callPrefix(t, runtime, "System", "authorize_upgrade"), bytes.Repeat([]byte{0x01}, 32))
	batch := concat(callPrefix(t, runtime, "Utility", "batch_all"), compactBytes(2), remark, authorize)
	for name, test := range map[string]struct {
		call  []byte
		codes int
	}{
		"as_multi(sudo(set_code))":               {asMultiCall(t, runtime, sudoCall(t, runtime, setCodeCall(t, runtime, code))), 1},
		"proxy(sudo_unchecked_weight(set_code))": {proxied, 1},
		"batch_all(remark, authorize_upgrade)":   {batch, 0},
	} {
		found, err := runtime.decodeCall(test.call)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		facts := callFacts{}
		inspect(found, &facts)
		if !facts.upgrade || len(facts.codes) != test.codes {
			t.Fatalf("%s: facts %+v", name, facts)
		}
		if test.codes == 1 && !bytes.Equal(facts.codes[0], code) {
			t.Fatalf("%s: code differs", name)
		}
	}
	found, err := runtime.decodeCall(remark)
	if err != nil {
		t.Fatal(err)
	}
	facts := callFacts{}
	inspect(found, &facts)
	if facts.upgrade || facts.hashOnly {
		t.Fatalf("remark facts %+v", facts)
	}
}

func TestDecoderRejectsShortTrailingAndUnknownInput(t *testing.T) {
	runtime := testRegistry(t, 502)
	remark := concat(callPrefix(t, runtime, "System", "remark"), compactBytes(4), []byte("four"))
	if _, err := runtime.decodeCall(remark[:len(remark)-1]); err == nil {
		t.Fatal("a short call must not decode")
	}
	if _, err := runtime.decodeCall(append(remark, 0)); err == nil {
		t.Fatal("trailing bytes must not decode")
	}
	if _, err := runtime.decodeCall([]byte{0xff, 0x00}); err == nil {
		t.Fatal("an unknown pallet must not decode")
	}
	if _, err := runtime.decodeExtrinsicCall(concat(compactBytes(3), []byte{0x99, 0, 0})); err == nil {
		t.Fatal("an unknown extrinsic version must not decode")
	}
	// A sequence may not claim more elements than it has bytes.
	batch := concat(callPrefix(t, runtime, "Utility", "batch"), []byte{0xfe, 0xff, 0xff, 0xff})
	if _, err := runtime.decodeCall(batch); err == nil {
		t.Fatal("an oversized sequence must not decode")
	}
}

func TestRuntimeIdentityOfCode(t *testing.T) {
	identity, err := runtimeIdentityOfCode(runtimeCode(t, 505))
	if err != nil || identity.specName != "node-subtensor" || identity.specVersion != 505 {
		t.Fatalf("identity %+v: %v", identity, err)
	}
	if !isRuntimeCode(runtimeCode(t, 505)) || isRuntimeCode([]byte("not code")) {
		t.Fatal("runtime code is recognized by its magic")
	}
	if _, err := runtimeIdentityOfCode(append(append([]byte{}, zstdRuntimeMagic...), 1, 2, 3)); err == nil {
		t.Fatal("a broken zstd stream must not decode")
	}
	if _, err := runtimeIdentityOfCode(concat(wasmMagic, []byte{1, 0, 0, 0})); err == nil {
		t.Fatal("a module without runtime_version must not decode")
	}
}

func testObservation() observation {
	return observation{endpoint: "fake", block: 9700232, specName: "node-subtensor", specVersion: 502, watched: 3,
		headTime: time.Unix(1797007536, 0), multisig: 1, opaque: 2, pendingSpec: 505}
}

func TestMetricsLeaveUnknownGaugesOut(t *testing.T) {
	start := time.Unix(1797000000, 0)
	sample := newMetrics(start)
	before := sample.render(start.Add(time.Minute))
	if strings.Contains(before, "urnetwork_sn_runtime_upgrade_pending") || strings.Contains(before, "last_success_timestamp_seconds") {
		t.Fatalf("gauges without a successful pass must be absent:\n%s", before)
	}
	sample.failed(start.Add(time.Minute))
	sample.succeeded(testObservation(), start.Add(2*time.Minute))
	sample.failed(start.Add(3 * time.Minute))
	text := sample.render(start.Add(3 * time.Minute))
	for _, line := range []string{
		"urnetwork_sn_runtime_upgrade_sample_timestamp_seconds 1797000180",
		"urnetwork_sn_runtime_upgrade_process_start_timestamp_seconds 1797000000",
		"urnetwork_sn_runtime_upgrade_last_pass_ok 0",
		"urnetwork_sn_runtime_upgrade_pass_failures 1",
		"urnetwork_sn_runtime_upgrade_last_success_timestamp_seconds 1797000120",
		"urnetwork_sn_runtime_upgrade_last_error_timestamp_seconds 1797000180",
		"# TYPE urnetwork_sn_runtime_upgrade_pending gauge",
		`urnetwork_sn_runtime_upgrade_pending{signal="authorized_upgrade"} 0`,
		`urnetwork_sn_runtime_upgrade_pending{signal="scheduler"} 0`,
		`urnetwork_sn_runtime_upgrade_pending{signal="multisig"} 1`,
		`urnetwork_sn_runtime_upgrade_pending{signal="preimage"} 0`,
		"urnetwork_sn_runtime_upgrade_opaque_ops 2",
		"urnetwork_sn_runtime_upgrade_pending_spec_version 505",
		"urnetwork_sn_runtime_upgrade_spec_version 502",
		"urnetwork_sn_runtime_upgrade_finalized_block 9700232",
		"urnetwork_sn_runtime_upgrade_head_timestamp_seconds 1797007536",
		"urnetwork_sn_runtime_upgrade_watched_accounts 3",
	} {
		if !strings.Contains(text, line+"\n") {
			t.Fatalf("missing %q in:\n%s", line, text)
		}
	}
	quiet := testObservation()
	quiet.pendingSpec = 0
	sample.succeeded(quiet, start.Add(4*time.Minute))
	if strings.Contains(sample.render(start.Add(4*time.Minute)), "pending_spec_version") {
		t.Fatal("an unknown pending spec must be absent")
	}
}

func parseTestOptions(t *testing.T, args ...string) docopt.Opts {
	t.Helper()
	// docopt reads os.Args for a nil argv, the test binary's own flags here.
	if args == nil {
		args = []string{}
	}
	opts, err := docopt.ParseArgs(usage(), args, "test")
	if err != nil {
		t.Fatal(err)
	}
	return opts
}

func TestOptionsDefaultToFinneyWithoutFlags(t *testing.T) {
	options, err := parseRunOptions(parseTestOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if options.interval != time.Minute || options.settings.WindowBlocks != 7200 || options.settings.MaxHeadAge != 10*time.Minute ||
		len(options.settings.Endpoints) != 3 || options.metricsFile != "" || options.once {
		t.Fatalf("options %+v", options)
	}
	options, err = parseRunOptions(parseTestOptions(t, "--endpoint=ws://127.0.0.1:9944", "--endpoint=https://lite.chain.opentensor.ai", "--metrics_file=/tmp/x.prom", "--once"))
	if err != nil || len(options.settings.Endpoints) != 2 || options.settings.Endpoints[0] != "ws://127.0.0.1:9944" || !options.once {
		t.Fatalf("options %+v: %v", options, err)
	}
	if _, err := parseRunOptions(parseTestOptions(t, "--metrics_file=relative.prom")); err == nil {
		t.Fatal("a relative metrics file must be refused")
	}
	if _, err := newHTTPCaller("ftp://example", time.Second); err == nil {
		t.Fatal("an endpoint scheme other than ws, wss, http or https must be refused")
	}
	caller, err := newHTTPCaller("wss://lite.chain.opentensor.ai:443", time.Second)
	if err != nil || caller.url != "https://lite.chain.opentensor.ai:443" {
		t.Fatalf("caller %+v: %v", caller, err)
	}
}

// --once writes the textfile atomically and exits 0, 2 when an upgrade is
// pending, and 1 when the pass failed (the file then says so).
func TestRunOnceWritesTheTextfileAndExitCode(t *testing.T) {
	fixture := loadFinneyFixture(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "runtime-upgrade.prom")
	run := func(chain *fakeChain) (int, string) {
		at := headTime(t, newFakeChain(t, fixture)).Add(time.Minute)
		options, err := parseRunOptions(parseTestOptions(t, "--metrics_file="+path, "--once"))
		if err != nil {
			t.Fatal(err)
		}
		watch := newWatcher(options.settings, []caller{chain}, func() time.Time { return at })
		var stdout, stderr bytes.Buffer
		code := loop(context.Background(), options, watch, func() time.Time { return at }, &stdout, &stderr)
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return code, string(text)
	}
	code, text := run(newFakeChain(t, fixture))
	if code != 0 || !strings.Contains(text, `urnetwork_sn_runtime_upgrade_pending{signal="multisig"} 0`) {
		t.Fatalf("code %d:\n%s", code, text)
	}
	chain := newFakeChain(t, fixture)
	runtime := testRegistry(t, 502)
	entry, _ := runtime.entry("System", "AuthorizedUpgrade")
	key, _ := storageKey(entry)
	chain.set(key, concat(bytes.Repeat([]byte{0x5d}, 32), []byte{0}))
	code, text = run(chain)
	if code != 2 || !strings.Contains(text, `urnetwork_sn_runtime_upgrade_pending{signal="authorized_upgrade"} 1`) {
		t.Fatalf("code %d:\n%s", code, text)
	}
	broken := newFakeChain(t, fixture)
	broken.failing = context.DeadlineExceeded
	code, text = run(broken)
	if code != 1 || !strings.Contains(text, "urnetwork_sn_runtime_upgrade_last_pass_ok 0") || strings.Contains(text, "pending{") {
		t.Fatalf("code %d:\n%s", code, text)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the write must leave only the textfile: %v %v", entries, err)
	}
}
