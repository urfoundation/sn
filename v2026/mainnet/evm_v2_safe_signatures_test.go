// The reviews with a governance Safe of more than one owner (owner decision
// 2026-12-09): the Safe's 1-of-1 owner adds two owners, then the threshold
// is two, as the Safe's own addOwnerWithThreshold calls do it. Review then
// needs the owner who sends execTransaction, whose sending is one approval,
// and an EIP-712 signature of the Safe transaction from another owner. It
// prints the typed data they sign, verifies each signature against the Safe's
// own hash and owners, and builds the sender's execTransaction with exactly
// the threshold's signatures in owner order, which the pinned Safe 1.4.1
// then accepts. Fewer refuse before anything is built. The 1-of-1 Safe's
// review is unchanged.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"

	"github.com/urfoundation/sn/v2026/merkle"
)

// addSafeOwner has the Safe execute addOwnerWithThreshold(owner, threshold)
// on itself, signed as a 1-of-1 Safe's owner signs: by sending it.
func (self *upgradeTestChain) addSafeOwner(t *testing.T, owner common.Address, threshold int64) {
	t.Helper()
	call, err := self.safeAbi.Pack("addOwnerWithThreshold", owner, big.NewInt(threshold))
	if err != nil {
		t.Fatal(err)
	}
	data, err := upgradeSafeAbi.Pack("execTransaction", self.safe, new(big.Int), call, uint8(0),
		new(big.Int), new(big.Int), new(big.Int), common.Address{}, common.Address{}, upgradeOwnerSignature(self.safeOwner.address))
	if err != nil {
		t.Fatal(err)
	}
	self.must(self.safeOwner, self.safe, nil, data)
}

// safeNonce is the Safe's nonce at the head.
func (self *upgradeTestChain) safeNonce(t *testing.T) uint64 {
	t.Helper()
	data, err := self.safeAbi.Pack("nonce")
	if err != nil {
		t.Fatal(err)
	}
	out, err := self.chain.call(self.safe, data)
	if err != nil {
		t.Fatal(err)
	}
	return new(big.Int).SetBytes(out).Uint64()
}

// The parts of a review's output these tests read, whatever review's own
// types hold.
type safeSignaturesTestReview struct {
	SafeTx *struct {
		Nonce      string          `json:"nonce"`
		SafeTxHash string          `json:"safe_tx_hash"`
		TypedData  json.RawMessage `json:"typed_data"`
	} `json:"safe_transaction"`
	OwnerTx *struct {
		From      string `json:"from"`
		To        string `json:"to"`
		Data      string `json:"data"`
		Signature string `json:"signature"`
		Signers   []struct {
			Owner string `json:"owner"`
			Kind  string `json:"kind"`
		} `json:"signers"`
	} `json:"owner_transaction"`
	Preflight struct {
		Ran    bool   `json:"ran"`
		Result string `json:"result"`
	} `json:"preflight"`
}

func decodeSafeSignaturesReview(t *testing.T, stdout string) safeSignaturesTestReview {
	t.Helper()
	var review safeSignaturesTestReview
	if err := json.Unmarshal([]byte(stdout), &review); err != nil {
		t.Fatalf("review output: %v\n%s", err, stdout)
	}
	return review
}

// safeTypedDataHash hashes a review's typed data as an EIP-712 wallet does
// before it signs.
func safeTypedDataHash(t *testing.T, raw json.RawMessage) common.Hash {
	t.Helper()
	var typed apitypes.TypedData
	if err := json.Unmarshal(raw, &typed); err != nil {
		t.Fatalf("typed data: %v\n%s", err, raw)
	}
	hash, _, err := apitypes.TypedDataAndHash(typed)
	if err != nil {
		t.Fatalf("typed data hash: %v\n%s", err, raw)
	}
	return common.BytesToHash(hash)
}

