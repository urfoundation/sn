package crv4

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	gsrpc "github.com/centrifuge/go-substrate-rpc-client/v4"
	gsrpcgeth "github.com/centrifuge/go-substrate-rpc-client/v4/gethrpc"
	"github.com/centrifuge/go-substrate-rpc-client/v4/registry"
	"github.com/centrifuge/go-substrate-rpc-client/v4/registry/parser"
	gsrpcrpc "github.com/centrifuge/go-substrate-rpc-client/v4/rpc"
	gsrpcauthor "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/author"
	gsrpcbeefy "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/beefy"
	gsrpcchain "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/chain"
	gsrpcmmr "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/mmr"
	gsrpcoffchain "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/offchain"
	gsrpcstate "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/state"
	gsrpcsystem "github.com/centrifuge/go-substrate-rpc-client/v4/rpc/system"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic/extensions"
	"golang.org/x/crypto/blake2b"
)

// Pallet / call names pinned against subtensor v3.4.9-424 (identical on
// main@14bc6f9), pallets/subtensor/src/macros/dispatches.rs:
//
//	call_index(113) commit_timelocked_weights(netuid: NetUid(u16),
//	    commit: BoundedVec<u8, 5000>, reveal_round: u64, commit_reveal_version: u16)
//	call_index(118) commit_timelocked_mechanism_weights(netuid, mecid: MechId(u8),
//	    commit, reveal_round, commit_reveal_version)
//
// The legacy commit_crv3_weights (call_index 99) is commented out of the
// runtime and no longer exists.
const (
	PalletName               = "SubtensorModule"
	CallCommitTimelocked     = "commit_timelocked_weights"
	CallCommitTimelockedMech = "commit_timelocked_mechanism_weights"

	// CommitRevealVersion4 is the current CommitRevealWeightsVersion the
	// chain requires (DefaultCommitRevealWeightsVersion = 4,
	// pallets/subtensor/src/lib.rs). do_commit_timelocked_weights rejects
	// commits whose commit_reveal_version does not equal the on-chain value,
	// so prefer reading it live via Chain.CommitRevealVersion.
	CommitRevealVersion4 uint16 = 4
)

// subtensorSignedExtensions registers payload mutators for subtensor's
// custom TxExtension entries so gsrpc's metadata-driven extrinsic
// construction accepts them (runtime/src/lib.rs TxExtension on v3.4.9-424).
// All of them encode zero bytes on the wire except
// ChargeTransactionPaymentWrapper, which wraps the standard
// ChargeTransactionPayment (compact tip). gsrpc resolves the extension name
// from the last path segment of the extension type. Runtime500 inserts
// CheckPqBinding before CheckMetadataHash: a runtime that lists it can sign
// nothing until it has a mutator, and a runtime that does not never calls it.
func init() {
	fns := extrinsic.PayloadMutatorFns
	fns[extensions.SignedExtensionName("ChargeTransactionPaymentWrapper")] =
		fns[extensions.ChargeTransactionPaymentSignedExtension]
	for _, name := range []string{
		"SudoTransactionExtension",                                                                                        // runtime/src/sudo_wrapper.rs: PhantomData
		"CheckShieldedTxValidity",                                                                                         // pallets/shield/src/extension.rs: PhantomData
		"SubtensorTransactionExtension" /* pallets/subtensor/src/extensions/subtensor.rs: PhantomData */, "DrandPriority", // pallets/drand/src/drand_priority.rs: PhantomData
		"CheckPqBinding", // pallets/pq-keys/src/extension.rs: PhantomData, Implicit = ()
	} {
		fns[extensions.SignedExtensionName(name)] = func(payload *extrinsic.Payload) {}
	}
}

// Chain is a subtensor substrate connection with the metadata and chain
// constants needed for CRv4 commits.
type Chain struct {
	API         *gsrpc.SubstrateAPI
	Meta        *types.Metadata
	GenesisHash types.Hash
	Runtime     *types.RuntimeVersion

	// Shared by read-only copies. Every lookup still checks the requested block's
	// complete version and :code hash before consulting authenticated bytes.
	runtimeArtifacts *runtimeMetadataArtifactCache
	// Set before sharing the connection, and shared by block-local read views.
	provisionalRuntime *provisionalRuntimeCompatibility
	// Explicit mainnet successor admission for approved exact anchors. Set
	// before sharing the connection; it never coexists with provisional policy.
	runtimeSuccession *runtimeSuccessionPolicy
	// A bound view owns its authenticated capability independently of cache
	// residency. It is replaced only while the caller exclusively owns the view.
	runtimeCompatibilityProof *runtimeCompatibilityProof
	// Exact block authentication remains attached to a private bound view,
	// independently of metadata-cache residency and provisional admission.
	runtimeArtifactProof   *runtimeArtifactProof
	validatorProducerProof *runtimeArtifactProof
	// Shared by nested read-only observations; never used around submission.
	runtimeObservationRead runtimeObservationReadHooks
}

// contextSubstrateClient adapts GSRPC's context-aware transport to the
// package-level Client interface, which additionally requires a stable URL.
type contextSubstrateClient struct {
	*gsrpcgeth.Client
	url           string
	readLifecycle substrateRPCReadLifecycle
	readRetry     substrateRpcReadRetryHooks
	closeReadHttp func()
}

// URL identifies the endpoint without exposing transport internals.
func (self *contextSubstrateClient) URL() string {
	return self.url
}

// FinalizedExtrinsic is the canonical receipt for a native Substrate write.
// A submission hash alone is intentionally not treated as success anywhere in
// the release-1.0 code: the containing block and its finalized hash are part of
// every durable intent/artifact.
type FinalizedExtrinsic struct {
	ExtrinsicHash types.Hash
	BlockHash     types.Hash
	BlockNumber   uint64
}

// Carries a canonical finalized dispatch failure separately from transport,
// metadata, and event-decoding errors. Recovery code may retry a failed intent
// under a newly approved plan, but must never treat an unknown error as proof
// that the prior transaction had no effect.
type FinalizedDispatchError struct {
	ExtrinsicHash types.Hash
	BlockHash     types.Hash
	Detail        string
}

// Render the exact extrinsic identity and decoded runtime detail.
func (self *FinalizedDispatchError) Error() string {
	if self == nil {
		return "crv4: finalized dispatch failed"
	}
	return fmt.Sprintf("crv4: extrinsic %s dispatch failed: %s", self.ExtrinsicHash.Hex(), self.Detail)
}

// extrinsicIndex returns the index of hash in the exact block body. Substrate
// extrinsic hashes are Blake2b-256 over the SCALE bytes, not the block's JSON
// string or an Ethereum-style Keccak hash.
func extrinsicIndex(encoded []string, hash types.Hash) (uint32, bool, error) {
	for index, value := range encoded {
		raw, err := codec.HexDecodeString(value)
		if err != nil {
			return 0, false, fmt.Errorf("crv4: decode block extrinsic %d: %w", index, err)
		}
		digest := blake2b.Sum256(raw)
		if types.Hash(digest) == hash {
			return uint32(index), true, nil
		}
	}
	return 0, false, nil
}

// Proves canonical inclusion and dispatch success while allowing the caller to
// cancel both reads. A finalized block is insufficient because Substrate also
// finalizes dispatch failures. Event storage uses metadata bound to the exact
// reviewed runtime artifact present at this block.
func (self *Chain) VerifyFinalizedExtrinsicContext(ctx context.Context, blockHash, extrinsicHash types.Hash) error {
	_, err := self.verifyFinalizedExtrinsicContext(ctx, blockHash, extrinsicHash)
	return err
}

// Reuses one admitted body and event decode for callers that must authenticate
// additional operation events at the same exact extrinsic index.
type verifiedNativeReceipt struct {
	number uint64
	index  uint32
	events []*parser.Event
}

