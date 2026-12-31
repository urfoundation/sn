package stabi

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// The operator top-up implementation (evm/src/STSettlement2TopUp.sol) is bound
// as its own type holding only what it adds to phase C: topUp, topUpTarget,
// OperatorTopUp and its two errors. Every other call of the proxy stays the
// STSettlement2 binding's.
func TestSettlement2TopUpBinding(t *testing.T) {
	topUp := NewSTSettlement2TopUp()
	noId, epoch := big.NewInt(1), big.NewInt(10)
	for _, test := range []struct {
		signature string
		packed    []byte
	}{
		{"topUp(uint256,uint256,uint256)", topUp.PackTopUp(noId, epoch, big.NewInt(4_000))},
		{"topUpTarget(uint256)", topUp.PackTopUpTarget(noId)},
	} {
		if !bytes.Equal(test.packed[:4], selector(test.signature)) {
			t.Errorf("%s: selector %x", test.signature, test.packed[:4])
		}
	}
	parsed, err := STSettlement2TopUpMetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Methods) != 2 || len(parsed.Events) != 1 || len(parsed.Errors) != 2 {
		t.Fatalf("the top-up binding holds %d methods, %d events and %d errors", len(parsed.Methods), len(parsed.Events), len(parsed.Errors))
	}
	hotkey, signer := [32]byte{0xde}, common.HexToAddress("0x00000000000000000000000000000000000000d5")
	answer, err := parsed.Methods["topUpTarget"].Outputs.Pack(big.NewInt(11), hotkey, signer)
	if err != nil {
		t.Fatal(err)
	}
	target, err := topUp.UnpackTopUpTarget(answer)
	if err != nil || target.Epoch.Cmp(big.NewInt(11)) != 0 || target.Hotkey != hotkey || target.Signer != signer {
		t.Fatalf("UnpackTopUpTarget = %+v, %v", target, err)
	}
	event := parsed.Events["OperatorTopUp"]
	if event.ID != crypto.Keccak256Hash([]byte("OperatorTopUp(uint256,uint256,bytes32,uint256,address)")) {
		t.Fatalf("OperatorTopUp's id is %s", event.ID.Hex())
	}
	data, err := event.Inputs.NonIndexed().Pack(big.NewInt(4_391), signer)
	if err != nil {
		t.Fatal(err)
	}
	log := &types.Log{Topics: []common.Hash{event.ID, common.BigToHash(noId), common.BigToHash(epoch), hotkey}, Data: data}
	decoded, err := topUp.UnpackOperatorTopUpEvent(log)
	if err != nil || decoded.NoId.Cmp(noId) != 0 || decoded.Epoch.Cmp(epoch) != 0 || decoded.Hotkey != hotkey || decoded.Amount.Cmp(big.NewInt(4_391)) != 0 || decoded.Signer != signer {
		t.Fatalf("UnpackOperatorTopUpEvent = %+v, %v", decoded, err)
	}
	// SurplusAssigned, vault2's event of the same call, is not an OperatorTopUp.
	vault, err := STSettlementVault2MetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	log.Topics[0] = vault.Events["SurplusAssigned"].ID
	if _, err := topUp.UnpackOperatorTopUpEvent(log); err == nil {
		t.Fatal("a SurplusAssigned log unpacked as an OperatorTopUp")
	}
	for name, signature := range map[string]string{
		"TopUpBelowMinimum":       "TopUpBelowMinimum(uint256,uint256)",
		"TopUpAccountingMismatch": "TopUpAccountingMismatch()",
	} {
		id := parsed.Errors[name].ID
		if !bytes.Equal(id[:4], selector(signature)) {
			t.Errorf("%s: id %x", signature, id[:4])
		}
	}
	// The proxy's own binding keeps the capture the flag surface only.
	settlement, err := STSettlement2MetaData.ParseABI()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := settlement.Methods["topUp"]; ok {
		t.Fatal("the STSettlement2 binding gained topUp")
	}
}
