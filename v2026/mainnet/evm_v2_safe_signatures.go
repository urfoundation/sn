// A governance Safe with more than one owner (owner decision 2026-12-09:
// build the multi-signer path; the mainnet Safe stays 1-of-1 for now). A
// 1-of-1 Safe's review is unchanged: its owner approves by sending
// execTransaction. With more owners, the Safe checks exactly its threshold of
// signatures, sorted by owner:
//   - the owner who sends execTransaction, named by --sender, approves by
//     sending it, as the 1-of-1 owner does (v 1, r the owner);
//   - every other signature is an owner's EIP-712 signature of the Safe
//     transaction hash, made on that owner's own device and given to review as
//     --signature OWNER:0xSIGNATURE (v 27 or 28).
//
// --signing-request prints the Safe transaction and its EIP-712 typed data,
// which an owner's wallet hashes to the Safe's own transaction hash, with no
// owner transaction. Review verifies each signature against that hash and the
// Safe's owners, refuses fewer or more than the threshold, and only then
// builds the sender's execTransaction and preflights it. It neither signs nor
// sends.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// The signing input of a review: the sender, the other owners' signatures,
// and whether review prints the signing request instead.
type settlement2SafeSigning struct {
	sender     common.Address
	signatures []settlement2SafeSignature
	request    bool
}

// One owner's EIP-712 signature of the Safe transaction hash: r, s and v.
type settlement2SafeSignature struct {
	owner     common.Address
	signature []byte
}

// settlement2SafeSignatureFlags is the repeatable --signature flag.
type settlement2SafeSignatureFlags struct {
	values []settlement2SafeSignature
}

func (self *settlement2SafeSignatureFlags) String() string {
	parts := []string{}
	for _, value := range self.values {
		parts = append(parts, value.owner.Hex()+":"+hexutil.Encode(value.signature))
	}
	return strings.Join(parts, ",")
}

// Set takes OWNER:0xSIGNATURE: a nonzero 0x address and 65 bytes of hex.
func (self *settlement2SafeSignatureFlags) Set(value string) error {
	owner, signature, found := strings.Cut(value, ":")
	address, ok := poolAddress(owner)
	if !found || !ok {
		return fmt.Errorf("--signature is OWNER:0xSIGNATURE with OWNER a nonzero 0x address")
	}
	raw, err := hexutil.Decode(signature)
	if err != nil || len(raw) != crypto.SignatureLength {
		return fmt.Errorf("--signature for %s is not 0x and %d bytes of hex", address.Hex(), crypto.SignatureLength)
	}
	self.values = append(self.values, settlement2SafeSignature{owner: address, signature: raw})
	return nil
}

// settlement2SafeSigningFlags defines a review's flags for a Safe with more
// than one owner. The function it returns completes the governance once the
// flags are parsed, and reports false for a malformed sender, or for
// --signing-request with --sender or --signature.
func settlement2SafeSigningFlags(flags *flag.FlagSet) func(set map[string]bool, governance *settlement2Governance) bool {
	var sender string
	var request bool
	signatures := &settlement2SafeSignatureFlags{}
	flags.StringVar(&sender, "sender", "", "a Safe with more than one owner: the owner who sends execTransaction, whose sending is one of the threshold's signatures (a 1-of-1 Safe's sender is its owner)")
	flags.Var(signatures, "signature", "a Safe with more than one owner, repeatable: another owner's EIP-712 signature of the Safe transaction hash, OWNER:0x and 65 bytes of hex with v 27 or 28")
	flags.BoolVar(&request, "signing-request", false, "a Safe with more than one owner: print the Safe transaction and its EIP-712 typed data for the other owners to sign, with no owner transaction")
	return func(set map[string]bool, governance *settlement2Governance) bool {
		if set["sender"] {
			address, ok := poolAddress(sender)
			if !ok {
				return false
			}
			governance.signing.sender = address
		}
		governance.signing.signatures, governance.signing.request = signatures.values, request
		return !request || !set["sender"] && len(signatures.values) == 0
	}
}

