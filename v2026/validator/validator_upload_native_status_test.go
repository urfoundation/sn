//go:build linux || darwin

// The api reports, from its upload admission, when the production approval it
// loaded ends and whether the native chain's runtime is one it admits, so an
// approval lapse pages weeks ahead and an unadmitted runtime pages at once
// (EPOCH-CLOSE-AUTONOMY.md B1, B6). Both read only what the admission already
// holds: the approval authenticated at load and the refreshes' own reads.
package validator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"

	"github.com/urfoundation/sn/v2026/crv4"
)

// The window is the loaded approval's own: the original approval, a renewal's
// current approval (not its retained predecessor), and a treasury approval.
// A deployment without a loaded approval, or a copy changed after load, has
// none.
func TestValidatorUploadApprovalWindowReportsTheLoadedApproval(t *testing.T) {
	fixture := newValidatorUploadProductionTestFixture(t)
	owner := fixture.owner(t)
	window, ok := owner.Deployment().ApprovalWindow()
	if want := (ValidatorUploadApprovalWindow{ValidFromNativeBlock: 101, ValidThroughNativeBlock: 200, ValidThroughNativeEpoch: 30}); !ok || window != want {
		t.Fatalf("loaded approval window = %+v %v, want %+v", window, ok, want)
	}
	changed := owner.Deployment()
	changed.MaximumSubnetUIDs++
	if window, ok := changed.ApprovalWindow(); ok || window != (ValidatorUploadApprovalWindow{}) {
		t.Fatalf("a deployment changed after load reports %+v", window)
	}
	if window, ok := fixture.config.Deployment.ApprovalWindow(); ok || window != (ValidatorUploadApprovalWindow{}) {
		t.Fatalf("an unloaded deployment reports %+v", window)
	}
	testnet := newValidatorUploadAuthorityTestFixture(t)
	if testnet.config().Deployment.ChainID == 964 {
		t.Fatal("fixture is not a testnet deployment")
	}
	testnetOwner, err := newValidatorUploadAdmissionState(t.Context(), testnet.chain, testnet.native.chain, testnet.config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(testnetOwner.cancel)
	if window, ok := testnetOwner.Deployment().ApprovalWindow(); ok || window != (ValidatorUploadApprovalWindow{}) {
		t.Fatalf("a testnet admission reports %+v", window)
	}
	for _, treasury := range []bool{false, true} {
		retained := newValidatorUploadRetainedTestFixture(t, treasury)
		deployment, err := loadValidatorUploadRuntimeContext(t.Context(), retained.deployment, retained.pinned)
		if err != nil {
			t.Fatal(err)
		}
		approved, err := ownerRecycleProductionApproval(retained.cfg)
		if err != nil {
			t.Fatal(err)
		}
		want := ValidatorUploadApprovalWindow{ValidFromNativeBlock: approved.Approval.ValidFromNativeBlock, ValidThroughNativeBlock: approved.Approval.ValidThroughNativeBlock,
			ValidThroughNativeEpoch: approved.Approval.Production.ValidThroughNativeEpoch}
		window, ok := deployment.ApprovalWindow()
		if !ok || window != want || len(deployment.productionRuntime.history) == 0 {
			t.Fatalf("treasury %v: window %+v %v, want the current approval's %+v", treasury, window, ok, want)
		}
		if !treasury && window.ValidFromNativeBlock != 102 {
			t.Fatalf("a renewal reports its predecessor's window %+v", window)
		}
	}
}

// Each refresh keeps its finalized head and the runtime there. A head past the
// approval's window is refused unread and keeps the last head inside it; an
// unreviewed runtime is named as refused until the approved one returns.
func TestValidatorUploadNativeStatusFollowsTheRefreshes(t *testing.T) {
	fixture := newValidatorUploadProductionTestFixture(t)
	production := fixture.production
	approved := fixture.config.Deployment.NativeRuntime.Version
	unreviewed := approved
	unreviewed.SpecVersion++
	inner := production.rpc.client.callContext
	refuse := false
	production.rpc.client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if refuse && method == "state_getRuntimeVersion" && len(args) != 0 && fmt.Sprint(args[len(args)-1]) == mainnetRuntimeTestBlock(production.rpc.head).Hex() {
			return setValidatorRuntimeIdentityTestResult(result, map[string]any{"specName": unreviewed.SpecName, "specVersion": unreviewed.SpecVersion,
				"transactionVersion": unreviewed.TransactionVersion, "stateVersion": unreviewed.StateVersion, "apis": []any{[]any{"0x8375104b299b74c5", 2}}})
		}
		return inner(ctx, result, method, args...)
	}
	owner := fixture.owner(t)
	clock := fixture.upload.now
	owner.clock = func() time.Time { return clock }
	if status := owner.NativeStatus(); status != (ValidatorUploadNativeStatus{}) {
		t.Fatalf("status before any refresh = %+v", status)
	}
	headTime := time.UnixMilli(int64(fixture.upload.currentMillis)).UTC()
	admittedAt150 := ValidatorUploadNativeStatus{HeadBlock: 150, HeadTime: headTime, Runtime: approved, RuntimeAdmitted: true, RuntimeObserved: clock}
	if err := owner.refresh(t.Context(), fixture.upload.now); err != nil || owner.NativeStatus() != admittedAt150 {
		t.Fatalf("after an admitting refresh at 150: %+v %v", owner.NativeStatus(), err)
	}
	clock = clock.Add(time.Second)
	production.rpc.head = 201
	if err := owner.refresh(t.Context(), fixture.upload.now); err == nil || owner.NativeStatus() != admittedAt150 {
		t.Fatalf("a head past the window changed the status: %+v %v", owner.NativeStatus(), err)
	}
	production.rpc.head, refuse = 180, true
	clock = clock.Add(time.Second)
	refused := ValidatorUploadNativeStatus{HeadBlock: 150, HeadTime: headTime, Runtime: unreviewed, RuntimeAdmitted: false, RuntimeObserved: clock}
	if err := owner.refresh(t.Context(), fixture.upload.now); err == nil || owner.NativeStatus() != refused {
		t.Fatalf("an unreviewed runtime at 180: %+v %v, want %+v", owner.NativeStatus(), err, refused)
	}
	refuse = false
	clock = clock.Add(time.Second)
	if err := owner.refresh(t.Context(), fixture.upload.now); err != nil {
		t.Fatal(err)
	}
	if status := owner.NativeStatus(); status.HeadBlock != 180 || !status.RuntimeAdmitted || status.Runtime != approved || status.RuntimeObserved != clock {
		t.Fatalf("the approved runtime returned at 180: %+v", status)
	}
}

