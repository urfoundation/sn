// `provider fleet bind` must not sign or send a binding whose first epoch
// nobody meant, such as the chain's own epoch number: it would never count.
package miner

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/urfoundation/sn/v2026/stabi"
)

func TestFleetBindRefusesAFarStart(t *testing.T) {
	binding := func(from uint64, to uint64) stabi.STCoordinatorBindingRecord {
		return stabi.STCoordinatorBindingRecord{Generation: 1, ValidFromEpoch: from, ValidToEpoch: to}
	}
	cleaned := binding(8, 19)
	cleaned.Cleaned = true
	early, late := fleetBindingRunwayBlocks, fleetBindingRunwayBlocks-1
	// the current epoch is 9
	for _, test := range []struct {
		name       string
		nextBlocks uint64
		bindings   []stabi.STCoordinatorBindingRecord
		from       uint64
		// the epoch the refusal names, 0 when the binding is taken
		want uint64
		// how the refusal begins that says to revoke the binding on record
		revoke string
	}{
		{name: "the next epoch", nextBlocks: early, from: 10},
		{name: "the chain's own epoch number", nextBlocks: early, from: 40_001, want: 10},
		{name: "the epoch after the next", nextBlocks: early, from: 11, want: 10},
		{name: "the epoch after the next, close to the next", nextBlocks: late, from: 11},
		{name: "two epochs after the next, close to the next", nextBlocks: late, from: 12, want: 10},
		{name: "the current epoch", nextBlocks: early, from: 9, want: 10},
		{name: "after its binding", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(8, 19)}, from: 20},
		{name: "later than after its binding", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(8, 19)}, from: 21, want: 20},
		{name: "after its renewal", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(8, 19), binding(20, 31)}, from: 32},
		{name: "past its renewal", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(8, 19), binding(20, 31)}, from: 33, want: 32},
		{name: "after a binding that ended", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(1, 8)}, from: 10},
		{name: "after a cleaned binding", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{cleaned}, from: 20, want: 10},
		{name: "after a far binding", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(40_001, 40_012)}, from: 40_013, want: 10, revoke: "epoch 40001: "},
		{name: "the next epoch before a far binding", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(40_001, 40_012)}, from: 10, want: 10, revoke: "epoch 40001: "},
		{name: "between its binding and a far one", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(8, 19), binding(40_001, 40_012)}, from: 20, want: 20, revoke: "epoch 40001: "},
		{name: "the next epoch, with a binding made close to it", nextBlocks: late, bindings: []stabi.STCoordinatorBindingRecord{binding(11, 22)}, from: 10, want: 10, revoke: "epoch 11: there is nothing more to do; to replace it, "},
		{name: "a binding made close to the next epoch, once more", nextBlocks: late, bindings: []stabi.STCoordinatorBindingRecord{binding(11, 22)}, from: 11, want: 10, revoke: "epoch 11: there is nothing more to do; to replace it, "},
		{name: "the next epoch after a far binding was revoked", nextBlocks: early, bindings: []stabi.STCoordinatorBindingRecord{binding(40_001, 9)}, from: 10},
	} {
		for _, mainnet := range []bool{true, false} {
			name := test.name + ", mainnet " + strconv.FormatBool(mainnet)
			fixture := newFleetMainnetTestFixture(t)
			if !mainnet {
				fixture.manifest.ChainID, fixture.evmChainId = 945, 945
				delete(fixture.opts, "--mainnet-runtime-authority")
				delete(fixture.opts, "--mainnet-runtime-authority-sha256")
			}
			fixture.evmNextEpochBlocks, fixture.evmBindings = test.nextBlocks, test.bindings
			fixture.opts["--valid_from_epoch"] = strconv.FormatUint(test.from, 10)
			fixture.opts["--valid_to_epoch"] = strconv.FormatUint(test.from+11, 10)
			err := fleetBind(fixture.durable.Context, fixture.opts, fixture.manifest)
			if test.want == 0 {
				if err != nil {
					t.Errorf("%s: %v", name, err)
				}
				continue
			}
			want := "it has to be " + strconv.FormatUint(test.want, 10) + ", which begins around "
			if test.revoke != "" {
				want = "which begins with " + test.revoke + "first revoke it with its own manifest, of generation 1, and --effective_epoch=10, then publish a manifest of a higher generation and bind with --valid_from_epoch=" + strconv.FormatUint(test.want, 10) + ";"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", name, err, want)
			}
			if fixture.count("eth_estimateGas") != 0 {
				t.Errorf("%s: a refused binding was signed and tried", name)
			}
		}
	}
}

// A bind that was sent and whose answer was lost is taken up again, also when
// its binding is on chain and its first epoch has started, so that the same
// epoch would be refused for a new one.
func TestFleetBindResumesPastItsStart(t *testing.T) {
	fixture := newFleetMainnetTestFixture(t)
	fixture.opts["--dry-run"] = false
	fixture.rpcFailure = func(method string) error {
		if method == "eth_sendRawTransaction" {
			return errors.New("synthetic accepted but acknowledgment lost")
		}
		return nil
	}
	if err := fleetBind(fixture.durable.Context, fixture.opts, fixture.manifest); err == nil {
		t.Fatal("a send without an answer reported success")
	}
	fixture.stateLock.Lock()
	fixture.evmEpoch = 10
	fixture.evmBindings = []stabi.STCoordinatorBindingRecord{{Generation: 2, ValidFromEpoch: 10, ValidToEpoch: 20}}
	fixture.stateLock.Unlock()
	// resumed, then read back from the finished record
	for range 2 {
		if err := fleetBind(fixture.durable.Context, fixture.opts, fixture.manifest); err != nil {
			t.Fatal(err)
		}
	}
	if got := fixture.count("eth_sendRawTransaction"); got != 1 {
		t.Fatalf("the bind was sent %d times", got)
	}
}
