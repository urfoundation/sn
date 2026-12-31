//go:build linux || darwin

package validator

import (
	"errors"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/urfoundation/sn/v2026/crv4"
)

// Only the two reasons that follow a complete receipt scan count, word for
// word and for the intent's own nonce, runtime order and preparation block.
func TestProductionPendingNeverIncludedReadsOnlyItsOwnReasons(t *testing.T) {
	t.Parallel()
	replaced, spent := nativeGapUnlandedTestReason, "steering nonce 41 was consumed by a different finalized extrinsic by scanned block 9410100"
	intent := nativeGapUnlandedTestCurrent()
	for _, reason := range []string{replaced, spent} {
		intent.Error = reason
		if !productionPendingNeverIncluded(intent) {
			t.Errorf("a proved reason was not accepted: %q", reason)
		}
	}
	for name, reason := range map[string]string{
		"none":                      "",
		"failed dispatch":           (&crv4.FinalizedDispatchError{ExtrinsicHash: types.Hash{1}, BlockHash: types.Hash{2}, Detail: "SubtensorModule"}).Error(),
		"dispatch quoting a reason": (&crv4.FinalizedDispatchError{Detail: replaced}).Error(),
		"no scanned block":          "steering nonce 41 was consumed by a different finalized extrinsic",
		"another nonce":             strings.Replace(spent, "41", "42", 1),
		"nonce with a leading zero": strings.Replace(spent, "41", "041", 1),
		"nonce past its width":      strings.Replace(spent, "41", "4294967337", 1),
		"before its preparation":    strings.Replace(spent, "9410100", "9410069", 1),
		"scan before preparation":   strings.Replace(replaced, "9410100", "9410069", 1),
		"same spec":                 strings.Replace(replaced, "607", "604", 1),
		"earlier spec":              strings.Replace(replaced, "607", "603", 1),
		"another chain's runtime":   strings.Replace(replaced, "node-subtensor/607", "node-other/607", 1),
		"text before":               "retried: " + replaced,
		"text after":                replaced + "; retried",
		"a second line":             spent + "\n",
	} {
		intent.Error = reason
		if productionPendingNeverIncluded(intent) {
			t.Errorf("%s was accepted: %q", name, reason)
		}
	}
	intent.Error = replaced
	for name, change := range map[string]func(*SteeringIntent){
		"pending":           func(intent *SteeringIntent) { intent.Status = "pending" },
		"applied":           func(intent *SteeringIntent) { intent.Status = "applied" },
		"unprepared":        func(intent *SteeringIntent) { intent.Prepared = nil },
		"with an extrinsic": func(intent *SteeringIntent) { intent.ExtrinsicHash = releaseHex32([32]byte{1}) },
		"with a block":      func(intent *SteeringIntent) { intent.FinalizedBlock = 9410090 },
		"with a block hash": func(intent *SteeringIntent) { intent.FinalizedBlockHash = releaseHex32([32]byte{1}) },
		"with application":  func(intent *SteeringIntent) { intent.ApplicationBlock = 9410400 },
	} {
		changed := *intent
		change(&changed)
		if productionPendingNeverIncluded(&changed) {
			t.Errorf("a vote %s was accepted", name)
		}
	}
	if productionPendingNeverIncluded(nil) {
		t.Error("no vote was accepted")
	}
}

// The real pending owner writes, and a restart reads back, the reasons that are
// recognized: a runtime replaced before inclusion and a nonce spent elsewhere.
func TestProductionPendingNeverIncludedFollowsTheRealOutcomes(t *testing.T) {
	for _, name := range []string{"runtime replaced", "nonce spent"} {
		t.Run(name, func(t *testing.T) {
			fixture := newProductionContinuationTestFixtureWithStartup(t, nil, func(production *ownerRecycleProductionTestFixture, _ *productionContinuationTestFixture) {
				production.cfg.RuntimeSuccessorProfile = crv4.ValidatorProducerRuntimeProfile
			})
			if err := enableReleaseRuntimeSuccession(fixture.steerer.native, fixture.steerer.cfg); err != nil {
				t.Fatal(err)
			}
			production := fixture.production
			if name == "runtime replaced" {
				installProductionUpgradeTest(t, production, fixture.steerer.cfg.RuntimeSpec+1, releaseHex32([32]byte{0x47, 0x03}), productionUpgradeTestMetadata(t, production.operator.measurement.admission.metadata, nil))
			}
			native := installProductionContinuationNative(t, fixture)
			pending := fixture.beginAndLoseAcknowledgement(t, native)
			if productionPendingNeverIncluded(pending) {
				t.Fatal("a pending vote may still land")
			}
			production.head = 102
			if name == "nonce spent" {
				production.head = 101
				native.nonceKVs[101] = pending.Prepared.AccountNonce + 1
			}
			var transition *productionSteeringTransition
			if err := fixture.steerer.submitOnceV2(t.Context()); !errors.As(err, &transition) {
				t.Fatalf("the vote did not end: %v", err)
			}
			if ended := fixture.restart(t); ended.Status != "failed" || !productionPendingNeverIncluded(ended) {
				t.Fatalf("the pending owner's own reason is not recognized: %s %q", ended.Status, ended.Error)
			}
		})
	}
}