// Private receipt evidence is returned only after complete body authentication
// and dispatch success. Missing storage remains unknown, never a failed call.
func (self *Chain) verifyFinalizedExtrinsicContext(ctx context.Context, blockHash, extrinsicHash types.Hash) (*verifiedNativeReceipt, error) {
	if ctx == nil || self == nil || self.API == nil || self.API.Client == nil || self.Meta == nil {
		return nil, errors.New("crv4: finalized extrinsic metadata context is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	signedBlock, err := self.receiptBlockAt(ctx, blockHash)
	if err != nil {
		return nil, fmt.Errorf("crv4: finalized block %s: %w", blockHash.Hex(), err)
	}
	index, found, err := extrinsicIndex(signedBlock.extrinsics, extrinsicHash)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("crv4: extrinsic %s absent from finalized block %s", extrinsicHash.Hex(), blockHash.Hex())
	}
	eventsKey, err := types.CreateStorageKey(self.Meta, "System", "Events")
	if err != nil {
		return nil, fmt.Errorf("crv4: construct finalized events key: %w", err)
	}
	var encodedEvents *string
	if err := self.API.Client.CallContext(ctx, &encodedEvents, "state_getStorage", eventsKey.Hex(), blockHash.Hex()); err != nil {
		return nil, fmt.Errorf("crv4: read finalized events at %s: %w", blockHash.Hex(), err)
	}
	if encodedEvents == nil || *encodedEvents == "" || *encodedEvents == "0x" {
		return nil, &ReceiptEvidenceUnavailableError{BlockHash: blockHash, Field: "System.Events"}
	}
	if len(*encodedEvents) > 2+2*finalizedExtrinsicEventsBytes {
		return nil, errors.New("crv4: finalized events storage exceeds the finite block bound")
	}
	eventsBytes, err := codec.HexDecodeString(*encodedEvents)
	if err != nil {
		return nil, fmt.Errorf("crv4: decode finalized events storage at %s: %w", blockHash.Hex(), err)
	}
	eventsRaw := types.NewStorageDataRaw(eventsBytes)
	eventRegistry, err := registry.NewFactory().CreateEventRegistry(self.Meta)
	if err != nil {
		return nil, fmt.Errorf("crv4: construct finalized event registry: %w", err)
	}
	records, err := parser.NewEventParser().ParseEvents(eventRegistry, &eventsRaw)
	if err != nil {
		return nil, fmt.Errorf("crv4: decode finalized events at %s with bound metadata: %w", blockHash.Hex(), err)
	}
	success := false
	for _, event := range records {
		if event == nil || event.Phase == nil || !event.Phase.IsApplyExtrinsic || event.Phase.AsApplyExtrinsic != index {
			continue
		}
		switch event.Name {
		case "System.ExtrinsicFailed", "ExtrinsicFailed":
			return nil, &FinalizedDispatchError{ExtrinsicHash: extrinsicHash, BlockHash: blockHash, Detail: formatDecodedEventFields(self.Meta, event.Fields)}
		case "System.ExtrinsicSuccess", "ExtrinsicSuccess":
			success = true
		}
	}
	if !success {
		return nil, fmt.Errorf("crv4: extrinsic %s has no System.ExtrinsicSuccess event", extrinsicHash.Hex())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &verifiedNativeReceipt{number: signedBlock.number, index: index, events: records}, nil
}

// Preserves the contextless API for callers outside cancellable release
// workflows.
func (self *Chain) VerifyFinalizedExtrinsic(blockHash, extrinsicHash types.Hash) error {
	return self.VerifyFinalizedExtrinsicContext(context.Background(), blockHash, extrinsicHash)
}

// Preserve structured dispatch detail and resolve a pallet error through the
// exact finalized runtime metadata. Unknown or malformed variants retain the
// raw numeric fields so diagnostics never hide the only available evidence.
func formatDecodedEventFields(meta *types.Metadata, fields registry.DecodedFields) string {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return fmt.Sprintf("event fields unavailable: %v", err)
	}
	raw := string(encoded)
	errorID, ok := decodedModuleErrorID(fields)
	if !ok || meta == nil {
		return raw
	}
	errorRegistry, err := registry.NewFactory().CreateErrorRegistry(meta)
	if err != nil {
		return raw
	}
	decoder := errorRegistry[errorID]
	if decoder == nil || decoder.Name == "" {
		return raw
	}
	return fmt.Sprintf("%s (module_index=%d error=%v): %s", decoder.Name, errorID.ModuleIndex, errorID.ErrorIndex, raw)
}

// Locate only the canonical nested sp_runtime::ModuleError shape. Generic
// fields named index/error elsewhere in an event must not be misclassified as
// a dispatch module error.
func decodedModuleErrorID(fields registry.DecodedFields) (registry.ErrorID, bool) {
	return decodedModuleErrorIDWithin(fields, false)
}

// Walk nested decoded fields while remembering whether the canonical module
// error wrapper has been entered.
func decodedModuleErrorIDWithin(fields registry.DecodedFields, withinModuleError bool) (registry.ErrorID, bool) {
	if withinModuleError {
		var (
			moduleIndex types.U8
			errorIndex  [4]types.U8
			indexOK     bool
			errorOK     bool
		)
		for _, field := range fields {
			if field == nil {
				continue
			}
			switch field.Name {
			case "index":
				moduleIndex, indexOK = decodedU8(field.Value)
			case "error":
				errorIndex, errorOK = decodedErrorIndex(field.Value)
			}
		}
		if indexOK && errorOK {
			return registry.ErrorID{ModuleIndex: moduleIndex, ErrorIndex: errorIndex}, true
		}
	}
	for _, field := range fields {
		if field == nil {
			continue
		}
		nested, ok := field.Value.(registry.DecodedFields)
		if !ok {
			if decoded, sliceOK := field.Value.([]*registry.DecodedField); sliceOK {
				nested, ok = registry.DecodedFields(decoded), true
			}
		}
		if !ok {
			continue
		}
		if errorID, found := decodedModuleErrorIDWithin(nested, withinModuleError || strings.Contains(field.Name, "ModuleError")); found {
			return errorID, true
		}
	}
	return registry.ErrorID{}, false
}

// Normalize integer representations emitted by adjacent registry decoders
// without truncating a wider value.
func decodedU8(value any) (types.U8, bool) {
	switch typed := value.(type) {
	case types.U8:
		return typed, true
	case uint8:
		return types.U8(typed), true
	case uint16:
		return types.U8(typed), typed <= 255
	case uint32:
		return types.U8(typed), typed <= 255
	case uint64:
		return types.U8(typed), typed <= 255
	case int:
		return types.U8(typed), typed >= 0 && typed <= 255
	default:
		return 0, false
	}
}

// Normalize the runtime's fixed four-byte module error payload exactly.
func decodedErrorIndex(value any) ([4]types.U8, bool) {
	var result [4]types.U8
	switch typed := value.(type) {
	case [4]types.U8:
		return typed, true
	case [4]uint8:
		for index, element := range typed {
			result[index] = types.U8(element)
		}
		return result, true
	case []types.U8:
		if len(typed) != len(result) {
			return result, false
		}
		copy(result[:], typed)
		return result, true
	case []uint8:
		if len(typed) != len(result) {
			return result, false
		}
		for index, element := range typed {
			result[index] = types.U8(element)
		}
		return result, true
	case []any:
		if len(typed) != len(result) {
			return result, false
		}
		for index, element := range typed {
			decoded, ok := decodedU8(element)
			if !ok {
				return [4]types.U8{}, false
			}
			result[index] = decoded
		}
		return result, true
	default:
		return result, false
	}
}

// LocateFinalizedExtrinsic searches canonical finalized block bodies beginning
// at fromBlock without interpreting runtime events. Historical release callers
// use the returned block to authenticate and bind its exact metadata before
// proving dispatch success or failure.
func (c *Chain) LocateFinalizedExtrinsic(ctx context.Context, extrinsicHash types.Hash, fromBlock uint64) (*FinalizedExtrinsic, bool, error) {
	scan, err := c.ScanFinalizedExtrinsic(ctx, extrinsicHash, fromBlock)
	if err != nil {
		return nil, false, err
	}
	receipt := scan.Receipt()
	return receipt, receipt != nil, nil
}

// The absence boundary is returned alongside a found receipt so nonce, epoch
// and mortality reads cannot silently move beyond the fully searched prefix.
func (self *Chain) ScanFinalizedExtrinsic(ctx context.Context, extrinsicHash types.Hash, fromBlock uint64) (*FinalizedExtrinsicScan, error) {
	return self.scanFinalizedExtrinsicRange(ctx, extrinsicHash, FinalizedExtrinsicScanRange{First: fromBlock})
}

// Scans at most one bounded chunk of complete canonical bodies. A caller may
// persist the returned absence boundary only with its original signed attempt;
// the supplied start does not establish coverage of any preceding block.
func (self *Chain) ScanFinalizedExtrinsicRange(ctx context.Context, extrinsicHash types.Hash, requested FinalizedExtrinsicScanRange) (*FinalizedExtrinsicScan, error) {
	if requested.MaximumBlocks == 0 || requested.MaximumBlocks > ReceiptScanChunkBlockLimit || requested.First == 0 && requested.PreviousHash != (types.Hash{}) {
		return nil, errors.New("crv4: receipt scan chunk bounds are invalid")
	}
	return self.scanFinalizedExtrinsicRange(ctx, extrinsicHash, requested)
}

// Bounded recovery retains only the completed body prefix on interruption.
// The accompanying error still governs outcome; unbounded compatibility calls
// preserve their original all-or-nothing error result.
func (self *Chain) scanFinalizedExtrinsicRange(ctx context.Context, extrinsicHash types.Hash, requested FinalizedExtrinsicScanRange) (result *FinalizedExtrinsicScan, resultErr error) {
	if ctx == nil || self == nil || self.API == nil || self.API.Client == nil {
		return nil, errors.New("crv4: finalized extrinsic search context is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var finalizedHashHex string
	if err := self.API.Client.CallContext(ctx, &finalizedHashHex, "chain_getFinalizedHead"); err != nil {
		return nil, err
	}
	if finalizedHashHex == "" {
		return nil, &ReceiptEvidenceUnavailableError{Field: "finalized head"}
	}
	finalizedHash, err := receiptHash(finalizedHashHex)
	if err != nil {
		return nil, err
	}
	_, finalizedNumber, err := self.receiptHeaderAt(ctx, finalizedHash)
	if err != nil {
		return nil, err
	}
	var canonicalFinalizedHex string
	if err := self.API.Client.CallContext(ctx, &canonicalFinalizedHex, "chain_getBlockHash", finalizedNumber); err != nil {
		return nil, err
	}
	if canonicalFinalizedHex == "" {
		return nil, &ReceiptEvidenceUnavailableError{BlockHash: finalizedHash, Field: "canonical finalized hash"}
	}
	canonicalFinalized, err := receiptHash(canonicalFinalizedHex)
	if err != nil || canonicalFinalized != finalizedHash {
		return nil, errors.New("crv4: finalized receipt head is not canonical at its authenticated height")
	}
	fromBlock := requested.First
	scan := &FinalizedExtrinsicScan{from: fromBlock, previousHash: requested.PreviousHash, extrinsicHash: extrinsicHash, finalizedHash: finalizedHash, finalizedAt: finalizedNumber}
	defer func() {
		if requested.MaximumBlocks != 0 && receiptScanUnavailable(resultErr) && scan.absent {
			result = scan
		}
	}()
	if fromBlock > finalizedNumber {
		return scan, nil
	}
	previousHash := requested.PreviousHash
	if previousHash != (types.Hash{}) {
		_, previousNumber, err := self.receiptHeaderAt(ctx, previousHash)
		if err != nil {
			return nil, fmt.Errorf("crv4: receipt scan previous header: %w", err)
		}
		if previousNumber+1 != fromBlock {
			return nil, errors.New("crv4: receipt scan previous header has another height")
		}
		var previousCanonical string
		if err := self.API.Client.CallContext(ctx, &previousCanonical, "chain_getBlockHash", previousNumber); err != nil {
			return nil, fmt.Errorf("crv4: receipt scan previous canonical hash: %w", err)
		}
		if previousCanonical == "" {
			return nil, &ReceiptEvidenceUnavailableError{BlockHash: previousHash, Field: "previous canonical receipt hash"}
		}
		canonical, err := receiptHash(previousCanonical)
		if err != nil || canonical != previousHash {
			return nil, errors.New("crv4: receipt scan previous header is no longer canonical")
		}
	}
	through := finalizedNumber
	if requested.MaximumBlocks != 0 && through-fromBlock+1 > requested.MaximumBlocks {
		through = fromBlock + requested.MaximumBlocks - 1
	}
	for number := fromBlock; ; number++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var blockHashHex string
		if err := self.API.Client.CallContext(ctx, &blockHashHex, "chain_getBlockHash", number); err != nil {
			return nil, fmt.Errorf("crv4: block hash %d: %w", number, err)
		}
		if blockHashHex == "" {
			return nil, &ReceiptEvidenceUnavailableError{Field: fmt.Sprintf("canonical block hash at %d", number)}
		}
		blockHash, err := receiptHash(blockHashHex)
		if err != nil {
			return nil, fmt.Errorf("crv4: decode block hash %d: %w", number, err)
		}
		if number == finalizedNumber && blockHash != finalizedHash {
			return nil, errors.New("crv4: receipt scan finalized hash changed")
		}
		signedBlock, err := self.receiptBlockAt(ctx, blockHash)
		if err != nil {
			return nil, fmt.Errorf("crv4: block %d: %w", number, err)
		}
		parent, _ := receiptHash(signedBlock.header.ParentHash)
		if signedBlock.number != number || previousHash != (types.Hash{}) && parent != previousHash {
			return nil, fmt.Errorf("crv4: receipt block %d height or parent differs from the canonical scan", number)
		}
		_, found, err := extrinsicIndex(signedBlock.extrinsics, extrinsicHash)
		if err != nil {
			return nil, err
		}
		if found {
			scan.absent = false
			scan.receipt = &FinalizedExtrinsic{ExtrinsicHash: extrinsicHash, BlockHash: blockHash, BlockNumber: number}
			return scan, nil
		}
		scan.through, scan.throughHash, scan.absent = number, blockHash, true
		if number == through {
			break
		}
		previousHash = blockHash
	}
	scan.absent = true
	return scan, ctx.Err()
}

// FindFinalizedExtrinsic is the crash-recovery primitive for a previously
// signed extrinsic in the runtime bound to c.Meta. Callers should persist
// fromBlock before broadcasting.
func (c *Chain) FindFinalizedExtrinsic(ctx context.Context, extrinsicHash types.Hash, fromBlock uint64) (*FinalizedExtrinsic, bool, error) {
	receipt, found, err := c.LocateFinalizedExtrinsic(ctx, extrinsicHash, fromBlock)
	if err != nil || !found {
		return receipt, found, err
	}
	if err := c.VerifyFinalizedExtrinsicContext(ctx, receipt.BlockHash, extrinsicHash); err != nil {
		return nil, false, err
	}
	return receipt, true, nil
}

// DialChain preserves the compatibility surface for callers which do not own
// a cancellable lifecycle. Release callers use DialChainContext instead.
func DialChain(wsURL string) (*Chain, error) {
	return DialChainContext(context.Background(), wsURL)
}

// DialChainContext connects to a Substrate endpoint and initializes every
// metadata, genesis, and runtime read through the caller's context. The GSRPC
// convenience constructor performs contextless initialization RPCs, so this
// builds the equivalent API surface after the exact context-aware reads.
func DialChainContext(ctx context.Context, wsURL string) (*Chain, error) {
	return dialChainAtContext(ctx, wsURL, nil)
}

// DialChainAtContext initializes observation at one caller-selected historical
// hash. It grants no artifact or signing authority: the caller must authenticate
// that exact block and purpose before consuming its metadata or preparing a call.
func DialChainAtContext(ctx context.Context, endpoint string, block types.Hash) (*Chain, error) {
	if block == (types.Hash{}) {
		return nil, errors.New("crv4: historical dial block is absent")
	}
	return dialChainAtContext(ctx, endpoint, &block)
}

// Initialization shares one transport owner; a historical caller never probes
// the unrelated current metadata/version merely to reopen approved old work.
func dialChainAtContext(ctx context.Context, wsURL string, block *types.Hash) (*Chain, error) {
	if ctx == nil || wsURL == "" {
		return nil, errors.New("crv4: dial context or endpoint is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := dialContextSubstrateClient(ctx, wsURL)
	if err != nil {
		return nil, fmt.Errorf("crv4: dial %s: %w", wsURL, err)
	}
	closeClient := true
	defer func() {
		if closeClient {
			client.Close()
		}
	}()

	var at []any
	if block != nil {
		at = []any{block.Hex()}
	}
	var encodedMetadata string
	if err := client.CallContext(ctx, &encodedMetadata, "state_getMetadata", at...); err != nil {
		return nil, fmt.Errorf("crv4: metadata: %w", err)
	}
	metadata, _, err := DecodeRuntimeMetadata(encodedMetadata)
	if err != nil {
		return nil, fmt.Errorf("crv4: decode metadata: %w", err)
	}
	types.SetSerDeOptions(types.SerDeOptionsFromMetadata(metadata))

	var genesisHex string
	if err := client.CallContext(ctx, &genesisHex, "chain_getBlockHash", uint64(0)); err != nil {
		return nil, fmt.Errorf("crv4: genesis hash: %w", err)
	}
	genesis, err := types.NewHashFromHexString(genesisHex)
	if err != nil {
		return nil, fmt.Errorf("crv4: decode genesis hash: %w", err)
	}

	var runtime types.RuntimeVersion
	if err := client.CallContext(ctx, &runtime, "state_getRuntimeVersion", at...); err != nil {
		return nil, fmt.Errorf("crv4: runtime version: %w", err)
	}
	api := &gsrpc.SubstrateAPI{
		Client: client,
		RPC: &gsrpcrpc.RPC{
			Author:   gsrpcauthor.NewAuthor(client),
			Beefy:    gsrpcbeefy.NewBeefy(client),
			Chain:    gsrpcchain.NewChain(client),
			MMR:      gsrpcmmr.NewMMR(client),
			Offchain: gsrpcoffchain.NewOffchain(client),
			State:    gsrpcstate.NewState(client),
			System:   gsrpcsystem.NewSystem(client),
		},
	}
	closeClient = false
	return &Chain{API: api, Meta: metadata, GenesisHash: genesis, Runtime: &runtime, runtimeArtifacts: newRuntimeMetadataArtifactCache()}, nil
}

// FinalizedHeadContext returns one canonical finalized hash through the
// caller's context instead of the GSRPC convenience method's background RPC.
func FinalizedHeadContext(ctx context.Context, chain *Chain) (types.Hash, error) {
	if ctx == nil || chain == nil || chain.API == nil || chain.API.Client == nil {
		return types.Hash{}, errors.New("crv4: finalized head context is unavailable")
	}
	var finalizedHex string
	if err := chain.API.Client.CallContext(ctx, &finalizedHex, "chain_getFinalizedHead"); err != nil {
		return types.Hash{}, fmt.Errorf("crv4: finalized head: %w", err)
	}
	finalized, err := types.NewHashFromHexString(finalizedHex)
	if err != nil {
		return types.Hash{}, fmt.Errorf("crv4: decode finalized head: %w", err)
	}
	return finalized, nil
}

// HeaderAtContext reads one caller-selected header without allowing a GSRPC
// convenience method to replace the release operation's context. This SDK
// projection does not authenticate commitment bytes; authority/evidence readers
// use ReceiptHeaderAtContext or CanonicalHeaderAtContext instead.
func (self *Chain) HeaderAtContext(ctx context.Context, blockHash types.Hash) (*types.Header, error) {
	if ctx == nil || self == nil || self.API == nil || self.API.Client == nil || blockHash == (types.Hash{}) {
		return nil, errors.New("crv4: header context is unavailable")
	}
	var header types.Header
	if err := self.API.Client.CallContext(ctx, &header, "chain_getHeader", blockHash.Hex()); err != nil {
		return nil, fmt.Errorf("crv4: header %s: %w", blockHash.Hex(), err)
	}
	return &header, nil
}

// HeaderAt preserves the historical contextless read surface. Release paths
// use HeaderAtContext with their operation context.
func (self *Chain) HeaderAt(blockHash types.Hash) (*types.Header, error) {
	return self.HeaderAtContext(context.Background(), blockHash)
}

func encodeNetuid(netuid uint16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], netuid)
	return b[:]
}

// storageRawAtContext is the exact-block equivalent of GSRPC's GetStorageRaw.
// A JSON null means the storage value is absent; any other result must be a
// canonical hex string before SCALE decoding reaches release logic.
func (self *Chain) storageRawAtContext(ctx context.Context, key types.StorageKey, blockHash types.Hash) (*types.StorageDataRaw, error) {
	if ctx == nil || self == nil || self.API == nil || self.API.Client == nil || blockHash == (types.Hash{}) {
		return nil, errors.New("crv4: storage read context is unavailable")
	}
	// GSRPC decodes through an interface, so a JSON null leaves a caller's
	// RawMessage untouched. A nullable string preserves that valid absence
	// without confusing it with malformed or missing JSON-RPC results.
	var encoded *string
	if err := self.API.Client.CallContext(ctx, &encoded, "state_getStorage", key.Hex(), blockHash.Hex()); err != nil {
		return nil, err
	}
	if encoded == nil {
		return nil, nil
	}
	decoded, err := codec.HexDecodeString(*encoded)
	if err != nil {
		return nil, err
	}
	value := types.NewStorageDataRaw(decoded)
	return &value, nil
}

// storageGetKeyContext decodes one exact-block storage value using the same
// caller context that selected the release state snapshot.
func (self *Chain) storageGetKeyContext(ctx context.Context, target any, blockHash types.Hash, key types.StorageKey, label string) (bool, error) {
	raw, err := self.storageRawAtContext(ctx, key, blockHash)
	if err != nil {
		return false, fmt.Errorf("crv4: read %s: %w", label, err)
	}
	if raw == nil || len(*raw) == 0 {
		return false, nil
	}
	if err := codec.Decode([]byte(*raw), target); err != nil {
		return false, fmt.Errorf("crv4: decode %s: %w", label, err)
	}
	return true, nil
}

// storageGetForPalletContext derives and reads one exact-block storage key.
// The pallet parameter is intentionally internal so release callers cannot
// accidentally use a latest-head convenience read after authenticating a hash.
func (self *Chain) storageGetForPalletContext(ctx context.Context, target any, blockHash types.Hash, palletName, item string, args ...[]byte) (bool, error) {
	if self == nil || self.Meta == nil {
		return false, errors.New("crv4: storage metadata is unavailable")
	}
	key, err := types.CreateStorageKey(self.Meta, palletName, item, args...)
	if err != nil {
		return false, fmt.Errorf("crv4: storage key %s.%s: %w", palletName, item, err)
	}
	return self.storageGetKeyContext(ctx, target, blockHash, key, item)
}

// storageGetContext reads one Subtensor storage value at an explicit block.
// A zero hash is rejected so release state cannot silently drift to latest.
func (self *Chain) storageGetContext(ctx context.Context, target any, blockHash types.Hash, item string, args ...[]byte) (bool, error) {
	if blockHash == (types.Hash{}) {
		return false, errors.New("crv4: storage block hash is zero")
	}
	return self.storageGetForPalletContext(ctx, target, blockHash, PalletName, item, args...)
}

// storageGet reads one storage value at blockHash (or latest when zero
// hash), returning ok=false when the key is unset (caller applies the
// on-chain default).
func (c *Chain) storageGet(target interface{}, blockHash types.Hash, item string, args ...[]byte) (bool, error) {
	if blockHash != (types.Hash{}) {
		return c.storageGetContext(context.Background(), target, blockHash, item, args...)
	}
	key, err := types.CreateStorageKey(c.Meta, PalletName, item, args...)
	if err != nil {
		return false, fmt.Errorf("crv4: storage key %s.%s: %w", PalletName, item, err)
	}
	ok, err := c.API.RPC.State.GetStorageLatest(key, target)
	if err != nil {
		return false, fmt.Errorf("crv4: read %s: %w", item, err)
	}
	return ok, nil
}

// Tempo reads SubtensorModule.Tempo(netuid).
func (c *Chain) Tempo(netuid uint16) (uint16, error) {
	var v types.U16
	if _, err := c.storageGet(&v, types.Hash{}, "Tempo", encodeNetuid(netuid)); err != nil {
		return 0, err
	}
	return uint16(v), nil
}

// RevealPeriodEpochs reads SubtensorModule.RevealPeriodEpochs(netuid), the
// commit_reveal_period hyperparameter (default 1).
func (c *Chain) RevealPeriodEpochs(netuid uint16) (uint64, error) {
	var v types.U64
	ok, err := c.storageGet(&v, types.Hash{}, "RevealPeriodEpochs", encodeNetuid(netuid))
	if err != nil {
		return 0, err
	}
	if !ok {
		return 1, nil // DefaultRevealPeriodEpochs
	}
	return uint64(v), nil
}

// RevealPeriodEpochsAt reads the reveal-period hyperparameter from the same
// caller-authenticated block as the schedule used to prepare a release commit.
func (c *Chain) RevealPeriodEpochsAt(netuid uint16, blockHash types.Hash) (uint64, error) {
	return c.RevealPeriodEpochsAtContext(context.Background(), netuid, blockHash)
}

// RevealPeriodEpochsAtContext retains the release operation context through
// the exact block storage lookup.
func (c *Chain) RevealPeriodEpochsAtContext(ctx context.Context, netuid uint16, blockHash types.Hash) (uint64, error) {
	if blockHash == (types.Hash{}) {
		return 0, errors.New("crv4: reveal-period block hash is zero")
	}
	var v types.U64
	ok, err := c.storageGetContext(ctx, &v, blockHash, "RevealPeriodEpochs", encodeNetuid(netuid))
	if err != nil {
		return 0, err
	}
	if !ok {
		return 1, nil // DefaultRevealPeriodEpochs
	}
	return uint64(v), nil
}

// CommitRevealEnabled reads SubtensorModule.CommitRevealWeightsEnabled(netuid)
// (default true).
func (c *Chain) CommitRevealEnabled(netuid uint16) (bool, error) {
	var v types.Bool
	ok, err := c.storageGet(&v, types.Hash{}, "CommitRevealWeightsEnabled", encodeNetuid(netuid))
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil // DefaultCommitRevealWeightsEnabled
	}
	return bool(v), nil
}

// CommitRevealEnabledAtContext reads the enabled flag from the same exact
// block as a pending CRv4 preparation.
func (c *Chain) CommitRevealEnabledAtContext(ctx context.Context, netuid uint16, blockHash types.Hash) (bool, error) {
	if blockHash == (types.Hash{}) {
		return false, errors.New("crv4: commit-reveal enabled block hash is zero")
	}
	var v types.Bool
	ok, err := c.storageGetContext(ctx, &v, blockHash, "CommitRevealWeightsEnabled", encodeNetuid(netuid))
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil // DefaultCommitRevealWeightsEnabled
	}
	return bool(v), nil
}