// The EIP-712 typed data of a Safe 1.4.1 transaction, as eth_signTypedData_v4
// and hardware wallets take it.
type settlement2SafeTypedData struct {
	Types       map[string][]settlement2SafeTypedField `json:"types"`
	PrimaryType string                                 `json:"primaryType"`
	Domain      settlement2SafeTypedDomain             `json:"domain"`
	Message     settlement2SafeTypedMessage            `json:"message"`
}

type settlement2SafeTypedField struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type settlement2SafeTypedDomain struct {
	ChainId           uint64 `json:"chainId"`
	VerifyingContract string `json:"verifyingContract"`
}

type settlement2SafeTypedMessage struct {
	To             string `json:"to"`
	Value          string `json:"value"`
	Data           string `json:"data"`
	Operation      string `json:"operation"`
	SafeTxGas      string `json:"safeTxGas"`
	BaseGas        string `json:"baseGas"`
	GasPrice       string `json:"gasPrice"`
	GasToken       string `json:"gasToken"`
	RefundReceiver string `json:"refundReceiver"`
	Nonce          string `json:"nonce"`
}

// settlement2SafeTypedDataOf is the typed data whose EIP-712 hash is
// safeTransactionHash's: the same domain and SafeTx types.
func settlement2SafeTypedDataOf(chainId uint64, safe common.Address, tx safeTransaction) *settlement2SafeTypedData {
	return &settlement2SafeTypedData{
		Types: map[string][]settlement2SafeTypedField{
			"EIP712Domain": {{Name: "chainId", Type: "uint256"}, {Name: "verifyingContract", Type: "address"}},
			"SafeTx": {
				{Name: "to", Type: "address"}, {Name: "value", Type: "uint256"}, {Name: "data", Type: "bytes"}, {Name: "operation", Type: "uint8"},
				{Name: "safeTxGas", Type: "uint256"}, {Name: "baseGas", Type: "uint256"}, {Name: "gasPrice", Type: "uint256"},
				{Name: "gasToken", Type: "address"}, {Name: "refundReceiver", Type: "address"}, {Name: "nonce", Type: "uint256"},
			},
		},
		PrimaryType: "SafeTx",
		Domain:      settlement2SafeTypedDomain{ChainId: chainId, VerifyingContract: safe.Hex()},
		Message: settlement2SafeTypedMessage{
			To: tx.To.Hex(), Value: tx.Value.String(), Data: hexutil.Encode(tx.Data), Operation: fmt.Sprint(tx.Operation),
			SafeTxGas: tx.SafeTxGas.String(), BaseGas: tx.BaseGas.String(), GasPrice: tx.GasPrice.String(),
			GasToken: tx.GasToken.Hex(), RefundReceiver: tx.RefundReceiver.Hex(), Nonce: tx.Nonce.String(),
		},
	}
}

// One of the signatures the Safe checks, in the review's output: its owner,
// and "sender" for the approval by sending or "eip712" for a signature.
type settlement2SafeSigner struct {
	Owner string `json:"owner"`
	Kind  string `json:"kind"`
}

// settlement2SafeSignatureOwner recovers the owner of an EIP-712 signature of
// hash. It takes v 27 or 28 and the low s that Ethereum wallets give; v 0 and
// 1 are refused, since the Safe reads them as a contract signature and an
// approved hash.
func settlement2SafeSignatureOwner(hash common.Hash, signature []byte) (common.Address, error) {
	if len(signature) != crypto.SignatureLength {
		return common.Address{}, fmt.Errorf("it is %d bytes, not %d", len(signature), crypto.SignatureLength)
	}
	v := signature[crypto.RecoveryIDOffset]
	if v != 27 && v != 28 {
		return common.Address{}, fmt.Errorf("its v is %d, not 27 or 28", v)
	}
	r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:64])
	if !crypto.ValidateSignatureValues(v-27, r, s, true) {
		return common.Address{}, fmt.Errorf("its r and s are not a valid low-s signature")
	}
	recoverable := bytes.Clone(signature)
	recoverable[crypto.RecoveryIDOffset] = v - 27
	key, err := crypto.SigToPub(hash.Bytes(), recoverable)
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*key), nil
}