// Under a config that admits successors, an admitted successor reads as
// admitted under its own version, and a successor the profile refuses (here a
// raised transaction version no review covers) reads as refused, named.
func TestValidatorUploadNativeStatusNamesSuccessors(t *testing.T) {
	fixture := newValidatorUploadProductionTestFixture(t)
	production := fixture.production
	production.cfg.RuntimeSuccessorProfile = crv4.ValidatorProducerRuntimeProfile
	production.resignAndLoad(t)
	raw, err := os.ReadFile(production.path)
	if err != nil {
		t.Fatal(err)
	}
	fixture.config.ProductionRuntimeConfig = mainnetRuntimeTestWriteBytes(t, filepath.Join(identityTestStateDir(t), "successor-production.yml"), raw)
	successor := productionUpgradeTestMetadata(t, production.rpc.metadata, nil)
	transactionVersion := uint32(1)
	inner := production.rpc.client.callContext
	production.rpc.client.callContext = func(ctx context.Context, result any, method string, args ...any) error {
		if (method == "state_getRuntimeVersion" || method == "state_getStorageHash" || method == "state_getMetadata") && len(args) != 0 {
			hash, err := types.NewHashFromHexString(fmt.Sprint(args[len(args)-1]))
			if err != nil {
				return err
			}
			if number, err := mainnetRuntimeTestNumber(hash); err == nil && number >= productionSuccessorTestUpgradeBlock {
				switch method {
				case "state_getRuntimeVersion":
					return setValidatorRuntimeIdentityTestResult(result, map[string]any{"specName": "node-subtensor", "specVersion": production.cfg.RuntimeSpec + 1,
						"transactionVersion": transactionVersion, "stateVersion": 1, "apis": []any{[]any{"0x8375104b299b74c5", 2}}})
				case "state_getStorageHash":
					return setValidatorRuntimeIdentityTestResult(result, releaseHex32([32]byte{0x47, 0x04}))
				default:
					return setValidatorRuntimeIdentityTestResult(result, successor)
				}
			}
		}
		return inner(ctx, result, method, args...)
	}
	owner := fixture.owner(t)
	if err := owner.refresh(t.Context(), fixture.upload.now); err != nil || owner.NativeStatus().Runtime != fixture.config.Deployment.NativeRuntime.Version || !owner.NativeStatus().RuntimeAdmitted {
		t.Fatalf("prerequisite: the approved runtime at 150: %+v %v", owner.NativeStatus(), err)
	}
	next := crv4.RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: production.cfg.RuntimeSpec + 1, TransactionVersion: 1, StateVersion: 1}
	production.rpc.head = 170
	if err := owner.refresh(t.Context(), fixture.upload.now); err != nil {
		t.Fatal("the admitted successor at 170:", err)
	}
	if status := owner.NativeStatus(); status.HeadBlock != 170 || status.Runtime != next || !status.RuntimeAdmitted {
		t.Fatalf("the admitted successor at 170 reads %+v", status)
	}
	transactionVersion = 7
	production.rpc.head = 175
	err = owner.refresh(t.Context(), fixture.upload.now)
	var refusal *crv4.RuntimeSuccessorRefusedError
	next.TransactionVersion = 7
	if status := owner.NativeStatus(); err == nil || !errors.As(err, &refusal) || status.HeadBlock != 170 || status.Runtime != next || status.RuntimeAdmitted {
		t.Fatalf("a refused successor at 175 reads %+v (%v)", status, err)
	}
}