// CommitRevealVersion reads SubtensorModule.CommitRevealWeightsVersion (the
// commit_reveal_version the commit extrinsic must carry; default/current 4).
func (c *Chain) CommitRevealVersion() (uint16, error) {
	var v types.U16
	ok, err := c.storageGet(&v, types.Hash{}, "CommitRevealWeightsVersion")
	if err != nil {
		return 0, err
	}
	if !ok {
		return CommitRevealVersion4, nil
	}
	return uint16(v), nil
}

// CommitRevealVersionAtContext reads the required version at an explicit
// state root so a preparation cannot mix version and schedule heads.
func (c *Chain) CommitRevealVersionAtContext(ctx context.Context, blockHash types.Hash) (uint16, error) {
	if blockHash == (types.Hash{}) {
		return 0, errors.New("crv4: commit-reveal version block hash is zero")
	}
	var v types.U16
	ok, err := c.storageGetContext(ctx, &v, blockHash, "CommitRevealWeightsVersion")
	if err != nil {
		return 0, err
	}
	if !ok {
		return CommitRevealVersion4, nil
	}
	return uint16(v), nil
}

// MaxWeightsLimit reads SubtensorModule.MaxWeightsLimit(netuid).
func (c *Chain) MaxWeightsLimit(netuid uint16) (uint16, error) {
	var v types.U16
	ok, err := c.storageGet(&v, types.Hash{}, "MaxWeightsLimit", encodeNetuid(netuid))
	if err != nil {
		return 0, err
	}
	if !ok {
		return U16Max, nil
	}
	return uint16(v), nil
}

