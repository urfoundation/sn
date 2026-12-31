package crv4

// Compatibility is an explicit provisional admission, not a new reviewed
// runtime identity. The baseline is the current reviewed467 metadata. Only
// interfaces consumed by SN participate; unrelated root-basket changes do not.

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
)

const ProvisionalRuntimeCompatibilityProfile = "urnetwork-subtensor-consumed-interface-v1"

//go:embed runtime-profile-v1.scale.gz.base64
var runtimeProfileBaselineEncoded string

var runtimeProfileBaseline = sync.OnceValues(func() (*types.Metadata, error) {
	compressed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(runtimeProfileBaselineEncoded))
	if err != nil {
		return nil, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 347305))
	if err != nil || len(raw) != 347304 {
		return nil, errors.Join(errors.New("runtime profile baseline size differs"), err)
	}
	metadata, hash, err := DecodeRuntimeMetadata(fmt.Sprintf("0x%x", raw))
	if err != nil || hash != ReviewedRuntimeMetadataHash {
		return nil, errors.Join(errors.New("runtime profile baseline hash differs"), err)
	}
	return metadata, nil
})

var runtimeProfileStorage = map[string]string{
	"System":          "Account Events",
	"Timestamp":       "Now",
	"Ethereum":        "BlockHash",
	"Commitments":     "CommitmentOf LastCommitment MaxSpace UsedSpaceOf",
	"SubtensorModule": "SubnetworkN Keys Uids Owner TotalHotkeyAlpha ValidatorPermit StakeThreshold SubnetOwner SubnetOwnerHotkey SubnetEpochIndex Tempo LastEpochBlock PendingEpochAt BlocksSinceLastStep RevealPeriodEpochs CommitRevealWeightsEnabled CommitRevealWeightsVersion MaxWeightsLimit WeightsVersionKey Weights LastUpdate Emission Incentive Dividends BlockAtRegistration Burn MinBurn MaxBurn BurnHalfLife BurnIncreaseMult StakingHotkeys Lock MinerCollateral ColdkeyMinerCollateral MaxAllowedUids MaxAllowedValidators MechanismCountCurrent LiquidAlphaOn ImmunityPeriod MinAllowedWeights ServingRateLimit TransferToggle SubtokenEnabled NetworkRegisteredAt StartCallDelay FirstEmissionBlockNumber Delegates",
}

var runtimeProfileCalls = map[string]string{
	"Utility":         "batch_all",
	"Commitments":     "set_commitment",
	"Balances":        "transfer_keep_alive",
	"SubtensorModule": "commit_timelocked_weights commit_timelocked_mechanism_weights register_limit add_stake_limit start_call decrease_take transfer_stake_and_hotkey",
	"AdminUtils":      "sudo_set_burn_half_life sudo_set_tempo sudo_set_max_allowed_uids sudo_set_mechanism_count sudo_set_commit_reveal_weights_enabled sudo_set_commit_reveal_weights_interval sudo_set_liquid_alpha_enabled sudo_set_immunity_period sudo_set_min_allowed_weights sudo_set_weights_version_key sudo_set_serving_rate_limit sudo_set_toggle_transfer",
}

var runtimeProfileEvents = map[string]string{
	"System":          "ExtrinsicSuccess ExtrinsicFailed",
	"Commitments":     "Commitment",
	"SubtensorModule": "TimelockedWeightsCommitted",
	"Utility":         "ItemCompleted BatchCompleted BatchInterrupted ItemFailed BatchCompletedWithErrors",
}

