// Some tests need what only a Linux host or the release gate's exports provide.
// Their fixtures skip elsewhere, with the reason, so a developer's run on another
// host stays clean while the release gate on Linux, with its exports, still runs
// every one of them.
package main

import (
	"os"
	"runtime"
	"testing"
)

// The commands that manage systemd units, unified cgroup v2 and joined host
// custody refuse every host but Linux: validator activation, the root passive
// host, and validator, active validator and controller repair.
func skipWithoutLinuxHostCustody(t testing.TB) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("needs a Linux host: the command requires joined Linux host custody, and this host is %s", runtime.GOOS)
	}
}

// Historical replay runs the approved engine under the Linux sealed-engine
// supervisor (historical_replay_engine_linux.go); other hosts refuse it.
func skipWithoutSealedEngineSupervisor(t testing.TB) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("needs the Linux sealed-engine supervisor for historical replay, and this host is %s", runtime.GOOS)
	}
}

// The qualification exports scripts/build-mainnet-exports.sh writes, which the
// release gate's ./mainnet shards source (scripts/test-release-1.0-local.sh).
var mainnetQualificationExports = []string{
	"URNETWORK_NATIVE_CAPTURE_ENGINE", "URNETWORK_NATIVE_EXECUTION_ENGINE", "URNETWORK_NATIVE_EXECUTION_FIXTURE",
	"URNETWORK_NATIVE_PRODUCER_FIXTURE", "URNETWORK_NATIVE_CONSERVATION_FIXTURE", "URNETWORK_NATIVE_PRINCIPAL_FIXTURE_DIR",
	"URNETWORK_NATIVE_PRINCIPAL_EFFECTS_FIXTURE_DIR", "URNETWORK_NATIVE_VAULT_CAPTURE_FIXTURE_DIR",
	"URNETWORK_NATIVE_VAULT_CAPTURE_SEQUENCE_FIXTURE_DIR", "URNETWORK_NATIVE_RUNTIME_RENEWAL_FIXTURE",
	"URNETWORK_NATIVE_WHOLE_FEE_FIXTURE_DIR", "URNETWORK_NATIVE_YUMA_FIXTURE_DIR", "URNETWORK_NATIVE_YUMA_CAPACITY_FIXTURE_DIR",
	"URNETWORK_NATIVE_YUMA_POPULATED_FIXTURE_DIR", "URNETWORK_NATIVE_TREASURY_FIXTURE",
	"URNETWORK_PROVIDER_ATTEMPT_COMPLETED_FIXTURE_DIR", "URNETWORK_PROVIDER_WORK_FIXTURE_DIR", "URNETWORK_ECONOMIC_FEE_FIXTURE_DIR",
	"URNETWORK_NATIVE_FEE_SETTLEMENT_FIXTURE_DIRECTORY", "URNETWORK_NATIVE_FEE_SETTLEMENT_VERIFIER",
	"URNETWORK_NATIVE_FEE_SETTLEMENT_VERIFIER_SHA256",
}

// A run with none of the qualification exports is a developer run, where a test
// that needs one skips. A run with any of them is a gate: the test's own check
// still fails on a missing export, so an incomplete export environment fails.
func skipWithoutQualificationExports(t testing.TB) {
	t.Helper()
	for _, name := range mainnetQualificationExports {
		if os.Getenv(name) != "" {
			return
		}
	}
	t.Skip("needs the qualification exports of scripts/build-mainnet-exports.sh, and none is set")
}