// MaxWeightsLimitAtContext reads the normalization ceiling at the selected
// state root and preserves caller cancellation through the raw RPC.
func (c *Chain) MaxWeightsLimitAtContext(ctx context.Context, netuid uint16, blockHash types.Hash) (uint16, error) {
	if blockHash == (types.Hash{}) {
		return 0, errors.New("crv4: max weights block hash is zero")
	}
	var v types.U16
	ok, err := c.storageGetContext(ctx, &v, blockHash, "MaxWeightsLimit", encodeNetuid(netuid))
	if err != nil {
		return 0, err
	}
	if !ok {
		return U16Max, nil
	}
	return uint16(v), nil
}

// WeightPair mirrors the SCALE tuple stored in SubtensorModule.Weights.
type WeightPair struct {
	UID   types.U16
	Value types.U16
}

// WeightsAt reads one validator UID's applied weight row at a caller-selected
// block. Release callers authenticate that block's complete runtime identity
// before allowing its metadata to drive this storage lookup.
func (c *Chain) WeightsAt(netuid, validatorUID uint16, blockHash types.Hash) ([]WeightPair, error) {
	return c.WeightsAtContext(context.Background(), netuid, validatorUID, blockHash)
}

// WeightsAtContext reads an applied row from one exact authenticated block
// without dropping the release operation's cancellation boundary.
func (c *Chain) WeightsAtContext(ctx context.Context, netuid, validatorUID uint16, blockHash types.Hash) ([]WeightPair, error) {
	if blockHash == (types.Hash{}) {
		return nil, errors.New("crv4: weights block hash is zero")
	}
	var row []WeightPair
	_, err := c.storageGetContext(ctx, &row, blockHash, "Weights", encodeNetuid(netuid), encodeNetuid(validatorUID))
	if err != nil {
		return nil, err
	}
	return row, nil
}