// settlement2SafeStep is the governance Safe's part of a review: the Safe,
// its transaction, and the sender's execTransaction of it, which a signing
// request leaves nil.
type settlement2SafeStep struct {
	safe    settlement2UpgradeSafe
	safeTx  settlement2UpgradeSafeTx
	ownerTx *settlement2UpgradeOwnerTx
	sender  common.Address
	exec    []byte
	// one owner at threshold one, reviewed exactly as before
	single bool
}

// reviewSettlement2SafeStep reads the governance Safe and builds its call of
// data on `to` at the Safe's nonce. A 1-of-1 Safe's owner sends it with its
// approval, as buildOwnerSafeCall always built it; that Safe takes no other
// signature and no signing request, and a --sender must be its owner. A Safe
// with more owners gets the typed data, and, unless review prints the signing
// request, the sender's execTransaction signed by exactly its threshold: the
// sender's approval and each other owner's verified EIP-712 signature, in
// owner order. Anything else refuses before an owner transaction exists.
func reviewSettlement2SafeStep(ctx context.Context, chain *upgradeChain, governance settlement2Governance, to common.Address, data []byte, function string, args map[string]string) (settlement2SafeStep, error) {
	var step settlement2SafeStep
	safe, owners, threshold, nonce, err := readUpgradeSafe(ctx, chain, governance.safe)
	if err != nil {
		return step, err
	}
	step.safe = safe
	signing := governance.signing
	if len(owners) == 1 {
		switch {
		case signing.request:
			return step, upgradeRefusal("the Safe has one owner at threshold one, who approves by sending execTransaction: it has no signing request")
		case len(signing.signatures) != 0:
			return step, upgradeRefusal("the Safe has one owner at threshold one, whose approval by sending is its one signature: it takes no --signature")
		case signing.sender != (common.Address{}) && signing.sender != owners[0]:
			return step, upgradeRefusal(fmt.Sprintf("--sender %s is not the Safe's one owner %s", signing.sender.Hex(), owners[0].Hex()))
		}
		safeTx, ownerTx, exec, err := buildOwnerSafeCall(ctx, chain, governance.safe, owners[0], nonce, to, data, function, args)
		if err != nil {
			return step, err
		}
		step.safeTx, step.ownerTx, step.sender, step.exec, step.single = safeTx, &ownerTx, owners[0], exec, true
		return step, nil
	}

	tx, hash, safeTx, err := buildSafeTransaction(ctx, chain, governance.safe, nonce, to, data, function, args)
	if err != nil {
		return step, err
	}
	safeTx.TypedData = settlement2SafeTypedDataOf(mainnetEvmChainId, governance.safe, tx)
	step.safeTx = safeTx
	if signing.request {
		return step, nil
	}
	if signing.sender == (common.Address{}) {
		return step, upgradeRefusal(fmt.Sprintf("the Safe has %d owners at threshold %d: name the owner who sends execTransaction with --sender, or print the Safe transaction for the other owners to sign with --signing-request", len(owners), threshold))
	}
	if !slices.Contains(owners, signing.sender) {
		return step, upgradeRefusal(fmt.Sprintf("--sender %s is not an owner of the Safe", signing.sender.Hex()))
	}
	signed := map[common.Address][]byte{signing.sender: upgradeOwnerSignature(signing.sender)}
	for _, given := range signing.signatures {
		switch {
		case given.owner == signing.sender:
			return step, upgradeRefusal(fmt.Sprintf("--signature names the sender %s: the sender approves by sending execTransaction", given.owner.Hex()))
		case !slices.Contains(owners, given.owner):
			return step, upgradeRefusal(fmt.Sprintf("--signature names %s, which is not an owner of the Safe", given.owner.Hex()))
		case signed[given.owner] != nil:
			return step, upgradeRefusal(fmt.Sprintf("--signature names %s twice", given.owner.Hex()))
		}
		recovered, err := settlement2SafeSignatureOwner(hash, given.signature)
		if err != nil {
			return step, upgradeRefusal(fmt.Sprintf("the signature for %s: %v", given.owner.Hex(), err))
		}
		if recovered != given.owner {
			return step, upgradeRefusal(fmt.Sprintf("the signature for %s recovers to %s from the Safe transaction hash %s: it is not that owner's signature of this transaction", given.owner.Hex(), recovered.Hex(), hash.Hex()))
		}
		signed[given.owner] = bytes.Clone(given.signature)
	}
	if count := uint64(len(signed)); count < threshold {
		return step, upgradeRefusal(fmt.Sprintf("the Safe needs %d signatures and the review has %d, the sender's approval by sending and %d --signature: each other owner signs the Safe transaction hash %s as EIP-712 typed data (--signing-request prints it), and review takes the signature as --signature OWNER:0xSIGNATURE", threshold, count, count-1, hash.Hex()))
	} else if count > threshold {
		return step, upgradeRefusal(fmt.Sprintf("the Safe checks exactly its threshold of %d signatures, and the review has %d: give %d --signature besides the sender", threshold, count, threshold-1))
	}

	// The Safe checks the signatures in strictly ascending owner order.
	ordered := make([]common.Address, 0, len(signed))
	for owner := range signed {
		ordered = append(ordered, owner)
	}
	slices.SortFunc(ordered, func(a, b common.Address) int { return bytes.Compare(a.Bytes(), b.Bytes()) })
	signatures := []byte{}
	signers := []settlement2SafeSigner{}
	for _, owner := range ordered {
		signatures = append(signatures, signed[owner]...)
		kind := "eip712"
		if owner == signing.sender {
			kind = "sender"
		}
		signers = append(signers, settlement2SafeSigner{Owner: owner.Hex(), Kind: kind})
	}
	exec, err := upgradeSafeAbi.Pack("execTransaction", tx.To, tx.Value, tx.Data, tx.Operation, tx.SafeTxGas, tx.BaseGas, tx.GasPrice, tx.GasToken, tx.RefundReceiver, signatures)
	if err != nil {
		return step, err
	}
	step.ownerTx = &settlement2UpgradeOwnerTx{
		From: signing.sender.Hex(), To: governance.safe.Hex(), ValueWei: "0", Data: hexutil.Encode(exec), DataKeccak: crypto.Keccak256Hash(exec).Hex(),
		Function: "execTransaction(address,uint256,bytes,uint8,uint256,uint256,uint256,address,address,bytes)", Signature: hexutil.Encode(signatures), Signers: signers,
	}
	step.sender, step.exec = signing.sender, exec
	return step, nil
}

// preflight runs the step's execTransaction from its sender at the head; a
// signing request has none to run.
func (self settlement2SafeStep) preflight(ctx context.Context, chain *upgradeChain, safe common.Address) (settlement2UpgradePreflight, error) {
	if self.ownerTx == nil {
		return settlement2UpgradePreflight{Result: "not run: a signing request. Each other owner signs the Safe transaction; then review again with --sender and each --signature"}, nil
	}
	if err := preflightOwnerCall(ctx, chain, self.sender, safe, self.exec); err != nil {
		return settlement2UpgradePreflight{}, err
	}
	if self.single {
		return settlement2UpgradePreflight{Ran: true, Result: "execTransaction from the owner returns true at the head"}, nil
	}
	return settlement2UpgradePreflight{Ran: true, Result: "execTransaction from the sender, with the threshold's signatures, returns true at the head"}, nil
}