// safeOwnerSignature is an owner's EIP-712 signature of a Safe transaction
// hash, with v 27 or 28 as a hardware wallet gives it.
func safeOwnerSignature(t *testing.T, owner *e2eActor, hash common.Hash) []byte {
	t.Helper()
	signature, err := crypto.Sign(hash.Bytes(), owner.key)
	if err != nil {
		t.Fatal(err)
	}
	signature[64] += 27
	return signature
}

// safeSignatureFlag is one --signature value.
func safeSignatureFlag(owner *e2eActor, signature []byte) string {
	return owner.address.Hex() + ":" + hexutil.Encode(signature)
}

// The signatures the Safe checks, in owner order: the sender's approval by
// sending, and the other owners' EIP-712 signatures.
func safeOrderedSignatures(sender common.Address, others map[common.Address][]byte) []byte {
	owners := []common.Address{sender}
	for owner := range others {
		owners = append(owners, owner)
	}
	slices.SortFunc(owners, func(a, b common.Address) int { return bytes.Compare(a.Bytes(), b.Bytes()) })
	var signatures []byte
	for _, owner := range owners {
		if owner == sender {
			signatures = append(signatures, upgradeOwnerSignature(sender)...)
		} else {
			signatures = append(signatures, others[owner]...)
		}
	}
	return signatures
}