// LastUpdateAtContext reads SubtensorModule.LastUpdate for one UID of netuid's
// main mechanism at one exact authenticated block: the block at which that UID
// last wrote weights, by a commit or a direct set. A UID past the stored vector,
// or an absent vector, has never written and reads zero.
func (c *Chain) LastUpdateAtContext(ctx context.Context, netuid, uid uint16, blockHash types.Hash) (uint64, error) {
	if blockHash == (types.Hash{}) {
		return 0, errors.New("crv4: last update block hash is zero")
	}
	var updates []types.U64
	if _, err := c.storageGetContext(ctx, &updates, blockHash, "LastUpdate", encodeNetuid(netuid)); err != nil {
		return 0, err
	}
	if int(uid) >= len(updates) {
		return 0, nil
	}
	return uint64(updates[uid]), nil
}

// WeightsAtFinalized reads one validator UID's applied weight row at the
// canonical finalized head. It is used to distinguish a finalized CRv4 commit
// from a commit whose timelock payload has actually been revealed and applied.
func (c *Chain) WeightsAtFinalized(netuid, validatorUID uint16) ([]WeightPair, uint64, types.Hash, error) {
	return c.WeightsAtFinalizedContext(context.Background(), netuid, validatorUID)
}

// WeightsAtFinalizedContext reads the canonical finalized row using only
// context-aware RPCs. Release steering normally uses WeightsAtContext after
// it has independently authenticated the chosen hash.
func (c *Chain) WeightsAtFinalizedContext(ctx context.Context, netuid, validatorUID uint16) ([]WeightPair, uint64, types.Hash, error) {
	hash, err := FinalizedHeadContext(ctx, c)
	if err != nil {
		return nil, 0, types.Hash{}, fmt.Errorf("crv4: finalized head: %w", err)
	}
	number, _, err := c.CanonicalHeaderAtContext(ctx, hash)
	if err != nil {
		return nil, 0, types.Hash{}, fmt.Errorf("crv4: finalized header: %w", err)
	}
	row, err := c.WeightsAtContext(ctx, netuid, validatorUID, hash)
	if err != nil {
		return nil, 0, types.Hash{}, err
	}
	if err := c.CheckCanonicalBlockAtContext(ctx, hash, number); err != nil {
		return nil, 0, types.Hash{}, err
	}
	return row, number, hash, nil
}

// WeightsVersionKey reads SubtensorModule.WeightsVersionKey(netuid); the
// payload's version_key must be >= this for the weights to apply at reveal.
func (c *Chain) WeightsVersionKey(netuid uint16) (uint64, error) {
	var v types.U64
	if _, err := c.storageGet(&v, types.Hash{}, "WeightsVersionKey", encodeNetuid(netuid)); err != nil {
		return 0, err
	}
	return uint64(v), nil
}

// EpochScheduleState reads all epoch-schedule storage for netuid at one
// consistent block (mirrors the SDK's get_epoch_schedule_state: storage
// items LastEpochBlock, PendingEpochAt, SubnetEpochIndex, Tempo,
// BlocksSinceLastStep + the block number of the snapshot).
func (c *Chain) EpochScheduleState(netuid uint16) (*EpochScheduleState, error) {
	blockHash, err := c.API.RPC.Chain.GetBlockHashLatest()
	if err != nil {
		return nil, fmt.Errorf("crv4: chain head: %w", err)
	}
	return c.EpochScheduleStateAt(netuid, blockHash)
}

// EpochScheduleStateFinalized reads all scheduling inputs and the block number
// at one canonical finalized head. Production schedulers must use this method;
// a best-head transition is never allowed to trigger an irreversible commit.
func (c *Chain) EpochScheduleStateFinalized(netuid uint16) (*EpochScheduleState, types.Hash, error) {
	return c.EpochScheduleStateFinalizedContext(context.Background(), netuid)
}

// EpochScheduleStateFinalizedContext reads the finalized schedule through
// caller-cancellable exact-head, header, and storage RPCs.
func (c *Chain) EpochScheduleStateFinalizedContext(ctx context.Context, netuid uint16) (*EpochScheduleState, types.Hash, error) {
	blockHash, err := FinalizedHeadContext(ctx, c)
	if err != nil {
		return nil, types.Hash{}, fmt.Errorf("crv4: finalized head: %w", err)
	}
	state, err := c.EpochScheduleStateAtContext(ctx, netuid, blockHash)
	return state, blockHash, err
}

