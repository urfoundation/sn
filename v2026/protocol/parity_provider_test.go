package protocol

// Parity of the provider originals: canonical JSON under ed25519 signatures,
// each behind its own domain prefix.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	voied25519 "github.com/oasisprotocol/curve25519-voi/primitives/ed25519"

	"github.com/urnetwork/connect/v2026"
)

func parityScopeObject(scope ProviderAttemptReceiptScope) parityRaw {
	return parityObject("profile", scope.Profile, "genesis_hash", scope.GenesisHash, "deployment_id", scope.DeploymentId,
		"deployment_key", scope.DeploymentKey, "policy_hash", scope.PolicyHash, "netuid", scope.Netuid, "no_id", scope.NoId)
}

// A request owner's closure of its own request, and the server's tombstone.
func TestParityProviderAttemptClosure(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds {
		owner, server := random.ed25519Key(t), random.ed25519Key(t)
		message := parityPacked(connect.VerifyCtx, byte(connect.VerifyMsgTypeSeed), owner.public, random.bytes(connect.VerifyNonceSize), byte(8))
		closure := ProviderAttemptRequestClosure{
			Schema: ProviderAttemptRequestCloseDomain,
			Scope: ProviderAttemptReceiptScope{
				Profile: "synthetic", GenesisHash: random.hash(), DeploymentId: fmt.Sprintf("parity-%d", random.uint(64)), DeploymentKey: "parity:1",
				PolicyHash: random.hash(), Netuid: random.uint(64), NoId: random.uint(64),
			},
			ClientId: connect.Id(random.id()), Message: message, RequestSignature: voied25519.Sign(owner.reference, message),
			CutHash: random.hash(), Epoch: random.uint(64) - 1, EndBlock: random.uint(64),
		}
		object := func(signature []byte) parityRaw {
			return parityObject("schema", "urnetwork-provider-attempt-request-close-v1\x00", "scope", parityScopeObject(closure.Scope),
				"client_id", closure.ClientId, "message", message, "request_signature", closure.RequestSignature, "cut_hash", closure.CutHash,
				"epoch", closure.Epoch, "end_block", closure.EndBlock, "signature", signature)
		}
		signed, err := SealProviderAttemptRequestClosure(t.Context(), closure, owner.product)
		if err != nil {
			t.Fatal(err)
		}
		signingBytes := []byte("urnetwork-provider-attempt-request-close-v1\x00" + string(object(nil)))
		checkEd25519Parity(t, random, owner, signingBytes, signed.Signature, func(signature []byte) bool {
			changed := *signed
			changed.Signature = signature
			return VerifyProviderAttemptRequestClosure(t.Context(), changed, closure.Scope) == nil
		})
		hash, err := signed.Hash()
		if want := sha256.Sum256([]byte(object(signed.Signature))); err != nil || hash != want {
			t.Fatalf("closure %+v: hash %x, %v; reference %x", signed, hash, err, want)
		}

		keyId := byte(random.intn(256))
		closed, err := SealProviderAttemptClosedUnreceived(t.Context(), *signed, keyId, server.product)
		body := []byte(parityObject("schema", "urnetwork-provider-attempt-closed-unreceived-v1\x00", "closure_hash", hash, "server_key_id", keyId))
		if err != nil || !bytes.Equal(closed.Body, body) {
			t.Fatalf("tombstone %+v, %v; reference %s", closed, err, body)
		}
		keys := map[byte]ed25519.PublicKey{keyId: server.public[:], keyId + 1: owner.public[:]}
		checkEd25519Parity(t, random, server, parityPacked("urnetwork-provider-attempt-closed-unreceived-v1\x00", body), closed.Signature, func(signature []byte) bool {
			return VerifyProviderAttemptClosedUnreceived(t.Context(), ProviderAttemptClosedUnreceived{Body: body, Signature: signature}, *signed, keys) == nil
		})

		// The server's receipt of a verification transition: any body under its prefix.
		receipt := ProviderAttemptReceipt{Body: random.bytes(1 + random.intn(300))}
		receiptBytes := parityPacked("urnetwork-verify-original-transition-v1\x00", receipt.Body)
		checkEd25519Parity(t, random, server, receiptBytes, ed25519.Sign(server.product, receiptBytes), func(signature []byte) bool {
			return VerifyProviderAttemptReceiptSignature(&ProviderAttemptReceipt{Body: receipt.Body, Signature: signature}, server.public[:])
		})
	}
}