// MS-1: a 2-of-3 Safe proposes to the timelock. Review without a sender, or
// with the sender's approval alone, refuses and builds nothing, naming what
// is missing. The signing request prints the Safe transaction and its typed
// data, which hash to the Safe's own transaction hash, with no owner
// transaction. Signatures that are not another owner's, of this hash, refuse,
// and so do more than the threshold. With the second owner's signature the
// review builds the sender's execTransaction with both, in owner order, and
// preflights it; the sender sends exactly it, the Safe accepts it, and the
// timelock logs the schedule.
func TestOwnerCallSettlement2ThroughATwoOfThreeSafe(t *testing.T) {
	safeOwner, second, third, stranger := newE2EActor("safe-owner"), newE2EActor("safe-owner-2"), newE2EActor("safe-owner-3"), newE2EActor("stranger")
	f := &upgradeTestChain{e2eFixture: newE2EFixture(t, e2eDefaultFirst, safeOwner, second, third, stranger), safeOwner: safeOwner}
	f.installSafe(t)
	f.upgrade(t)
	timelock := f.installTimelock(t, settlement2TimelockMinDelay, []common.Address{f.safe}, []common.Address{{}}, common.Address{})
	f.handToTimelock(t, timelock)
	f.addSafeOwner(t, second.address, 1)
	f.addSafeOwner(t, third.address, 2)

	// The sweep, as in UP-5.
	sweep := f.firstEpoch
	f.chain.rollTo(f.end(sweep))
	root := [32]byte(merkle.PayoutLeaf(f.vault2Coldkey, big.NewInt(10_000)))
	record := sha256.Sum256([]byte("e2e v1 sweep record"))
	f.commitV1(sweep, root, record)
	recordArgs := []string{"--function", "recordV1Sweep", "--no-id", "1", "--epoch", "2", "--artifact-hash", common.Hash(record).Hex(), "--timelock", timelock.Hex()}
	recordData, err := settlement2PhaseCAbi.Pack("recordV1Sweep", big.NewInt(e2eNoID), big.NewInt(2), common.Hash(record))
	if err != nil {
		t.Fatal(err)
	}
	id := settlement2TimelockOperation(f.settlement, new(big.Int), recordData, common.Hash{})
	sender := []string{"--sender", safeOwner.address.Hex()}
	with := func(extra ...string) []string { return append(slices.Clone(recordArgs), extra...) }
	nonce := f.safeNonce(t)

	// No sender: the Safe has three owners, so review names the one who sends.
	if stdout, code, stderr := f.ownerCallStdout(recordArgs...); code != 3 || stdout != "" || !strings.Contains(stderr, "the Safe has 3 owners at threshold 2") || !strings.Contains(stderr, "--sender") {
		t.Fatalf("a review with no sender: exit %d\n%s\n%s", code, stdout, stderr)
	}

	// The sender's approval alone is one signature of the two: refused before
	// any owner transaction is built.
	stdout, code, stderr := f.ownerCallStdout(with(sender...)...)
	if code != 3 || stdout != "" || !strings.Contains(stderr, "the Safe needs 2 signatures and the review has 1") || !strings.Contains(stderr, "--signing-request") {
		t.Fatalf("the sender alone: exit %d\n%s\n%s", code, stdout, stderr)
	}

	// The signing request: the Safe transaction and its typed data, no owner
	// transaction.
	stdout, code, stderr = f.ownerCallStdout(with("--signing-request")...)
	if code != 0 {
		t.Fatalf("signing request: exit %d\n%s", code, stderr)
	}
	request := decodeSafeSignaturesReview(t, stdout)
	if request.SafeTx == nil || request.OwnerTx != nil || request.Preflight.Ran || request.SafeTx.Nonce != new(big.Int).SetUint64(nonce).String() {
		t.Fatalf("signing request: %s", stdout)
	}
	hash := common.HexToHash(request.SafeTx.SafeTxHash)
	if typed := safeTypedDataHash(t, request.SafeTx.TypedData); typed != hash {
		t.Fatalf("the typed data hashes to %s, the Safe transaction to %s", typed, hash)
	}
	scheduleData, err := settlement2TimelockAbi.Pack("schedule", f.settlement, new(big.Int), recordData, [32]byte{}, [32]byte{}, big.NewInt(settlement2TimelockMinDelay))
	if err != nil {
		t.Fatal(err)
	}
	query, err := f.safeAbi.Pack("getTransactionHash", timelock, new(big.Int), scheduleData, uint8(0), new(big.Int), new(big.Int), new(big.Int), common.Address{}, common.Address{}, new(big.Int).SetUint64(nonce))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := f.chain.call(f.safe, query); err != nil || common.BytesToHash(out) != hash {
		t.Fatalf("the Safe hashes its schedule as %x, review as %s: %v", out, hash, err)
	}

	// Signatures that are not another owner's of this hash.
	secondSignature := safeOwnerSignature(t, second, hash)
	otherHash := crypto.Keccak256Hash(hash.Bytes())
	for _, c := range []struct {
		name    string
		extra   []string
		refusal string
	}{
		{name: "a stranger's", extra: []string{"--signature", safeSignatureFlag(stranger, safeOwnerSignature(t, stranger, hash))}, refusal: "is not an owner of the Safe"},
		{name: "one naming the second owner, signed by the third", extra: []string{"--signature", safeSignatureFlag(second, safeOwnerSignature(t, third, hash))}, refusal: "recovers to " + third.address.Hex()},
		{name: "the second owner's of another hash", extra: []string{"--signature", safeSignatureFlag(second, safeOwnerSignature(t, second, otherHash))}, refusal: "recovers to "},
		{name: "the sender's own", extra: []string{"--signature", safeSignatureFlag(safeOwner, safeOwnerSignature(t, safeOwner, hash))}, refusal: "the sender approves by sending"},
		{name: "the second owner's twice", extra: []string{"--signature", safeSignatureFlag(second, secondSignature), "--signature", safeSignatureFlag(second, secondSignature)}, refusal: "names " + second.address.Hex() + " twice"},
		{name: "three for a threshold of two", extra: []string{"--signature", safeSignatureFlag(second, secondSignature), "--signature", safeSignatureFlag(third, safeOwnerSignature(t, third, hash))}, refusal: "checks exactly its threshold of 2 signatures"},
	} {
		if stdout, code, stderr := f.ownerCallStdout(with(append(slices.Clone(sender), c.extra...)...)...); code != 3 || stdout != "" || !strings.Contains(stderr, c.refusal) {
			t.Errorf("%s: exit %d, want a refusal naming %q\n%s\n%s", c.name, code, c.refusal, stdout, stderr)
		}
	}
	if got := f.safeNonce(t); got != nonce {
		t.Fatalf("the Safe's nonce moved from %d to %d during review", nonce, got)
	}

	// The sender and the second owner: the review builds and preflights the
	// sender's execTransaction with both signatures in owner order.
	stdout, code, stderr = f.ownerCallStdout(with(append(slices.Clone(sender), "--signature", safeSignatureFlag(second, secondSignature))...)...)
	if code != 0 {
		t.Fatalf("two signatures: exit %d\n%s", code, stderr)
	}
	review := decodeSafeSignaturesReview(t, stdout)
	signatures := safeOrderedSignatures(safeOwner.address, map[common.Address][]byte{second.address: secondSignature})
	exec, err := upgradeSafeAbi.Pack("execTransaction", timelock, new(big.Int), scheduleData, uint8(0), new(big.Int), new(big.Int), new(big.Int), common.Address{}, common.Address{}, signatures)
	if err != nil {
		t.Fatal(err)
	}
	if review.OwnerTx == nil || review.OwnerTx.From != safeOwner.address.Hex() || review.OwnerTx.To != f.safe.Hex() || review.OwnerTx.Signature != hexutil.Encode(signatures) ||
		review.OwnerTx.Data != hexutil.Encode(exec) || len(review.OwnerTx.Signers) != 2 || !review.Preflight.Ran || review.SafeTx == nil || review.SafeTx.SafeTxHash != hash.Hex() {
		t.Fatalf("two-signature review: %s", stdout)
	}
	kinds := map[string]string{}
	for _, signer := range review.OwnerTx.Signers {
		kinds[signer.Owner] = signer.Kind
	}
	if kinds[safeOwner.address.Hex()] != "sender" || kinds[second.address.Hex()] != "eip712" {
		t.Fatalf("signers: %v", review.OwnerTx.Signers)
	}
	receipt := f.must(safeOwner, f.safe, nil, hexutil.MustDecode(review.OwnerTx.Data))
	f.requireScheduled(receipt, timelock, id, recordData)
	if got := f.safeNonce(t); got != nonce+1 {
		t.Fatalf("the Safe's nonce is %d after the schedule, want %d", got, nonce+1)
	}
}