// EpochScheduleStateAt reads the complete schedule from one caller-authenticated
// block. Release writers use this after pinning that block's runtime identity.
func (c *Chain) EpochScheduleStateAt(netuid uint16, blockHash types.Hash) (*EpochScheduleState, error) {
	return c.EpochScheduleStateAtContext(context.Background(), netuid, blockHash)
}

// EpochScheduleStateAtContext reads every schedule input at one exact block
// while retaining the release operation's cancellation boundary.
func (c *Chain) EpochScheduleStateAtContext(ctx context.Context, netuid uint16, blockHash types.Hash) (*EpochScheduleState, error) {
	number, _, err := c.CanonicalHeaderAtContext(ctx, blockHash)
	if err != nil {
		return nil, fmt.Errorf("crv4: header: %w", err)
	}

	arg := encodeNetuid(netuid)
	var (
		lastEpochBlock, pendingEpochAt, subnetEpochIndex, blocksSince types.U64
		tempo                                                         types.U16
	)
	if _, err := c.storageGetContext(ctx, &lastEpochBlock, blockHash, "LastEpochBlock", arg); err != nil {
		return nil, err
	}
	if _, err := c.storageGetContext(ctx, &pendingEpochAt, blockHash, "PendingEpochAt", arg); err != nil {
		return nil, err
	}
	if _, err := c.storageGetContext(ctx, &subnetEpochIndex, blockHash, "SubnetEpochIndex", arg); err != nil {
		return nil, err
	}
	if _, err := c.storageGetContext(ctx, &blocksSince, blockHash, "BlocksSinceLastStep", arg); err != nil {
		return nil, err
	}
	if _, err := c.storageGetContext(ctx, &tempo, blockHash, "Tempo", arg); err != nil {
		return nil, err
	}

	if err := c.CheckCanonicalBlockAtContext(ctx, blockHash, number); err != nil {
		return nil, err
	}
	return &EpochScheduleState{
		LastEpochBlock:      uint64(lastEpochBlock),
		PendingEpochAt:      uint64(pendingEpochAt),
		SubnetEpochIndex:    uint64(subnetEpochIndex),
		Tempo:               uint16(tempo),
		BlocksSinceLastStep: uint64(blocksSince),
		CurrentBlock:        number,
	}, nil
}

// AccountNonceContext returns the next transaction index for the hotkey,
// including transactions pending in the pool, through a caller-cancellable
// system_accountNextIndex RPC.
func (c *Chain) AccountNonceContext(ctx context.Context, ss58Address string) (uint32, error) {
	if ctx == nil || c == nil || c.API == nil || c.API.Client == nil {
		return 0, errors.New("crv4: account nonce context is unavailable")
	}
	var nonce uint32
	if err := c.API.Client.CallContext(ctx, &nonce, "system_accountNextIndex", ss58Address); err != nil {
		return 0, fmt.Errorf("crv4: account nonce: %w", err)
	}
	return nonce, nil
}

// AccountNonce preserves the contextless compatibility surface for callers
// outside cancellable release workflows.
func (c *Chain) AccountNonce(ss58Address string) (uint32, error) {
	return c.AccountNonceContext(context.Background(), ss58Address)
}

// FinalizedAccountNonce returns only the nonce committed in canonical state;
// unlike system_accountNextIndex it is unaffected by an exact transaction
// already waiting in the local pool. This distinction is essential when
// deciding whether a persisted transaction can still be replayed.
func (c *Chain) FinalizedAccountNonce(publicKey [32]byte) (uint32, types.Hash, uint64, error) {
	return c.FinalizedAccountNonceContext(context.Background(), publicKey)
}

// FinalizedAccountNonceContext reads the canonical nonce, head, and header
// through the same caller context used by replay recovery.
func (c *Chain) FinalizedAccountNonceContext(ctx context.Context, publicKey [32]byte) (uint32, types.Hash, uint64, error) {
	finalized, err := FinalizedHeadContext(ctx, c)
	if err != nil {
		return 0, types.Hash{}, 0, err
	}
	number, _, err := c.CanonicalHeaderAtContext(ctx, finalized)
	if err != nil {
		return 0, types.Hash{}, 0, err
	}
	nonce, err := c.AccountNonceAtContext(ctx, publicKey, finalized)
	if err == nil {
		err = c.CheckCanonicalBlockAtContext(ctx, finalized, number)
	}
	if err != nil {
		return 0, types.Hash{}, 0, err
	}
	return nonce, finalized, number, nil
}

// AccountNonceAt reads the canonical account nonce from a caller-selected
// block. Release recovery authenticates that block before metadata constructs
// the System.Account key, unlike the transaction-pool-aware AccountNonce RPC.
func (c *Chain) AccountNonceAt(publicKey [32]byte, blockHash types.Hash) (uint32, error) {
	return c.AccountNonceAtContext(context.Background(), publicKey, blockHash)
}

// NewSignedExtrinsic signs an arbitrary runtime call with the reviewed
// node-subtensor signed-extension set used by CRv4. It is shared by CRv4 and
// the commitments pallet so both paths have one exact signing implementation.
func (c *Chain) NewSignedExtrinsic(kp *Keypair, call types.Call, nonce uint32) (*extrinsic.Extrinsic, error) {
	ext := extrinsic.NewExtrinsic(call)
	err := ext.Sign(kp.Ring, c.Meta,
		extrinsic.WithEra(types.ExtrinsicEra{IsImmortalEra: true}, c.GenesisHash),
		extrinsic.WithNonce(types.NewUCompactFromUInt(uint64(nonce))),
		extrinsic.WithTip(types.NewUCompactFromUInt(0)),
		extrinsic.WithSpecVersion(c.Runtime.SpecVersion),
		extrinsic.WithTransactionVersion(c.Runtime.TransactionVersion),
		extrinsic.WithGenesisHash(c.GenesisHash),
		extrinsic.WithMetadataMode(extensions.CheckMetadataModeDisabled, extensions.CheckMetadataHash{Hash: types.NewEmptyOption[types.H256]()}),
	)
	if err != nil {
		return nil, fmt.Errorf("crv4: sign extrinsic: %w", err)
	}
	return &ext, nil
}

// SignedExtrinsicUsesImmortalEra inspects the actual signed-extension field,
// rather than assuming the caller used NewSignedExtrinsic. Release CRv4
// persists and replays exact signed bytes, so an unexpected mortal era would
// create a hidden expiry boundary during finality lag (RaoFoundation/
// bittensor#3395). Exactly one explicit immortal era is required.
func SignedExtrinsicUsesImmortalEra(ext *extrinsic.Extrinsic) bool {
	if ext == nil || ext.Signature == nil {
		return false
	}
	seen := false
	for _, field := range ext.Signature.SignedFields {
		if field == nil || field.Name != extrinsic.EraSignedField {
			continue
		}
		if seen {
			return false
		}
		seen = true
		var era types.ExtrinsicEra
		switch value := field.Value.(type) {
		case types.ExtrinsicEra:
			era = value
		case *types.ExtrinsicEra:
			if value == nil {
				return false
			}
			era = *value
		default:
			return false
		}
		if !era.IsImmortalEra {
			return false
		}
	}
	return seen
}

// SubmitAndWatchFinalized broadcasts ext and waits for canonical finality. It
// rejects pool terminal states, retractions, and finalized dispatch failures.
// Callers should additionally verify their operation-specific storage
// postcondition where one exists.
func (c *Chain) SubmitAndWatchFinalized(ctx context.Context, ext *extrinsic.Extrinsic) (*FinalizedExtrinsic, error) {
	if ext == nil {
		return nil, fmt.Errorf("crv4: nil extrinsic")
	}
	encoded, err := codec.EncodeToHex(*ext)
	if err != nil {
		return nil, fmt.Errorf("crv4: encode extrinsic: %w", err)
	}
	return c.SubmitRawAndWatchFinalized(ctx, encoded)
}

// SubmitRawAndWatchFinalized is the restart-safe variant of
// SubmitAndWatchFinalized. Metadata-driven signed extension fields cannot be
// generically decoded back into gsrpc's Extrinsic type, so durable callers
// replay the exact persisted SCALE hex through the RPC subscription.
func (c *Chain) SubmitRawAndWatchFinalized(ctx context.Context, encoded string) (*FinalizedExtrinsic, error) {
	return c.SubmitRawAndWatchFinalizedRuntime(ctx, encoded, nil)
}

