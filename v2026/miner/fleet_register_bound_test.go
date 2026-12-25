// `provider fleet register` must say before the burn is paid that a device of
// the fleet is bound to another hotkey: the burn isn't refunded, and the new
// hotkey can't bind that device.
package miner

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"

	snchain "github.com/urfoundation/sn/v2026/chain"
	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/stabi"
)

// Runs run with the process's standard output in a file, and returns it.
func captureStdoutForTest(t *testing.T, run func() error) (string, error) {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stdout := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = stdout }()
	runErr := run()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(output), runErr
}

// Puts the manifest's hotkey on the subnet, under the fixture's coldkey.
func (self *fleetMainnetTestFixture) registerHotkey(t *testing.T) {
	t.Helper()
	metadata, _, err := crv4.DecodeRuntimeMetadata(self.metadata)
	if err != nil {
		t.Fatal(err)
	}
	uidKey, err := types.CreateStorageKey(metadata, "SubtensorModule", "Uids", snchain.NetuidArg(25), self.manifest.Hotkey[:])
	if err != nil {
		t.Fatal(err)
	}
	ownerKey, err := types.CreateStorageKey(metadata, "SubtensorModule", "Owner", self.manifest.Hotkey[:])
	if err != nil {
		t.Fatal(err)
	}
	coldkey, err := snchain.LoadKeypairFile(fleetOpt(self.opts, "--coldkey_seed_file"))
	if err != nil {
		t.Fatal(err)
	}
	owner := coldkey.PublicKey()
	self.storage[uidKey.Hex()] = codec.HexEncodeToString(binary.LittleEndian.AppendUint16(nil, 7))
	self.storage[ownerKey.Hex()] = codec.HexEncodeToString(owner[:])
}

// The current epoch is 9.
func TestFleetRegisterWarnsOfABoundDevice(t *testing.T) {
	const refused = "add --register-anyway"
	binding := func(hotkey byte, from uint64, to uint64) stabi.STCoordinatorBindingRecord {
		return stabi.STCoordinatorBindingRecord{Hotkey: [32]byte{hotkey}, Generation: 1, ValidFromEpoch: from, ValidToEpoch: to}
	}
	cleaned := binding(0x71, 8, 19)
	cleaned.Cleaned = true
	for _, test := range []struct {
		name     string
		bindings []stabi.STCoordinatorBindingRecord
		// the binding is to the manifest's own hotkey
		own bool
		// the hotkey is registered already
		registered bool
		// the endpoint can't read the coordinator
		unreadable bool
		// the epochs the warning names, "" without a warning
		warning string
	}{
		{name: "no binding"},
		{name: "bound to another hotkey", bindings: []stabi.STCoordinatorBindingRecord{binding(0x71, 8, 19)}, warning: "epochs 8 to 19"},
		{name: "a binding that hasn't begun", bindings: []stabi.STCoordinatorBindingRecord{binding(0x71, 10, 21)}, warning: "epochs 10 to 21"},
		{name: "a far binding", bindings: []stabi.STCoordinatorBindingRecord{binding(0x71, 40_001, 40_012)}, warning: "epochs 40001 to 40012"},
		{name: "a binding in its last epoch", bindings: []stabi.STCoordinatorBindingRecord{binding(0x71, 1, 9)}},
		{name: "a binding that was cleaned", bindings: []stabi.STCoordinatorBindingRecord{cleaned}},
		{name: "bound to this hotkey, whose UID was replaced", bindings: []stabi.STCoordinatorBindingRecord{binding(0, 8, 19)}, own: true},
		{name: "bound to another hotkey, and nothing to pay", bindings: []stabi.STCoordinatorBindingRecord{binding(0x71, 8, 19)}, registered: true},
		{name: "an endpoint without the coordinator", unreadable: true},
	} {
		for _, mode := range []struct {
			mainnet, apply, anyway bool
		}{{mainnet: true}, {mainnet: true, apply: true}, {mainnet: true, apply: true, anyway: true}, {}} {
			name := test.name + ", mainnet " + strconv.FormatBool(mode.mainnet) + ", apply " + strconv.FormatBool(mode.apply) + ", anyway " + strconv.FormatBool(mode.anyway)
			fixture := newFleetMainnetTestFixture(t)
			fixture.opts["--substrate"] = []string{fixture.nativeWebsocket(t, true)}
			fixture.opts["--apply"], fixture.opts["--dry-run"], fixture.opts["--register-anyway"] = mode.apply, !mode.apply, mode.anyway
			fixture.evmBindings = test.bindings
			if test.own {
				fixture.evmBindings[0].Hotkey = fixture.manifest.Hotkey
			}
			if test.registered {
				fixture.registerHotkey(t)
			}
			if !mode.mainnet {
				expected, _, _, _ := fleetRuntimeCurrentTestArtifactInputs(t)
				fixture.version, fixture.code, fixture.manifest.ChainID = expected.Version, expected.CodeHash, 945
				fixture.opts["--mainnet-runtime-authority"], fixture.opts["--mainnet-runtime-authority-sha256"] = "", ""
			}
			if test.unreadable {
				fixture.rpcFailure = func(method string) error {
					if method == "eth_call" {
						return errors.New("synthetic endpoint without the coordinator")
					}
					return nil
				}
			}
			output, err := captureStdoutForTest(t, func() error {
				return fleetRegister(fixture.durable.Context, fixture.opts, fixture.manifest)
			})
			if refuse := (test.warning != "" || test.unreadable) && mode.apply && !mode.anyway; refuse != (err != nil) || refuse && !strings.Contains(err.Error(), refused) {
				t.Errorf("%s: %v", name, err)
			} else if quoted := fixture.count("payment_queryInfo") != 0; quoted != (!refuse && !test.registered) {
				t.Errorf("%s: signed and quoted %t", name, quoted)
			}
			if sent := fixture.count("author_submitAndWatchExtrinsic") != 0; sent != (err == nil && mode.apply && !test.registered) {
				t.Errorf("%s: sent %t", name, sent)
			}
			if warned := strings.Contains(output, "already have a binding to another hotkey"); warned != (test.warning != "") || !strings.Contains(output, test.warning) {
				t.Errorf("%s: warned %t, want %q\n%s", name, warned, test.warning, output)
			}
			if unknown := strings.Contains(output, "couldn't check whether a device"); unknown != test.unreadable {
				t.Errorf("%s: said that it couldn't check %t\n%s", name, unknown, output)
			}
		}
	}
}