// MS-2: STSettlement2 owned by a 2-of-3 Safe directly. The upgrade review
// takes the sender and the third owner's signature, preflights once the
// implementation exists, and the sender's execTransaction upgrades the proxy.
func TestUpgradeSettlement2ReviewThroughATwoOfThreeSafe(t *testing.T) {
	f := newUpgradeTestChain(t)
	second, third := newE2EActor("safe-owner-2"), newE2EActor("safe-owner-3")
	f.addSafeOwner(t, second.address, 1)
	f.addSafeOwner(t, third.address, 2)

	if _, code, stderr := f.review(); code != 3 || !strings.Contains(stderr, "the Safe has 3 owners at threshold 2") || !strings.Contains(stderr, "--sender") {
		t.Fatalf("a review with no sender: exit %d\n%s", code, stderr)
	}
	if _, code, stderr := f.review("sender", f.safeOwner.address.Hex()); code != 3 || !strings.Contains(stderr, "the Safe needs 2 signatures and the review has 1") {
		t.Fatalf("the sender alone: exit %d\n%s", code, stderr)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"review", "--rpc=" + f.chain.server.URL, "--settlement2=" + f.settlement.Hex(), "--safe=" + f.safe.Hex(), "--artifact=" + f.artifact,
		"--salt=" + common.Hash{}.Hex(), "--signing-request"}
	if code := runUpgradeSettlement2Command(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("signing request: exit %d\n%s", code, stderr.String())
	}
	request := decodeSafeSignaturesReview(t, stdout.String())
	if request.SafeTx == nil || request.OwnerTx != nil {
		t.Fatalf("signing request: %s", stdout.String())
	}
	hash := common.HexToHash(request.SafeTx.SafeTxHash)
	if typed := safeTypedDataHash(t, request.SafeTx.TypedData); typed != hash {
		t.Fatalf("the typed data hashes to %s, the Safe transaction to %s", typed, hash)
	}
	signature := safeSignatureFlag(third, safeOwnerSignature(t, third, hash))
	review, code, errText := f.review("sender", f.safeOwner.address.Hex(), "signature", signature)
	if code != 0 {
		t.Fatalf("two signatures: exit %d\n%s", code, errText)
	}
	f.must(f.anyone, upgradeCreate2Factory, nil, hexutil.MustDecode(review.Implementation.CreateData))
	review, code, errText = f.review("sender", f.safeOwner.address.Hex(), "signature", signature)
	if code != 0 || !review.Preflight.Ran || review.OwnerTx == nil || review.OwnerTx.From != f.safeOwner.address.Hex() {
		t.Fatalf("two signatures after the creation: exit %d %+v\n%s", code, review, errText)
	}
	f.must(f.safeOwner, f.safe, nil, hexutil.MustDecode(review.OwnerTx.Data))
	implementation := common.BytesToAddress(f.chain.wordAt(f.settlement, common.HexToHash("0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc")).Bytes())
	if implementation != common.HexToAddress(review.Implementation.Address) {
		t.Fatalf("the proxy runs %s after the upgrade, want %s", implementation, review.Implementation.Address)
	}
}

