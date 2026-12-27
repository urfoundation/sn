//go:build linux || darwin

// The cap safe harbor's root cause (settlement amendment version 5,
// mainnet/CAP-SAFE-HARBOR.md): a deposit for epoch e is priced from epoch e-1's
// usage statement, which exists only once e-1's root is committed, so a pool had no
// weight while that root was not committed, and none for all of e once it missed its
// window (epochs 7 to 8 and 9 to 10 on mainnet), whatever was deposited. These tests
// use nothing the safe harbor added, so they run on a tree without it and fail there.
//
// The fixture is the deposit usage fixture moved on to a later decision epoch: epoch e
// spans [10 + 300e, 10 + 300(e+1)] with a root window of 50 blocks after it, and epoch
// 0, whose root was committed at block 312, holds the last verified usage: 3 GiB and
// 40 users, which owe 0.16 alpha.
package validator

import (
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/urnetwork/connect/v2026"

	"github.com/urfoundation/sn/v2026/amendment"
	"github.com/urfoundation/sn/v2026/demand/pricesheet"
	"github.com/urfoundation/sn/v2026/stabi"
)

// capSafeHarborTestCap is the price entry's cap: 1 alpha, above the 0.16 alpha that
// epoch 0's usage owes.
const capSafeHarborTestCap = 1_000_000_000

// capSafeHarborTestFixture audits operator 1's deposit for decision epoch epoch, whose
// source epoch is epoch-1.
type capSafeHarborTestFixture struct {
	*depositUsageTestFixture
	epoch uint64
	entry *pricesheet.Entry
}

// start is epoch's first block, the previous epoch's end.
func (self *capSafeHarborTestFixture) start(epoch uint64) uint64 {
	return 10 + epoch*self.query.policy.Settlement.EpochBlocks
}

// deadline is the last block epoch's root window admits.
func (self *capSafeHarborTestFixture) deadline(epoch uint64) uint64 {
	return self.start(epoch+1) + self.query.policy.Settlement.RootCommitWindowBlocks
}

// The version 5 line for the fixture's deployment, written out so the test holds the
// validator to the design's words.
func capSafeHarborTestLine(chainID uint64, netuid uint16, noID, fromEpoch uint64) string {
	return fmt.Sprintf("UR settlement amendment v5: chain %d, sn %d, no %d, from epoch %d, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs", chainID, netuid, noID, fromEpoch)
}

// line is operator noID's version 5 line from fromEpoch.
func (self *capSafeHarborTestFixture) line(noID, fromEpoch uint64) string {
	return capSafeHarborTestLine(self.cfg.ChainID, self.cfg.Netuid, noID, fromEpoch)
}

// capSafeHarborTestSign signs a line as a hardware wallet's personal_sign does.
func capSafeHarborTestSign(t testing.TB, key *ecdsa.PrivateKey, line string) string {
	t.Helper()
	signature, err := crypto.Sign(crypto.Keccak256(fmt.Appendf(nil, "\x19Ethereum Signed Message:\n%d%s", len(line), line)), key)
	if err != nil {
		t.Fatal(err)
	}
	signature[crypto.RecoveryIDOffset] += 27
	return fmt.Sprintf("0x%x", signature)
}

// publish serves an amendments file of lines, each signed by key, and points the
// steerer's amendments at it, as the published file is read: through a source that
// verifies it under the deployment's pinned signer, refreshed once.
func (self *capSafeHarborTestFixture) publish(t *testing.T, key *ecdsa.PrivateKey, lines ...string) {
	t.Helper()
	var file strings.Builder
	fmt.Fprintf(&file, "sn: %d\n", self.cfg.Netuid)
	if len(lines) > 0 {
		file.WriteString("signed_amendments:\n")
	}
	for _, line := range lines {
		fmt.Fprintf(&file, "  - line: \"%s\"\n    signature: \"%s\"\n", line, capSafeHarborTestSign(t, key, line))
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(file.String()))
	}))
	t.Cleanup(server.Close)
	signer, pinned := releaseAmendmentSigner(self.cfg.ChainID, self.cfg.Netuid)
	if !pinned {
		t.Fatal("the fixture's deployment has no pinned amendment signer")
	}
	amendments := &releaseAmendments{source: amendment.NewSource(server.URL, self.cfg.ChainID, self.cfg.Netuid, signer, nil), now: time.Now, timeout: 5 * time.Second}
	amendments.refresh(t.Context())
	self.steerer.amendments = amendments
}