// The deployment's signed census of validator owners and its hash chain.
func TestParityProviderAttemptRegistry(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds {
		signer := random.ed25519Key(t)
		domain := ProviderAttemptDomain{
			ChainId: random.uint(64), GenesisHash: random.hash(), Netuid: uint16(random.uint(16)), Coordinator: random.address(),
			SettlementVault: random.address(), DeploymentIdHash: random.hash(), PolicyHash: random.hash(),
		}
		expected := ProviderAttemptRegistryExpectation{Domain: domain, Signer: signer.public, MaxRevisions: 4, MaxOwners: 8, MaxOperatorLanes: 64, MaxBytes: 1 << 20}
		history := []ProviderAttemptRegistry{}
		previousHash, epoch := [32]byte{}, random.uint(32)
		for revision := range uint64(1 + random.intn(3)) {
			registry := ProviderAttemptRegistry{
				Schema: ProviderAttemptRegistrySchema, Domain: domain, Revision: revision, EffectiveEpoch: epoch + revision, PreviousHash: previousHash,
			}
			ownerObjects := []parityRaw{}
			hotkeys := make([][32]byte, 1+random.intn(5))
			for i := range hotkeys {
				hotkeys[i] = random.hash()
			}
			slices.SortFunc(hotkeys, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
			for _, hotkey := range hotkeys {
				noIds := []uint64{random.uint(62)}
				for range random.intn(4) {
					noIds = append(noIds, noIds[len(noIds)-1]+random.uint(60))
				}
				registry.Owners = append(registry.Owners, ProviderAttemptOwner{Hotkey: hotkey, NoIds: noIds})
				ownerObjects = append(ownerObjects, parityObject("hotkey", hotkey, "no_ids", noIds))
			}
			object := func(signature []byte) parityRaw {
				return parityObject("schema", "urnetwork-provider-attempt-registry-v1", "domain", parityObject("chain_id", domain.ChainId,
					"genesis_hash", domain.GenesisHash, "netuid", domain.Netuid, "coordinator", domain.Coordinator, "settlement_vault", domain.SettlementVault,
					"deployment_id_hash", domain.DeploymentIdHash, "policy_hash", domain.PolicyHash),
					"revision", registry.Revision, "effective_epoch", registry.EffectiveEpoch, "previous_hash", registry.PreviousHash,
					"owners", ownerObjects, "signature", signature)
			}
			sealed, err := SealProviderAttemptRegistry(t.Context(), registry, expected, signer.product)
			if err != nil {
				t.Fatal(err)
			}
			previousHash = sha256.Sum256([]byte(object(sealed.Signature)))
			if got, err := sealed.Hash(); err != nil || got != previousHash {
				t.Fatalf("registry %+v: hash %x, %v; reference %x", sealed, got, err, previousHash)
			}
			if revision == 0 {
				expected.RootHash = previousHash
			}
			history = append(history, *sealed)
			checkEd25519Parity(t, random, signer, []byte("urnetwork-provider-attempt-registry-v1\x00"+string(object(nil))), sealed.Signature, func(signature []byte) bool {
				changed := *sealed
				changed.Signature = signature
				hash, err := changed.Hash()
				if err != nil {
					t.Fatal(err)
				}
				// Pins a first revision to itself, so only the signature can refuse it.
				pinned := expected
				if pinned.RequiredHeadHash = hash; revision == 0 {
					pinned.RootHash = hash
				}
				_, err = VerifyProviderAttemptRegistry(t.Context(), append(history[:revision:revision], changed), math.MaxUint64, pinned)
				return err == nil
			})
		}
	}
}

// The admission receipts of provider work: each of the five bodies, absent
// optional fields left out, under the source's signature.
func TestParityProviderWorkReceipt(t *testing.T) {
	random := parityRandomForTest(t)
	uuid := func() string { return parityUuid(random.id()) }
	for i := range parityRounds {
		source := random.ed25519Key(t)
		receipt := ProviderWorkReceipt{DomainHash: random.hash(), SourceId: uuid(), Generation: uuid()}
		at, hash, hashB, count := int64(random.uint(62)), random.hash(), random.hash(), random.uint(62)
		idA, idB, idC, idD, idE := uuid(), uuid(), uuid(), uuid(), uuid()
		var name string
		var body parityRaw
		switch i % 7 {
		case 0:
			name = "session"
			receipt.Session = &ProviderWorkSessionEvent{ClientId: idA, NetworkId: idB, Sequence: 1, Kind: "baseline", ObservedAtUnixMicro: at}
			body = parityObject("client_id", idA, "network_id", idB, "sequence", 1, "previous_hash", [32]byte{}, "kind", "baseline", "observed_at_unix_micro", at)
		case 1:
			name = "session"
			directory := random.bytes(1 + random.intn(100))
			receipt.Session = &ProviderWorkSessionEvent{
				ClientId: idA, NetworkId: idB, ConnectionId: idC, Sequence: 2, PreviousHash: hash, Kind: "admit", ObservedAtUnixMicro: at, ExtenderId: idD,
				Extender: &ProviderWorkExtender{ExtenderId: idD, ClientId: idE, NetworkId: idB, PublicKey: hashB, DirectoryOriginal: directory},
			}
			body = parityObject("client_id", idA, "network_id", idB, "connection_id", idC, "sequence", 2, "previous_hash", hash, "kind", "admit",
				"observed_at_unix_micro", at, "extender_id", idD,
				"extender", parityObject("extender_id", idD, "client_id", idE, "network_id", idB, "public_key", hashB, "directory_original", directory))
		case 2:
			name = "session"
			receipt.Session = &ProviderWorkSessionEvent{
				ClientId: idA, NetworkId: idB, ConnectionId: idC, Sequence: 3, PreviousHash: hash, Kind: "retire", ObservedAtUnixMicro: at,
			}
			body = parityObject("client_id", idA, "network_id", idB, "connection_id", idC, "sequence", 3, "previous_hash", hash, "kind", "retire", "observed_at_unix_micro", at)
		case 3:
			name = "reservation"
			isSource := random.intn(2) == 0
			receipt.Reservation = &ProviderWorkReservation{
				ContractId: idE, SourceId: idA, SourceNetworkId: idB, DestinationId: idC, DestinationNetworkId: idD, CreatedAtUnixMicro: at, Capacity: count,
				RequestFrameHash: &hash, UsageOriginIsSource: &isSource,
				SourceHead:      ProviderWorkEndpointHead{ClientId: idA, NetworkId: idB},
				DestinationHead: ProviderWorkEndpointHead{ClientId: idC, NetworkId: idD, Sequence: 1, HeadHash: hashB},
			}
			body = parityObject("contract_id", idE, "source_id", idA, "source_network_id", idB, "destination_id", idC, "destination_network_id", idD,
				"created_at_unix_micro", at, "capacity", count, "request_frame_hash", hash, "usage_origin_is_source", isSource,
				"source_head", parityObject("client_id", idA, "network_id", idB, "sequence", 0, "head_hash", [32]byte{}),
				"destination_head", parityObject("client_id", idC, "network_id", idD, "sequence", 1, "head_hash", hashB), "complete", false)
		case 4:
			name = "stream"
			receipt.Stream = &ProviderWorkStreamCohort{
				StreamId: idA, OriginContractId: idB, SourceId: idC, DestinationId: idD, RequestFrameHash: hash, CreatedAtUnixMicro: at,
				Intermediaries: []ProviderWorkParticipant{{ClientId: idE, NetworkId: idA}, {ClientId: idB, NetworkId: idA}}[:random.intn(3)],
			}
			participants := []parityRaw{}
			for _, participant := range receipt.Stream.Intermediaries {
				participants = append(participants, parityObject("client_id", participant.ClientId, "network_id", participant.NetworkId))
			}
			body = parityObject("stream_id", idA, "origin_contract_id", idB, "source_id", idC, "destination_id", idD, "request_frame_hash", hash,
				"created_at_unix_micro", at, "intermediaries", participants)
		case 5:
			name = "outcome"
			receipt.Outcome = &ProviderWorkOutcome{
				ContractId: idA, ReservationHash: hash, StreamHash: hashB, ClosedAtUnixMicro: at, Outcome: "settled", SourceBytes: count,
				DestinationBytes: math.MaxInt64, Capacity: 0, SourceComplete: true,
			}
			body = parityObject("contract_id", idA, "reservation_hash", hash, "stream_hash", hashB, "closed_at_unix_micro", at, "outcome", "settled",
				"source_bytes", count, "destination_bytes", uint64(9223372036854775807), "capacity", 0, "source_complete", true, "destination_complete", false)
		case 6:
			name = "open"
			receipt.Open = &ProviderWorkOpenObservation{
				ContractId: idA, ReservationHash: hash, Epoch: count - 1, Block: count, BlockHash: hashB, BoundaryUnixMicro: at, ObservedAtUnixMicro: at + 5,
			}
			body = parityObject("contract_id", idA, "reservation_hash", hash, "epoch", count-1, "block", count, "block_hash", hashB,
				"boundary_unix_micro", at, "observed_at_unix_micro", at+5)
		}
		object := func(signature [64]byte) []byte {
			return []byte(parityObject("schema", "urnetwork-provider-work-admission-v1", "domain_hash", receipt.DomainHash, "source_id", receipt.SourceId,
				"generation", receipt.Generation, "public_key", source.public, name, body, "signature", signature))
		}
		signed, err := SignProviderWorkReceipt(t.Context(), receipt, source.product)
		if err != nil {
			t.Fatalf("%s: %v", object([64]byte{}), err)
		}
		// The signature covers the receipt with a zero signature in its place.
		checkEd25519Parity(t, random, source, object([64]byte{}), signed.Signature[:], func(signature []byte) bool {
			changed := signed
			changed.Signature = [64]byte{}
			return copy(changed.Signature[:], signature) == len(signature) && len(signature) == 64 && changed.Verify(t.Context()) == nil
		})
		original := object(signed.Signature)
		if got, err := signed.Bytes(t.Context()); err != nil || !bytes.Equal(got, original) {
			t.Fatalf("receipt %s, %v; reference %s", got, err, original)
		}
		if got, err := signed.ContentHash(t.Context()); err != nil || got != sha256.Sum256(original) {
			t.Fatalf("content hash of %s: %x, %v", original, got, err)
		}
		if _, err := DecodeProviderWorkReceipt(t.Context(), original); err != nil {
			t.Fatalf("reference receipt %s: %v", original, err)
		}
		if _, err := DecodeProviderWorkReceipt(t.Context(), append(bytes.Clone(original), ' ')); !errors.Is(err, ErrProviderWorkIntegrity) {
			t.Fatalf("receipt with a trailing space: %v", err)
		}
	}
}