// MS-3: the 1-of-1 Safe's review is as it was: the owner's approval by
// sending is its one signature, with no typed data and no signers list; a
// sender other than the owner, an extra signature and a signing request are
// refused.
func TestUpgradeSettlement2ReviewOneOfOneSafeUnchanged(t *testing.T) {
	f := newUpgradeTestChain(t)
	var stdout, stderr bytes.Buffer
	args := []string{"review", "--rpc=" + f.chain.server.URL, "--settlement2=" + f.settlement.Hex(), "--safe=" + f.safe.Hex(), "--artifact=" + f.artifact, "--salt=" + common.Hash{}.Hex()}
	if code := runUpgradeSettlement2Command(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("review: exit %d\n%s", code, stderr.String())
	}
	for _, key := range []string{"typed_data", "signers"} {
		if strings.Contains(stdout.String(), `"`+key+`"`) {
			t.Errorf("the 1-of-1 review prints %q:\n%s", key, stdout.String())
		}
	}
	review, code, errText := f.review()
	if code != 0 || review.OwnerTx == nil || review.OwnerTx.From != f.safeOwner.address.Hex() || review.OwnerTx.Signature != hexutil.Encode(upgradeOwnerSignature(f.safeOwner.address)) ||
		review.Safe == nil || review.Safe.Threshold != 1 || !slices.Equal(review.Safe.Owners, []string{f.safeOwner.address.Hex()}) {
		t.Fatalf("1-of-1 review: exit %d %+v\n%s", code, review, errText)
	}
	other := newE2EActor("safe-owner-2")
	for _, c := range []struct {
		name    string
		changes []string
	}{
		{name: "a sender who is not the owner", changes: []string{"sender", other.address.Hex()}},
		{name: "another signature", changes: []string{"signature", safeSignatureFlag(other, safeOwnerSignature(t, other, common.HexToHash(review.SafeTx.SafeTxHash)))}},
		{name: "a signing request", changes: []string{"signing-request", "true"}},
	} {
		if _, code, errText := f.review(c.changes...); code != 3 {
			t.Errorf("%s: exit %d, want a refusal\n%s", c.name, code, errText)
		}
	}
	if same, code, errText := f.review("sender", f.safeOwner.address.Hex()); code != 0 || same.OwnerTx == nil || same.OwnerTx.Data != review.OwnerTx.Data || same.OwnerTx.Signature != review.OwnerTx.Signature {
		t.Fatalf("the owner named as the sender: exit %d %+v\n%s", code, same.OwnerTx, errText)
	}
}