// newCapSafeHarborTestFixture is the deposit usage fixture at decision epoch epoch,
// with epoch 0 settled, committed in its window and its statement published, no later
// epoch's root committed, and the signed price entry from epoch 1 with a 1 alpha cap.
// Statements are published under their own run.
func newCapSafeHarborTestFixture(t *testing.T, epoch uint64) *capSafeHarborTestFixture {
	t.Helper()
	self := &capSafeHarborTestFixture{depositUsageTestFixture: newDepositUsageTestFixture(t), epoch: epoch}
	self.operator.runID = ""
	self.entry = depositPriceTestEntry(t, self.cfg.Netuid, 1, capSafeHarborTestCap)
	self.price(self.entry)
	self.settle(t)
	coordinator := self.chain.coordinator
	self.set(t, "currentEpoch", coordinator.PackCurrentEpoch(), new(big.Int).SetUint64(epoch))
	for at := uint64(0); at <= epoch; at++ {
		atBig := new(big.Int).SetUint64(at)
		self.set(t, "policyAt", coordinator.PackPolicyAt(atBig), self.policySnapshot(self.query.policy.Settlement.RootCommitWindowBlocks))
		if at > 0 {
			self.set(t, "epochStartBlock", coordinator.PackEpochStartBlock(atBig), new(big.Int).SetUint64(self.start(at)))
			self.set(t, "epochEndBlock", coordinator.PackEpochEndBlock(new(big.Int).SetUint64(at-1)), new(big.Int).SetUint64(self.start(at)))
			if _, known := self.blocks[self.start(at)]; !known {
				self.blocks[self.start(at)] = [32]byte{0x22, byte(at)}
			}
			if _, known := self.blocks[self.deadline(at-1)]; !known {
				self.blocks[self.deadline(at-1)] = [32]byte{0x66, byte(at)}
			}
		}
		for index, operator := range self.query.operators {
			id := new(big.Int).SetUint64(operator.noID)
			self.set(t, "operatorAt", coordinator.PackOperatorAt(id, atBig), self.versions[index])
			if at > 0 && at < epoch {
				self.set(t, "rootCommitments", coordinator.PackRootCommitments(atBig, id), [32]byte{}, [32]byte{}, common.Address{}, uint64(0))
			}
		}
	}
	decision := new(big.Int).SetUint64(epoch)
	for _, operator := range self.query.operators {
		id := new(big.Int).SetUint64(operator.noID)
		self.set(t, "epochDeposits", coordinator.PackEpochDeposits(decision, id), big.NewInt(0))
		self.set(t, "epochConvictionAdded", coordinator.PackEpochConvictionAdded(decision, id), big.NewInt(0))
		for _, clientID := range operator.providerIDs {
			record := stabi.STCoordinatorBindingRecord{FleetId: [32]byte{0xa1}, Hotkey: chainBatchHotkey(2), ClientKey: [32]byte{0xa2}, CommitmentHash: [32]byte{0xa3}, Generation: 4, ValidFromEpoch: 0, ValidToEpoch: epoch + 1, Uid: 2}
			self.set(t, "bindingAt", coordinator.PackBindingAt([16]byte(clientID), decision), true, record)
		}
	}
	return self
}

// advanceTo moves the decision to block, in the fixture's decision epoch.
func (self *capSafeHarborTestFixture) advanceTo(block uint64) {
	self.advance(block)
	self.query.boundary.SettlementEpoch = self.epoch
}

// fundAt is operator 1's deposit in the decision epoch and its conviction before it.
func (self *capSafeHarborTestFixture) fundAt(t *testing.T, deposit, before *big.Int) {
	t.Helper()
	coordinator := self.chain.coordinator
	id, epoch := big.NewInt(1), new(big.Int).SetUint64(self.epoch)
	self.set(t, "epochDeposits", coordinator.PackEpochDeposits(epoch, id), deposit)
	self.set(t, "epochConvictionAdded", coordinator.PackEpochConvictionAdded(epoch, id), big.NewInt(0))
	self.set(t, "cumulativeConviction", coordinator.PackCumulativeConviction(id), new(big.Int).Add(before, deposit))
}