// A caller-owned artifact selector admits the authenticated execution parent
// before any event decoding. Nil retains the historical single-view API.
func (c *Chain) SubmitRawAndWatchFinalizedRuntime(ctx context.Context, encoded string, executionRuntime func(context.Context, types.Hash) (AuthenticatedRuntimeArtifact, error)) (*FinalizedExtrinsic, error) {
	raw, err := codec.HexDecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("crv4: malformed raw extrinsic")
	}
	h := blake2b.Sum256(raw)
	txHash := types.Hash(h)

	statuses := make(chan types.ExtrinsicStatus)
	sub, err := c.API.Client.Subscribe(
		ctx, "author", "submitAndWatchExtrinsic", "unwatchExtrinsic", "extrinsicUpdate",
		statuses, codec.HexEncodeToString(raw),
	)
	if err != nil {
		// A refusal that leaves these bytes' fate to the chain is typed, so
		// an owner keeping them can wait for finality instead of failing.
		if refusal := submissionRefusal(txHash, err); refusal != nil {
			return nil, refusal
		}
		return nil, fmt.Errorf("crv4: submit/watch %s: %w", txHash.Hex(), err)
	}
	defer sub.Unsubscribe()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err, ok := <-sub.Err():
			if !ok || err == nil {
				// Local shutdown ends observation without proving a chain outcome.
				return nil, fmt.Errorf("crv4: watch %s closed before finality", txHash.Hex())
			}
			return nil, fmt.Errorf("crv4: watch %s: %w", txHash.Hex(), err)
		case status, ok := <-statuses:
			if !ok {
				return nil, fmt.Errorf("crv4: watch %s closed before finality", txHash.Hex())
			}
			switch {
			case status.IsFinalized:
				execution := c
				if executionRuntime != nil {
					_, parent, err := c.ReceiptHeaderAtContext(ctx, status.AsFinalized)
					if err != nil {
						return nil, err
					}
					artifact, err := executionRuntime(ctx, parent)
					if err != nil {
						return nil, err
					}
					if artifact.BlockHash != parent {
						return nil, errors.New("receipt runtime does not bind the execution parent")
					}
					if err := ValidateRuntimeArtifactOwnerContext(ctx, c, artifact); err != nil {
						return nil, err
					}
					view := *c
					if err := view.BindRuntimeArtifact(artifact); err != nil {
						return nil, err
					}
					execution = &view
				}
				receipt, err := execution.verifyFinalizedExtrinsicContext(ctx, status.AsFinalized, txHash)
				if err != nil {
					return nil, err
				}
				if err := c.CheckCanonicalBlockAtContext(ctx, status.AsFinalized, receipt.number); err != nil {
					return nil, err
				}
				return &FinalizedExtrinsic{ExtrinsicHash: txHash, BlockHash: status.AsFinalized, BlockNumber: receipt.number}, nil
			case status.IsDropped, status.IsInvalid, status.IsUsurped, status.IsFinalityTimeout, status.IsRetracted:
				// None of these is a chain verdict on the bytes.
				return nil, submissionWatchEnded(txHash, status)
			}
		}
	}
}

// NewCommitExtrinsic builds and signs (but does not submit) the CRv4 commit
// extrinsic. mecid selects commit_timelocked_mechanism_weights when non-nil;
// otherwise commit_timelocked_weights (MechId::MAIN) is used.
func (c *Chain) NewCommitExtrinsic(kp *Keypair, netuid uint16, mecid *uint8, ciphertext []byte, revealRound uint64, commitRevealVersion uint16, nonce uint32) (*extrinsic.Extrinsic, error) {
	if len(ciphertext) > MaxCommitSizeBytes {
		return nil, fmt.Errorf("crv4: ciphertext %d bytes exceeds MAX_CRV3_COMMIT_SIZE_BYTES %d", len(ciphertext), MaxCommitSizeBytes)
	}

	var (
		call types.Call
		err  error
	)
	if mecid == nil {
		call, err = types.NewCall(c.Meta, PalletName+"."+CallCommitTimelocked,
			types.NewU16(netuid), types.NewBytes(ciphertext), types.NewU64(revealRound), types.NewU16(commitRevealVersion))
	} else {
		call, err = types.NewCall(c.Meta, PalletName+"."+CallCommitTimelockedMech,
			types.NewU16(netuid), types.NewU8(*mecid), types.NewBytes(ciphertext), types.NewU64(revealRound), types.NewU16(commitRevealVersion))
	}
	if err != nil {
		return nil, fmt.Errorf("crv4: build call: %w", err)
	}

	return c.NewSignedExtrinsic(kp, call, nonce)
}

// Commit signs and submits the CRv4 commit extrinsic (hotkey-signed), waits
// for finalized inclusion, and returns the extrinsic hash. The nonce is fetched via
// system_accountNextIndex. ctx is honored between RPC steps (gsrpc calls
// are not context-aware internally).
func (c *Chain) Commit(ctx context.Context, kp *Keypair, netuid uint16, mecid *uint8, ciphertext []byte, revealRound uint64, commitRevealVersion uint16) (types.Hash, error) {
	receipt, err := c.CommitFinalized(ctx, kp, netuid, mecid, ciphertext, revealRound, commitRevealVersion)
	if err != nil {
		return types.Hash{}, err
	}
	return receipt.ExtrinsicHash, nil
}

// CommitFinalized is Commit with the full canonical receipt required by the
// validator's durable intent journal.
func (c *Chain) CommitFinalized(ctx context.Context, kp *Keypair, netuid uint16, mecid *uint8, ciphertext []byte, revealRound uint64, commitRevealVersion uint16) (*FinalizedExtrinsic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nonce, err := c.AccountNonceContext(ctx, kp.Address())
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext, err := c.NewCommitExtrinsic(kp, netuid, mecid, ciphertext, revealRound, commitRevealVersion, nonce)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.SubmitAndWatchFinalized(ctx, ext)
}

// EncodeExtrinsic returns the SCALE hex of a signed extrinsic (what
// author_submitExtrinsic would receive) without submitting.
func EncodeExtrinsic(ext *extrinsic.Extrinsic) (string, error) {
	return codec.EncodeToHex(*ext)
}

// ---------------------------------------------------------------------------
// Metadata conformance checking
// ---------------------------------------------------------------------------

// CallReport describes one dispatchable's shape as found in live metadata.
type CallReport struct {
	Found     bool
	CallIndex uint8
	Args      []ArgReport
}

// ArgReport is one call argument: its metadata name and resolved type shape.
type ArgReport struct {
	Name     string
	TypeName string // as written in the runtime source, e.g. "NetUid"
	Shape    string // resolved primitive shape, e.g. "u16", "compact-vec<u8>"
}

// ExtensionReport describes one signed extension and whether this package
// can construct extrinsics for it.
type ExtensionReport struct {
	Identifier string
	TypeName   string
	Handled    bool
	ZeroSize   bool // encodes zero bytes on the wire (safe to skip)
}

// MetadataReport is the result of CheckMetadata: everything SP-2 needs to
// verify against a live chain before trusting Commit.
type MetadataReport struct {
	SpecName           string
	SpecVersion        uint32
	TransactionVersion uint32
	PalletIndex        uint8
	CommitTimelocked   CallReport
	CommitMechanism    CallReport
	LegacyCrv3Present  bool // commit_crv3_weights should NOT exist
	Extensions         []ExtensionReport
	StorageFound       map[string]bool
	Problems           []string
}

// DescribeCall returns the metadata-derived index and argument shapes for one
// dispatchable. It is used by release preflight code for calls outside CRv4
// (registration, custody setup, and stake transfer) without duplicating the
// metadata-v14 type resolver.
func (c *Chain) DescribeCall(palletName, callName string) (CallReport, error) {
	if c.Meta.Version != 14 {
		return CallReport{}, fmt.Errorf("crv4: expected metadata v14, got v%d", c.Meta.Version)
	}
	m := c.Meta.AsMetadataV14
	for i := range m.Pallets {
		pallet := &m.Pallets[i]
		if string(pallet.Name) != palletName {
			continue
		}
		if !pallet.HasCalls {
			return CallReport{}, nil
		}
		callsType, ok := m.EfficientLookup[pallet.Calls.Type.Int64()]
		if !ok || !callsType.Def.IsVariant {
			return CallReport{}, fmt.Errorf("crv4: pallet %s call type is unavailable", palletName)
		}
		for _, variant := range callsType.Def.Variant.Variants {
			if string(variant.Name) == callName {
				return c.describeCall(m, variant), nil
			}
		}
		return CallReport{}, nil
	}
	return CallReport{}, fmt.Errorf("crv4: pallet %s not found", palletName)
}