// Portable type ids, docs and Rust module paths are not wire identities. Field
// names/order, variant indices, widths and container shapes are. RuntimeCall
// and RuntimeEvent are traversed through the selected calls/events separately.
func runtimeProfileType(metadata *types.Metadata, id types.Si1LookupTypeID, stack map[int64]int) (any, error) {
	if len(stack) > 64 {
		return nil, errors.New("runtime profile type depth exceeded")
	}
	key := id.Int64()
	item := metadata.AsMetadataV14.EfficientLookup[key]
	if item == nil {
		return nil, fmt.Errorf("runtime profile type %d is absent", key)
	}
	if len(item.Path) != 0 {
		name := string(item.Path[len(item.Path)-1])
		if name == "RuntimeCall" || name == "RuntimeEvent" {
			return name, nil
		}
	}
	if depth, exists := stack[key]; exists {
		return []any{"recursive", len(stack) - depth}, nil
	}
	stack[key] = len(stack)
	defer delete(stack, key)
	child := func(id types.Si1LookupTypeID) (any, error) { return runtimeProfileType(metadata, id, stack) }
	fields := func(values []types.Si1Field) ([]any, error) {
		out := make([]any, 0, len(values))
		for _, field := range values {
			value, err := child(field.Type)
			if err != nil {
				return nil, err
			}
			out = append(out, []any{field.HasName, string(field.Name), value})
		}
		return out, nil
	}
	d := item.Def
	switch {
	case d.IsPrimitive:
		return []any{"primitive", uint8(d.Primitive.Si0TypeDefPrimitive)}, nil
	case d.IsComposite:
		value, err := fields(d.Composite.Fields)
		return []any{"composite", value}, err
	case d.IsVariant:
		values := make([]any, 0, len(d.Variant.Variants))
		for _, variant := range d.Variant.Variants {
			value, err := fields(variant.Fields)
			if err != nil {
				return nil, err
			}
			values = append(values, []any{string(variant.Name), uint8(variant.Index), value})
		}
		return []any{"variant", values}, nil
	case d.IsSequence:
		value, err := child(d.Sequence.Type)
		return []any{"sequence", value}, err
	case d.IsArray:
		value, err := child(d.Array.Type)
		return []any{"array", uint32(d.Array.Len), value}, err
	case d.IsTuple:
		values := make([]any, 0, len(d.Tuple))
		for _, item := range d.Tuple {
			value, err := child(item)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return []any{"tuple", values}, nil
	case d.IsCompact:
		value, err := child(d.Compact.Type)
		return []any{"compact", value}, err
	default:
		return nil, errors.New("runtime profile consumed type is unsupported")
	}
}

// Selects only interfaces consumed by the operation. A read capability need
// not inherit unrelated calls, events or transaction-signing constraints.
func runtimeProfileShape(metadata *types.Metadata) (map[string]any, error) {
	return runtimeProfileSelectedShape(metadata, runtimeProfileStorage, runtimeProfileCalls, runtimeProfileEvents, true)
}

// Shared structural comparison keeps storage defaults, key hashers and SCALE
// types identical between broad provisional and narrow read-only profiles.
func runtimeProfileSelectedShape(metadata *types.Metadata, storageNamesKVs, callNamesKVs, eventNamesKVs map[string]string, signing bool) (map[string]any, error) {
	if metadata == nil || metadata.Version != 14 {
		return nil, errors.New("runtime compatibility requires metadata14")
	}
	out := map[string]any{}
	shape := func(id types.Si1LookupTypeID) (any, error) { return runtimeProfileType(metadata, id, map[int64]int{}) }
	pallets := map[string]types.PalletMetadataV14{}
	for _, pallet := range metadata.AsMetadataV14.Pallets {
		if _, exists := pallets[string(pallet.Name)]; exists {
			return nil, errors.New("runtime profile duplicate pallet")
		}
		pallets[string(pallet.Name)] = pallet
	}
	for module, names := range storageNamesKVs {
		pallet, ok := pallets[module]
		if !ok || !pallet.HasStorage {
			return nil, fmt.Errorf("runtime profile storage pallet %s absent", module)
		}
		for _, name := range strings.Fields(names) {
			var found *types.StorageEntryMetadataV14
			for _, item := range pallet.Storage.Items {
				if string(item.Name) == name {
					if found != nil {
						return nil, errors.New("runtime profile duplicate storage")
					}
					copy := item
					found = &copy
				}
			}
			if found == nil {
				return nil, fmt.Errorf("runtime profile storage %s.%s absent", module, name)
			}
			key := "storage/" + module + "." + name
			var encoding any
			if found.Type.IsPlainType {
				value, err := shape(found.Type.AsPlainType)
				if err != nil {
					return nil, err
				}
				encoding = []any{"plain", value}
			} else if found.Type.IsMap {
				mapKey, err := shape(found.Type.AsMap.Key)
				if err != nil {
					return nil, err
				}
				value, err := shape(found.Type.AsMap.Value)
				if err != nil {
					return nil, err
				}
				encoding = []any{"map", found.Type.AsMap.Hashers, mapKey, value}
			} else {
				return nil, fmt.Errorf("runtime profile %s has invalid storage", key)
			}
			out[key] = []any{string(pallet.Storage.Prefix), found.Modifier, fmt.Sprintf("%x", []byte(found.Fallback)), encoding}
		}
	}
	for kind, selection := range map[string]map[string]string{"call": callNamesKVs, "event": eventNamesKVs} {
		for module, names := range selection {
			pallet, ok := pallets[module]
			if !ok {
				return nil, fmt.Errorf("runtime profile %s pallet %s absent", kind, module)
			}
			id, present := pallet.Calls.Type, pallet.HasCalls
			if kind == "event" {
				id, present = pallet.Events.Type, pallet.HasEvents
			}
			if !present {
				return nil, fmt.Errorf("runtime profile %s pallet %s has no variants", kind, module)
			}
			item := metadata.AsMetadataV14.EfficientLookup[id.Int64()]
			if item == nil || !item.Def.IsVariant {
				return nil, errors.New("runtime profile call/event type is invalid")
			}
			for _, name := range strings.Fields(names) {
				key := kind + "/" + module + "." + name
				for _, variant := range item.Def.Variant.Variants {
					if string(variant.Name) != name {
						continue
					}
					if _, exists := out[key]; exists {
						return nil, errors.New("runtime profile duplicate call/event")
					}
					fields := make([]any, 0, len(variant.Fields))
					for _, field := range variant.Fields {
						value, err := shape(field.Type)
						if err != nil {
							return nil, err
						}
						fields = append(fields, []any{field.HasName, string(field.Name), value})
					}
					out[key] = []any{uint8(pallet.Index), uint8(variant.Index), fields}
				}
				if _, exists := out[key]; !exists {
					return nil, fmt.Errorf("runtime profile %s absent", key)
				}
			}
		}
	}
	if !signing {
		return out, nil
	}
	extensions := make([]any, 0, len(metadata.AsMetadataV14.Extrinsic.SignedExtensions))
	for index, extension := range metadata.AsMetadataV14.Extrinsic.SignedExtensions {
		value, err := shape(extension.Type)
		if err != nil {
			return nil, err
		}
		additional, err := shape(extension.AdditionalSigned)
		if err != nil {
			return nil, err
		}
		if runtimeProfileWireInertExtension(metadata, index, value, additional) {
			continue
		}
		extensions = append(extensions, []any{string(extension.Identifier), value, additional})
	}
	out["signed-extensions"] = []any{uint8(metadata.AsMetadataV14.Extrinsic.Version), extensions}
	return out, nil
}

// Runtime500 (subtensor v500) inserts pallet_pq_keys' CheckPqBinding directly
// before the final CheckMetadataHash. Its explicit and implicit types are both
// empty, so a classical signer's extrinsic and signing payload keep every byte
// (chain.go gives it a no-op mutator). It only refuses a classical signature
// from an account bound to a post-quantum key, and, while root holds EcFrozen
// set, a classical call outside the freeze allowlist. Exactly that empty entry
// at that position leaves the consumed wire profile; any other name, path,
// shape or position still changes it.
func runtimeProfileWireInertExtension(metadata *types.Metadata, index int, value, additional any) bool {
	extensions := metadata.AsMetadataV14.Extrinsic.SignedExtensions
	if index < 0 || index+2 != len(extensions) || string(extensions[index].Identifier) != "CheckPqBinding" || string(extensions[index+1].Identifier) != "CheckMetadataHash" {
		return false
	}
	lookup := metadata.AsMetadataV14.EfficientLookup[extensions[index].Type.Int64()]
	if lookup == nil || len(lookup.Path) != 3 || string(lookup.Path[0]) != "pallet_pq_keys" || string(lookup.Path[1]) != "extension" || string(lookup.Path[2]) != "CheckPqBinding" {
		return false
	}
	return reflect.DeepEqual(value, []any{"composite", []any{}}) && reflect.DeepEqual(additional, []any{"tuple", []any{}})
}

// Only compatibility of the consumed wire interfaces is claimed. The complete
// economic semantics of unknown Wasm remain outside final acceptance.
func ValidateProvisionalRuntimeMetadata(metadata *types.Metadata) error {
	baseline, err := runtimeProfileBaseline()
	if err != nil {
		return err
	}
	expected, err := runtimeProfileShape(baseline)
	if err != nil {
		return fmt.Errorf("runtime profile baseline: %w", err)
	}
	actual, err := runtimeProfileShape(metadata)
	if err != nil {
		return err
	}
	var failures []error
	for name, shape := range expected {
		if !reflect.DeepEqual(actual[name], shape) {
			failures = append(failures, fmt.Errorf("runtime consumed interface %s changed", name))
		}
	}
	return errors.Join(failures...)
}

// Metadata14 does not expose runtime API signatures. Pin the consumed API's
// declared version separately; changes to other APIs do not affect admission.
// Runtime481/source6a972693 and runtime482/source8cf229f8 retain the consumed
// selective-metagraph signature and all77 SCALE fields from API2. Their API3
// declaration also includes the unrelated emission-weights method.
// Runtime483 and runtime484 retain the same declared API3; captured finalized metadata is
// pinned in runtime483_metadata_test.go. Full source approval remains separate.
// Runtime486 retains the same consumed API3 and metadata interfaces.
// Runtime488 (subtensor v488, b6a81d14) retains the same declared API3 and consumed
// metadata interfaces, signed extensions included; its only API change adds the
// unrelated GammaRuntimeApi, and selective-metagraph indices are now sorted and
// deduplicated with unchanged results. Pinned in runtime488_metadata_test.go.
// Runtime490 (subtensor v490, d967d135; Finney went 488 -> 490, 489 never ran)
// declares every runtime API at 488's version, and its SubnetInfoRuntimeApi
// signatures, SelectiveMetagraph layout and stake-weight sources are unchanged;
// gamma emission only adds storage, events, errors and calls. Its consumed
// metadata interfaces are unchanged. Pinned in runtime490_metadata_test.go.
// Runtime491 (subtensor v491, be3a11b1; Finney from block 9520960, 2026-11-16)
// declares every runtime API at 490's version, and v490..v491 leaves the
// runtime API crate, rpc_info, epoch, weights, registration and serving
// sources untouched; it folds the removed OwnerLock and DecayingOwnerLock
// storage into the hotkey lock buckets, which nothing here reads. Its consumed
// metadata interfaces are unchanged. Pinned in runtime491_metadata_test.go.
// Runtime492 (subtensor v492, 541a50d3; Finney from block 9542321, 2026-11-19)
// declares every runtime API at 491's version, and its metadata differs from
// 491's only in one call's documentation and the System Version constant;
// v491..v492 reworks coldkey-swap policy snapshots and lock accounting and
// reserves the Operational priority for the sudo key, none of which is read
// here. Its consumed metadata interfaces are unchanged. Pinned in
// runtime492_metadata_test.go.
// Runtime493 (subtensor v493, 8b407e40; Finney from block 9549412, 2026-11-20)
// declares every runtime API at 492's version except the unrelated
// GammaRuntimeApi, now version2 because gamma deposits lose their spender;
// v492..v493 retires the gamma spender model (spend_gamma, mint_gamma,
// set_service and their events and storage change shape) and makes the Yuma
// timelocked commit cap per hotkey sudo-configurable, defaulting to the former
// fixed 10. None of it is read here. Its consumed metadata interfaces are
// unchanged. Pinned in runtime493_metadata_test.go.
// Runtime494 (subtensor v494, a68c6e8c; Finney from block 9570596, 2026-11-23)
// declares every runtime API at 493's version except the unrelated
// SubnetRegistrationRuntimeApi, now version2 with three added read methods
// (channel commit burns, channel commitments, mechanism weight delegates). It
// raises the transaction version from 1 to 2 for appended calls only: the
// delegated-weight *_for calls and set_mech_weight_delegate, Commitments.
// set_commitment_to and the AdminUtils commit-burn, basket-trade and
// emission-weights-rate-limit setters; LastRateLimitedBlock's hyperparameter
// key enum gains CommitBurn after its last variant. None of it is read here.
// Its consumed metadata interfaces and signed extensions are unchanged, so it
// is admitted as node-subtensor/494/2/1 (runtime_transaction_version.go).
// Pinned in runtime494_metadata_test.go.
// Runtime495 (subtensor v495, e536e6bf; Finney from block 9578500, 2026-11-24)
// declares every runtime API at 494's version and keeps transaction version 2.
// Its metadata only adds the TooManyWeightsForNullMechanism error after the
// last SubtensorModule error and the BasketRowsOpenedAt and BasketRowsCountedAt
// storage, apart from the System Version constant and two doc strings.
// v494..v495 lets a Null-consensus subnet run up to 16 mechanisms with a
// weight-row cap of 2500 divided by its mechanism count (Yuma subnets keep
// their checks), opens gamma emission deposits without a spend cap and sizes
// claim_root_with_hotkey's weight to its fund. None of it is read here. Its
// consumed metadata interfaces and signed extensions are unchanged, so it is
// admitted as node-subtensor/495/2/1 (runtime_transaction_version.go). Pinned
// in runtime495_metadata_test.go.
// Runtime497 (subtensor v497, 24e1fc7b; Finney from block 9587045, 2026-11-25)
// follows 495 directly: the proposed 496 was never enacted. Its source differs
// from v495 only in the runtime's spec version, so it declares every runtime
// API at 495's version, keeps transaction version 2, and its metadata differs
// from 495's in one byte, the spec version inside the System Version constant.
// Its consumed metadata interfaces and signed extensions are unchanged, so it
// is admitted as node-subtensor/497/2/1 (runtime_transaction_version.go).
// Pinned in runtime497_metadata_test.go.
// Runtime498 (subtensor v498, 24df82f1; proposed on Finney at block 9636379,
// 2026-12-02, and reviewed before it was enacted from the release's srtool Wasm,
// SHA-256 7521dae3, :code hash 0x40d46b2e) raises the declared
// SubnetInfoRuntimeApi from version3 to version4: it appends the unrelated
// get_subnet_emission_weights_v2, deprecates get_subnet_emission_weights
// without changing it, and leaves every other method, get_selective_metagraph
// included, with its signature. The unrelated GammaRuntimeApi goes to version3
// with get_gamma_balances; the other 24 APIs keep 497's versions and it keeps
// transaction version 2. v497..v498 lets coldkeys hold and send gamma, exposes
// gamma to the EVM and drops the old hotkey's pending hash commits in a hotkey
// swap: its metadata only adds three gamma calls (7/175-177), three gamma
// events (7/173-175), the GammaBalances storage and the last AdminUtils
// PrecompileEnum variant, Gamma, apart from the System Version constant and
// documentation. The epoch, weights, commit-reveal, stake, registration,
// serving and commitments sources are untouched. None of it is read here. Its
// consumed metadata interfaces and signed extensions are unchanged, so it is
// admitted as node-subtensor/498/2/1 at version4 (runtime_transaction_version.go).
// Pinned in runtime498_metadata_test.go.
// Runtime499 (subtensor v499, 3efc1d78; Finney from block 9679903, 2026-12-08,
// :code hash 0x394fd561, the BLAKE2b-256 of the release's srtool Wasm)
// declares every runtime API at 498's version, SubnetInfoRuntimeApi version4
// included, and keeps transaction version 2. v498..v499 lets a coldkey release
// a hotkey nothing refers to (disassociate_hotkey), invalidates pending child
// keys scheduled before such a release, holds mechanism weight delegates to the
// hotkey owner policy, and sums stored emission across a Yuma subnet's
// mechanisms instead of weighting it (a single-mechanism subnet's values are
// unchanged). Its metadata only appends the disassociate_hotkey call (7/178),
// the HotkeyDisassociated event (7/176), the HotkeyStillInUse error (7/210) and
// the HotkeyDisassociatedAt storage, apart from the System Version constant;
// the runtime API crate and rpc_info sources are untouched. None of it is read
// here. Its consumed metadata interfaces and signed extensions are unchanged, so
// it is admitted as node-subtensor/499/2/1 at version4
// (runtime_transaction_version.go). Pinned in runtime499_metadata_test.go.
// Runtime500 (subtensor v500, 305feb21; proposed on Finney at block 9687346,
// 2026-12-09, and reviewed before it was enacted from the release's srtool Wasm,
// SHA-256 77f2aa32, :code hash 0x31d3fbe9) declares runtime499's 26 runtime
// APIs at their versions, SubnetInfoRuntimeApi version4 included, and adds two
// consensus APIs (PqConsensusApi, PqGrandpaConsensusApi) that nothing here
// calls. It raises the transaction version from 2 to 3 because swap_coldkey
// moves from 7/71 to 7/200 with a new argument list. v499..v500 adds the
// PqKeys pallet (post-quantum account bindings, an emergency EcFrozen freeze
// that is off until root sets it) and dormant post-quantum consensus
// authorities, so the Aura, Grandpa and MEV-shield authority types, the
// extrinsic signature type (MultiSignature becomes SubtensorSignature, whose
// Ed25519, Sr25519 and Ecdsa variants keep indices 0-2 and their encodings) and
// a few admin and drand calls change shape. None of it is read here. Its one
// consumed change is the zero-size CheckPqBinding signed extension before
// CheckMetadataHash (runtimeProfileWireInertExtension); every consumed call,
// event and storage item keeps its index and encoding, so it is admitted as
// node-subtensor/500/3/1 at version4 (runtime_transaction_version.go). Pinned
// in runtime500_metadata_test.go.
// Finney skipped 500: it enacted runtime501 (subtensor v501, 5e9fae3a, which
// contains v500) at block 9693957 on 2026-12-10 (:code hash 0x5d6b4485, the
// BLAKE2b-256 of the release's srtool Wasm). Its metadata is runtime500's byte
// for byte apart from the spec version in the System Version constant, and its
// version reply declares runtime500's 28 runtime APIs at their versions, so it
// is admitted as node-subtensor/501/3/1 at version4 on runtime500's review.
// Runtime502 (subtensor tag v502, 5bc718c4, a hardening release on v501;
// Finney from block 9695241, 2026-12-10, :code hash 0x75c89480) keeps every
// runtime API and transaction version 3. Its metadata only adds the
// Crowdloan.CallWeightExceeded error and the MevShield.LastAnnouncedBlock
// storage, apart from the System Version constant; the signed extensions are
// runtime501's. None of it is read here, so it is admitted as
// node-subtensor/502/3/1 at version4. Both are pinned in
// runtime502_metadata_test.go.
// Runtime504 (subtensor PR 3434, head f951bb0b, not yet proposed on Finney;
// upstream skips 503) is pre-admitted from its CI try-runtime build, whose
// Core_version is node-subtensor/504/1/3 with state version 1 and whose 28
// runtime APIs keep runtime502's versions (SubnetInfoRuntimeApi version4) beside
// one added LendingRuntimeApi. Its metadata adds a Lending pallet and two
// SubtensorModule errors; every consumed storage item, call, event and signed
// extension keeps runtime502's index and encoding. 503/3/1 is admitted as the
// same hedge. Neither is reviewed against enacted code: the identity only lets
// the successor path read the enacted block's own metadata, which must still
// pass every consumed interface check (runtime_succession.go). Pinned in
// runtime504_metadata_test.go.
// Upstream then closed PR 3434 unmerged. Runtime503 is subtensor hotfix/v502
// (18f9c888: deployed runtime502 merged into main with lending), whose CI
// try-runtime build declares node-subtensor/503/1/3 at state version 1 with the
// 504 build's runtime APIs; its metadata is runtime502's plus the Lending
// pallet and the two SubtensorModule errors, with every consumed item unchanged.
// Runtime505 (subtensor PR 3443, release-505: release-503 with the v502 hotfix
// and the lending follow-ups) is pre-admitted the same way from its CI
// try-runtime build at node-subtensor/505/1/3, state version 1, SubnetInfoRuntimeApi
// version4, as node-subtensor/505/3/1. Both are pinned in
// runtime505_metadata_test.go; neither is reviewed against enacted code.
// Finney then enacted runtime506 (subtensor tag v506, 536013fa; from block
// 9729425, 2026-12-15, :code hash 0xbe2a94cf, the BLAKE2b-256 of the release's
// Wasm), node-subtensor/506/1/3 at state version 1. It declares runtime502's 28
// runtime APIs, ShieldApi at version 2 instead of 1 (an added
// carrier_dispatched method), and LendingRuntimeApi at version 2, neither of
// which is called here. Its metadata is runtime502's plus the Lending pallet,
// three SubtensorModule errors, eight SubtensorModule storage items (basket
// sell allowance, automatic miner burn and recycle, cumulative TAO emission)
// and Crowdloan.PreimageOwned, apart from the System Version constant; every
// consumed storage item, call, event and signed extension keeps runtime502's
// index and encoding. It is admitted as node-subtensor/506/3/1 at version4 and
// pinned in runtime506_metadata_test.go.
// Finney then enacted runtime507 (subtensor tag v507, c105acbe, published
// after the enactment: v506 with the spec version raised and set_children
// refusing an empty childkey update below the stake threshold; from block
// 9730747, 2026-12-15, :code hash 0x86a0dc0f). Its version reply declares
// runtime506's 29 runtime APIs at their versions, and its metadata is
// runtime506's byte for byte apart from the spec version in the System Version
// constant, so it is admitted as node-subtensor/507/3/1 at version4. Pinned in
// runtime507_metadata_test.go.
// Finney then enacted runtime508 (upstream tag v508 at 2ef149c0; from block
// 9737440, 2026-12-16, :code hash 0xfff89d91). Its version reply declares
// runtime507's 29 runtime APIs at their versions plus TaoRemovalRuntimeApi
// (0x35cd623a4e02bb0d) at version 1, which is not called here. Its metadata
// adds AdminUtils, Lending and SubtensorModule calls, events, errors and
// storage items and a Lending proxy type; every consumed storage item, call,
// event and signed extension keeps runtime507's index and encoding, so it is
// admitted as node-subtensor/508/3/1 at version4. Pinned in
// runtime508_metadata_test.go.
// Finney then enacted runtime509 (upstream tag v509 at 30a3d5cd; from block
// 9750433, 2026-12-18, :code hash 0x88e1ca4c, the BLAKE2b-256 of the release's
// srtool Wasm). It raises the declared SubnetInfoRuntimeApi from version4 to
// version5: it appends the unrelated get_credited_flow, get_all_credited_flow,
// get_emission_gate_info, get_all_emission_gate_info and get_flow_params and
// leaves every other method, get_selective_metagraph included, with its
// signature. The other 29 runtime APIs keep runtime508's versions and it keeps
// transaction version 3. Its metadata adds AdminUtils flow and price gate
// calls and events, SubtensorModule.add_stake_and_lock and flow storage, and
// two fields of the unconsumed PoolLiquidityTaxed event; every consumed
// storage item, call, event and signed extension keeps runtime508's index and
// encoding, so it is admitted as node-subtensor/509/3/1 at version5, the only
// identity version5 admits. Pinned in runtime509_metadata_test.go.
// Runtime600 (upstream tag v600 at e51a5410; proposed on Finney at block
// 9751532, 2026-12-18, and reviewed before it was enacted from the release's
// srtool Wasm, :code hash 0x334855c0) declares runtime509's 30 runtime APIs at
// their versions, SubnetInfoRuntimeApi version5 included, and its metadata is
// runtime509's byte for byte apart from the spec version in the System Version
// constant. v509..v600 ranks signed credited flow by the square root of the
// subnet TAO reserve, which is not read here. So version5 also admits
// node-subtensor/600/3/1. Pinned in runtime600_metadata_test.go.
// Finney then enacted runtime601 (upstream tag v601 at 26b0fa55; from block
// 9773892, 2026-12-21, :code hash 0xa98bc8fc, the release's srtool Wasm). Its
// version reply declares runtime600's 30 runtime APIs at their versions,
// SubnetInfoRuntimeApi version5 included. Its metadata adds the
// TransactionFeeParameters pallet and AdminUtils, Lending, Swap and
// SubtensorModule calls, events, errors and storage items, and appends the
// SubnetOwnerRemark rate-limit key; every consumed storage item, call, event
// and signed extension keeps runtime600's index and encoding. So version5 also
// admits node-subtensor/601/3/1. Pinned in runtime601_metadata_test.go.
// Runtime602 (upstream tag v602 at 2b776f21) was proposed on 2026-12-22 and is
// reviewed from the release's srtool Wasm, :code hash 0x2100c335. Its version
// reply declares runtime601's 30 runtime APIs, BetaBasketRuntimeApi raised to
// version6, SubnetInfoRuntimeApi still at version5. Its metadata adds the
// SubtensorModule redeem_basket call and the BasketRedeemed event; every
// consumed storage item, call, event and signed extension keeps runtime601's
// index and encoding. So version5 also admits node-subtensor/602/3/1. Pinned in
// runtime602_metadata_test.go.
// Finney then enacted runtime603 (upstream tag v603 at 8f13c444; from block
// 9816432, 2026-12-27, :code hash 0x7cedc492, the release's srtool Wasm). Its
// version reply is runtime602's with only the spec version raised, so all 30
// runtime APIs keep their versions, SubnetInfoRuntimeApi version5 included. Its
// metadata adds the AdminUtils sudo_set_flow_price_liquidity_k call, its event
// and the FlowPriceLiquidityK storage item; every consumed storage item, call,
// event and signed extension keeps runtime602's index and encoding. So version5
// also admits node-subtensor/603/3/1. Pinned in runtime603_metadata_test.go.
// Finney then enacted runtime604 (upstream tag v604 at c8bd005c; from block
// 9830527, 2026-12-29, :code hash 0xd64f4d42, the release's Wasm). Its version
// reply is runtime603's with only the spec version raised, so all 30 runtime
// APIs keep their versions, SubnetInfoRuntimeApi version5 included. Its metadata
// adds the coldkey-swap consent call, its event, error and storage item, and
// HashedAccounts RegistrationSponsor; every consumed storage item, call, event
// and signed extension keeps runtime603's index and encoding. So version5 also
// admits node-subtensor/604/3/1. Pinned in runtime604_metadata_test.go.
// Runtime605 (subtensor PR 3605, merged at 3b0401d0, 2026-12-29) is pre-admitted
// from upstream's development network, whose :code hash is 0x6a61bbb1, before
// Finney enacts it. Its version reply is runtime604's with only the spec version
// raised, so all 30 runtime APIs keep their versions, SubnetInfoRuntimeApi
// version5 included. Its metadata adds the AdminUtils
// sudo_set_max_subnet_emission_share call, its event and the
// MaxSubnetEmissionShare storage item; every consumed storage item, call, event
// and signed extension keeps runtime604's index and encoding. Its registration
// and commitment charges keep their price and only account the burned alpha
// differently, which is not read here. It is not reviewed against enacted code:
// the identity only lets the successor path read the enacted block's own
// metadata, which must still pass every consumed interface check
// (runtime_succession.go). So version5 also admits node-subtensor/605/3/1.
// Pinned in runtime605_metadata_test.go.
// Upstream then took 605 back before Finney enacted it: runtime606 and
// runtime607 (subtensor PR 3606 at 91c0a68b, 2026-12-30) follow 604. 606 turns
// proof-based post-quantum account migrations off; 607 also clears six bindings
// once. Neither changes a call, event, error, storage item, runtime API or
// signed extension: their version replies are runtime604's with only the spec
// version raised, and their metadata is runtime604's byte for byte apart from
// the spec version in the System Version constant. Both are pre-admitted from
// upstream's test network (:code hashes 0x42cd10f1 and 0xb6434495, those PR 3606
// names) as node-subtensor/606/3/1 and node-subtensor/607/3/1 at version5, on the
// same terms as 605. Pinned in runtime606_metadata_test.go and
// runtime607_metadata_test.go.
// Runtime608 (subtensor PR 3612, tag v608 at f07227d6, 2026-12-31) lets only root
// upload or instantiate Wasm contracts, which nothing here does. It changes no
// call, event, error, storage item, runtime API or signed extension: its version
// reply is runtime607's with only the spec version raised, and its metadata is
// runtime607's byte for byte apart from the spec version in the System Version
// constant. It is admitted from Finney's block 9844527, its first (:code hash
// 0x7e4ef57e, the one PR 3612 names), as node-subtensor/608/3/1 at version5.
// Pinned in runtime608_metadata_test.go.
// This exception grants no source or artifact authority: each caller still
// authenticates its exact block artifact and checks its consumed interfaces.
func validateProvisionalRuntimeApis(raw json.RawMessage) error {
	var version struct {
		Apis []json.RawMessage `json:"apis"`
	}
	if err := json.Unmarshal(raw, &version); err != nil {
		return err
	}
	found := false
	for _, encoded := range version.Apis {
		var pair []json.RawMessage
		if err := json.Unmarshal(encoded, &pair); err != nil || len(pair) != 2 {
			return errors.New("runtime API identity is malformed")
		}
		var id string
		if err := json.Unmarshal(pair[0], &id); err != nil {
			return err
		}
		if id != "0x8375104b299b74c5" {
			continue
		}
		value, err := decodeRuntimeVersionUint("SubnetInfoRuntimeApi", pair[1], 32)
		if found || err != nil || value != 2 && value != 3 && value != 4 && value != 5 {
			return errors.New("consumed SubnetInfoRuntimeApi is not version2, reviewed runtime481/482/483/484/486/488/490/491/492/493/494/495/497 version3 or reviewed runtime498/499/500/501/502/506/507/508 or pre-admitted runtime503/504/505 version4 or reviewed runtime509/600/601/602/603/604 or pre-admitted runtime605/606/607 or reviewed runtime608 version5")
		}
		if value == 3 {
			identity, err := DecodeRuntimeVersionIdentity(raw)
			if err != nil || identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 481, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 482, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 483, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 484, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 486, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 488, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 490, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 491, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 492, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 493, TransactionVersion: 1, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1}) {
				return errors.Join(errors.New("consumed SubnetInfoRuntimeApi version3 requires the reviewed node-subtensor/481/1/1 or node-subtensor/482/1/1 or node-subtensor/483/1/1 or node-subtensor/484/1/1 or node-subtensor/486/1/1 or node-subtensor/488/1/1 or node-subtensor/490/1/1 or node-subtensor/491/1/1 or node-subtensor/492/1/1 or node-subtensor/493/1/1 or node-subtensor/494/2/1 or node-subtensor/495/2/1 or node-subtensor/497/2/1 tuple"), err)
			}
		}
		if value == 4 {
			identity, err := DecodeRuntimeVersionIdentity(raw)
			if err != nil || identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 503, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 1}) {
				return errors.Join(errors.New("consumed SubnetInfoRuntimeApi version4 requires the reviewed node-subtensor/498/2/1 or node-subtensor/499/2/1 or node-subtensor/500/3/1 or node-subtensor/501/3/1 or node-subtensor/502/3/1 or node-subtensor/503/3/1 or node-subtensor/504/3/1 or node-subtensor/505/3/1 or node-subtensor/506/3/1 or node-subtensor/507/3/1 or node-subtensor/508/3/1 tuple"), err)
			}
		}
		if value == 5 {
			identity, err := DecodeRuntimeVersionIdentity(raw)
			if err != nil || identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 604, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 607, TransactionVersion: 3, StateVersion: 1}) && identity != (RuntimeVersionIdentity{SpecName: "node-subtensor", SpecVersion: 608, TransactionVersion: 3, StateVersion: 1}) {
				return errors.Join(errors.New("consumed SubnetInfoRuntimeApi version5 requires the reviewed node-subtensor/509/3/1, node-subtensor/600/3/1, node-subtensor/601/3/1, node-subtensor/602/3/1, node-subtensor/603/3/1, node-subtensor/604/3/1, node-subtensor/605/3/1, node-subtensor/606/3/1, node-subtensor/607/3/1 or node-subtensor/608/3/1 tuple"), err)
			}
		}
		found = true
	}
	if !found {
		return errors.New("consumed SubnetInfoRuntimeApi is absent")
	}
	return nil
}