// runAt is the fixture's run for its decision epoch: live gathering, the pure
// measurement verifier, which must reach the same weights, and replay without the
// operator's API.
func (self *capSafeHarborTestFixture) runAt(t *testing.T) depositUsageTestRun {
	t.Helper()
	block := self.query.boundary.EVMBlock
	decision := releaseDepositAuditV2Artifact(ReleaseMeasurementV2Decision{DeploymentID: self.cfg.DeploymentID, ChainID: self.cfg.ChainID, GenesisHash: self.cfg.GenesisHash, Coordinator: self.cfg.Coordinator, SettlementVault: self.cfg.SettlementVault, ValidatorID: self.cfg.ValidatorID, Netuid: self.cfg.Netuid,
		SubnetEpoch: 90, NativeSnapshotBlock: block, NativeSnapshotHash: releaseHex32([32]byte{0x63}), EVMSnapshotBlock: block, EVMSnapshotHash: self.query.boundary.EVMBlockHash, SettlementEpoch: self.epoch, PolicyHash: self.cfg.PolicyHash, SelfUID: 2}, nil, self.cfg.Policy)
	decision.DepositPriceEntry = newReleaseDepositPriceEntry(self.steerer.depositPrices.entryAt(self.epoch))
	weights, pools, audits, err := self.steerer.gatherPoolWeightsV2(t.Context(), self.snapshot(), map[uint64]map[connect.Id]bool{}, self.hotkeyUIDs(), decision)
	if err != nil {
		t.Fatal(err)
	}
	decision.Pools, decision.DepositAudits = pools, audits
	verified, err := VerifyReleaseStatsMeasurement(self.stats)
	if err != nil {
		t.Fatal(err)
	}
	_, verifiedWeights, _, err := releaseMeasurementPools(decision, map[uint64]VerifiedReleaseStats{1: verified, 2: verified}, map[uint64]map[connect.Id]bool{}, map[uint64]bool{})
	if err != nil {
		t.Fatalf("pure measurement verification refused the live audit %+v: %v", audits[0], err)
	}
	if len(weights) != len(verifiedWeights) {
		t.Fatalf("live weights %v differ from verified weights %v", weights, verifiedWeights)
	}
	result := depositUsageTestRun{audit: audits[0], decision: decision}
	for index := range weights {
		if weights[index].UID != verifiedWeights[index].UID || weights[index].Score.Cmp(verifiedWeights[index].Score) != 0 {
			t.Fatalf("live weights %v differ from verified weights %v", weights, verifiedWeights)
		}
		if weights[index].UID == pools[0].UID {
			result.score = weights[index].Score
		}
	}
	before := self.operator.requests.Load()
	replayed := self.replay(t, decision)
	if !slices.Equal(replayed, audits) {
		t.Fatalf("replay %+v differs from live %+v", replayed, audits)
	}
	if self.operator.requests.Load() != before {
		t.Fatal("replay asked the operator's API for a past fact")
	}
	return result
}

// requireCapSafeHarborWeight requires the audit of a cap deposit to be compliant under
// the safe harbor, weighted by epoch 0's verified usage: 0.16 alpha of demand at a
// quality of 0.9, the weight a compliant deposit for that usage earns.
func requireCapSafeHarborWeight(t *testing.T, run depositUsageTestRun, sourceEpoch uint64) {
	t.Helper()
	audit := run.audit
	if audit.Status != "cap_safe_harbor" || !audit.Compliant || audit.Disposition != "pool_weight_eligible" || audit.Error != "" || audit.SourceEpoch != sourceEpoch ||
		audit.UsageBytes != 3<<30 || audit.Users != depositUsageTestUsers || audit.RequiredDepositRao != fmt.Sprint(capSafeHarborTestCap) || audit.ObservedDepositRao != fmt.Sprint(capSafeHarborTestCap) {
		t.Fatalf("a deposit of exactly the cap while epoch %d's root is not committed: want cap_safe_harbor, compliant, weighted by epoch 0's usage; got %+v", sourceEpoch, audit)
	}
	if want := big.NewRat(9*160_000_000, 10); run.score == nil || run.score.Cmp(want) != 0 {
		t.Fatalf("weight %v, want %v, what epoch 0's verified usage earns", run.score, want)
	}
}

// The root cause: epoch 1's root missed its window, and operator 1 deposited exactly
// the cap for epoch 2. Before the safe harbor the audit was artifact_unavailable and
// the pool had no weight for all of epoch 2.
func TestCapSafeHarborMissedRootCapDepositKeepsWeight(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.deadline(1) + 5)
	requireCapSafeHarborWeight(t, fixture.runAt(t), 1)
}

// The same while epoch 1's root window is still open and its root not committed yet:
// before the safe harbor the audit was artifact_pending, no weight, from the epoch's
// start until the root was committed, up to the whole window.
func TestCapSafeHarborPendingRootCapDepositKeepsWeight(t *testing.T) {
	fixture := newCapSafeHarborTestFixture(t, 2)
	fixture.publish(t, depositPriceTestKey, fixture.line(1, 2))
	fixture.fundAt(t, big.NewInt(capSafeHarborTestCap), big.NewInt(0))
	fixture.advanceTo(fixture.start(2) + 5)
	requireCapSafeHarborWeight(t, fixture.runAt(t), 1)
}