var requiredStorageItems = []string{
	"Tempo", "LastEpochBlock", "PendingEpochAt", "SubnetEpochIndex",
	"BlocksSinceLastStep", "RevealPeriodEpochs", "CommitRevealWeightsEnabled",
	"CommitRevealWeightsVersion", "MaxWeightsLimit", "WeightsVersionKey",
}

// CheckMetadata verifies the live chain's metadata against everything this
// package assumes: the commit calls and their argument codecs, the signed
// extension set, and the storage items the schedule/hyperparam readers use.
// Problems is empty when the chain is fully conformant.
func (c *Chain) CheckMetadata() (*MetadataReport, error) {
	if c.Meta.Version != 14 {
		return nil, fmt.Errorf("crv4: expected metadata v14, got v%d", c.Meta.Version)
	}
	m := c.Meta.AsMetadataV14

	report := &MetadataReport{
		SpecName:           c.Runtime.SpecName,
		SpecVersion:        uint32(c.Runtime.SpecVersion),
		TransactionVersion: uint32(c.Runtime.TransactionVersion),
		StorageFound:       map[string]bool{},
	}

	var pallet *types.PalletMetadataV14
	for i := range m.Pallets {
		if string(m.Pallets[i].Name) == PalletName {
			pallet = &m.Pallets[i]
			break
		}
	}
	if pallet == nil {
		report.Problems = append(report.Problems, "pallet "+PalletName+" not found")
		return report, nil
	}
	report.PalletIndex = uint8(pallet.Index)

	// --- calls ---
	if pallet.HasCalls {
		callsType, ok := m.EfficientLookup[pallet.Calls.Type.Int64()]
		if ok && callsType.Def.IsVariant {
			for _, v := range callsType.Def.Variant.Variants {
				switch string(v.Name) {
				case CallCommitTimelocked:
					report.CommitTimelocked = c.describeCall(m, v)
				case CallCommitTimelockedMech:
					report.CommitMechanism = c.describeCall(m, v)
				case "commit_crv3_weights":
					report.LegacyCrv3Present = true
				}
			}
		}
	}
	checkCall := func(name string, r CallReport, wantArgs []string, wantShapes []string) {
		if !r.Found {
			report.Problems = append(report.Problems, "call "+name+" not found")
			return
		}
		if len(r.Args) != len(wantArgs) {
			report.Problems = append(report.Problems, fmt.Sprintf("call %s has %d args, want %d", name, len(r.Args), len(wantArgs)))
			return
		}
		for i, a := range r.Args {
			if a.Name != wantArgs[i] {
				report.Problems = append(report.Problems, fmt.Sprintf("call %s arg %d is %q, want %q", name, i, a.Name, wantArgs[i]))
			}
			if a.Shape != wantShapes[i] {
				report.Problems = append(report.Problems, fmt.Sprintf("call %s arg %s has shape %q, want %q", name, a.Name, a.Shape, wantShapes[i]))
			}
		}
	}
	checkCall(CallCommitTimelocked, report.CommitTimelocked,
		[]string{"netuid", "commit", "reveal_round", "commit_reveal_version"},
		[]string{"u16", "vec<u8>", "u64", "u16"})
	checkCall(CallCommitTimelockedMech, report.CommitMechanism,
		[]string{"netuid", "mecid", "commit", "reveal_round", "commit_reveal_version"},
		[]string{"u16", "u8", "vec<u8>", "u64", "u16"})

	// --- signed extensions ---
	for _, se := range m.Extrinsic.SignedExtensions {
		er := ExtensionReport{Identifier: string(se.Identifier)}
		ty, ok := m.EfficientLookup[se.Type.Int64()]
		if !ok {
			report.Problems = append(report.Problems, "signed extension type not found: "+er.Identifier)
			report.Extensions = append(report.Extensions, er)
			continue
		}
		if len(ty.Path) > 0 {
			er.TypeName = string(ty.Path[len(ty.Path)-1])
		}
		_, er.Handled = extrinsic.PayloadMutatorFns[extensions.SignedExtensionName(er.TypeName)]
		er.ZeroSize = c.typeIsZeroSize(m, se.Type.Int64(), 0)
		if !er.Handled && !er.ZeroSize {
			report.Problems = append(report.Problems, fmt.Sprintf("signed extension %s (%s) is unhandled and non-zero-size", er.Identifier, er.TypeName))
		}
		report.Extensions = append(report.Extensions, er)
	}

	// --- storage items ---
	if pallet.HasStorage {
		found := map[string]bool{}
		for _, item := range pallet.Storage.Items {
			found[string(item.Name)] = true
		}
		for _, want := range requiredStorageItems {
			report.StorageFound[want] = found[want]
			if !found[want] {
				report.Problems = append(report.Problems, "storage item "+want+" not found")
			}
		}
	} else {
		report.Problems = append(report.Problems, "pallet has no storage")
	}

	sort.Strings(report.Problems)
	return report, nil
}

func (c *Chain) describeCall(m types.MetadataV14, v types.Si1Variant) CallReport {
	r := CallReport{Found: true, CallIndex: uint8(v.Index)}
	for _, f := range v.Fields {
		a := ArgReport{Name: string(f.Name), TypeName: string(f.TypeName)}
		a.Shape = c.typeShape(m, f.Type.Int64(), 0)
		r.Args = append(r.Args, a)
	}
	return r
}

// typeShape resolves a type to a short structural description, unwrapping
// single-field composites (newtypes like NetUid/MechId and BoundedVec).
func (c *Chain) typeShape(m types.MetadataV14, id int64, depth int) string {
	if depth > 8 {
		return "?deep"
	}
	ty, ok := m.EfficientLookup[id]
	if !ok {
		return "?unknown"
	}
	def := ty.Def
	switch {
	case def.IsPrimitive:
		return strings.ToLower(primitiveName(def.Primitive.Si0TypeDefPrimitive))
	case def.IsCompact:
		return "compact<" + c.typeShape(m, def.Compact.Type.Int64(), depth+1) + ">"
	case def.IsSequence:
		return "vec<" + c.typeShape(m, def.Sequence.Type.Int64(), depth+1) + ">"
	case def.IsArray:
		return fmt.Sprintf("[%s;%d]", c.typeShape(m, def.Array.Type.Int64(), depth+1), def.Array.Len)
	case def.IsComposite:
		if len(def.Composite.Fields) == 1 {
			return c.typeShape(m, def.Composite.Fields[0].Type.Int64(), depth+1)
		}
		if len(ty.Path) > 0 {
			return "composite:" + string(ty.Path[len(ty.Path)-1])
		}
		return "composite"
	case def.IsTuple:
		if len(def.Tuple) == 0 {
			return "()"
		}
		parts := make([]string, len(def.Tuple))
		for i, t := range def.Tuple {
			parts[i] = c.typeShape(m, t.Int64(), depth+1)
		}
		return "(" + strings.Join(parts, ",") + ")"
	default:
		return "?other"
	}
}

// typeIsZeroSize reports whether a type SCALE-encodes to zero bytes
// (PhantomData-style unit structs and empty tuples).
func (c *Chain) typeIsZeroSize(m types.MetadataV14, id int64, depth int) bool {
	if depth > 8 {
		return false
	}
	ty, ok := m.EfficientLookup[id]
	if !ok {
		return false
	}
	def := ty.Def
	switch {
	case def.IsComposite:
		for _, f := range def.Composite.Fields {
			if !c.typeIsZeroSize(m, f.Type.Int64(), depth+1) {
				return false
			}
		}
		return true
	case def.IsTuple:
		for _, t := range def.Tuple {
			if !c.typeIsZeroSize(m, t.Int64(), depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func primitiveName(p types.Si0TypeDefPrimitive) string {
	switch p {
	case types.IsBool:
		return "bool"
	case types.IsChar:
		return "char"
	case types.IsStr:
		return "str"
	case types.IsU8:
		return "u8"
	case types.IsU16:
		return "u16"
	case types.IsU32:
		return "u32"
	case types.IsU64:
		return "u64"
	case types.IsU128:
		return "u128"
	case types.IsU256:
		return "u256"
	case types.IsI8:
		return "i8"
	case types.IsI16:
		return "i16"
	case types.IsI32:
		return "i32"
	case types.IsI64:
		return "i64"
	case types.IsI128:
		return "i128"
	case types.IsI256:
		return "i256"
	default:
		return fmt.Sprintf("primitive-%d", p)
	}
}
