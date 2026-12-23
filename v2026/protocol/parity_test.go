package protocol

// Parity of every signed consent with parity_reference_test.go: the exact bytes
// under the hash, the hash, the signature both ways, and the refusal of every
// changed signature.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/oasisprotocol/curve25519-voi/primitives/sr25519"

	sdkprotocol "github.com/urnetwork/sdk/v2026/sn/protocol"
)

const parityRounds = 60

func (self *parityRandom) fleetBinding(clientKey [32]byte, hotkey [32]byte) FleetBinding {
	from := self.uint(64) - 1
	return FleetBinding{
		ChainID: self.uint(64), Netuid: uint16(self.uint(16)), Coordinator: self.address(), FleetID: self.hash(), Hotkey: hotkey,
		ClientID: self.id(), ClientKey: clientKey, Generation: self.uint(64), ValidFromEpoch: from, ValidToEpoch: max(from, self.uint(64)),
		CommitmentHash: self.hash(),
	}
}

func parityBindingPayload(binding FleetBinding) []byte {
	return parityPacked("urnetwork/fleet-binding/v1", binding.ChainID, binding.Netuid, binding.Coordinator, binding.FleetID,
		binding.Hotkey, binding.ClientID, binding.ClientKey, binding.Generation, binding.ValidFromEpoch, binding.ValidToEpoch, binding.CommitmentHash)
}

func (self *parityRandom) fleetRevoke() FleetRevoke {
	return FleetRevoke{
		ChainID: self.uint(64), Netuid: uint16(self.uint(16)), Coordinator: self.address(), ClientID: self.id(),
		Generation: self.uint(64), EffectiveEpoch: self.uint(64),
	}
}

func parityRevokePayload(revoke FleetRevoke) []byte {
	return parityPacked("urnetwork/fleet-revoke/v1", revoke.ChainID, revoke.Netuid, revoke.Coordinator, revoke.ClientID,
		revoke.Generation, revoke.EffectiveEpoch)
}

// The fleet binding and revocation the coordinator checks on chain, signed by
// the client's ed25519 key and the hotkey, here and in the SDK's port.
func TestParityFleetConsents(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds {
		client, hotkeySeed := random.ed25519Key(t), random.hash()
		hotkey, err := sdkprotocol.FleetHotkeyPublicKey(hotkeySeed)
		if err != nil {
			t.Fatal(err)
		}
		binding := random.fleetBinding(client.public, hotkey)
		payload := parityBindingPayload(binding)
		if got, err := binding.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("payload of %+v: %x, %v; reference %x", binding, got, err, payload)
		}
		digest, err := binding.Digest()
		if err != nil || digest != parityKeccak(payload) {
			t.Fatalf("digest of %x: %x, %v; reference %x", payload, digest, err, parityKeccak(payload))
		}
		sdkBinding := sdkprotocol.FleetBinding(binding)
		if got, err := sdkBinding.Digest(); err != nil || got != crypto.Keccak256Hash(payload) {
			t.Fatalf("sdk digest of %x: %x, %v", payload, got, err)
		}
		signature, err := binding.SignClient(client.product)
		if err != nil {
			t.Fatal(err)
		}
		checkEd25519Parity(t, random, client, digest[:], signature, binding.VerifyClient)
		sdkSignature, err := sdkBinding.SignClient(client.product)
		if err != nil {
			t.Fatal(err)
		}
		checkEd25519Parity(t, random, client, digest[:], sdkSignature, sdkBinding.VerifyClient)
		hotkeySignature, err := sdkprotocol.SignFleetBindingWithHotkey(hotkeySeed, sdkBinding)
		if err != nil || !paritySr25519Verify(t, hotkey, digest[:], [64]byte(hotkeySignature)) {
			t.Fatalf("hotkey %x: curve25519-voi refuses the sdk's signature %x of %x, %v", hotkey, hotkeySignature, digest, err)
		}
		if !binding.VerifyHotkey(hotkeySignature) || !sdkBinding.VerifyHotkey(hotkeySignature) {
			t.Fatalf("hotkey %x: the sdk's signature of %x is refused", hotkey, digest)
		}
		if flipped := parityFlipped(random, hotkeySignature); binding.VerifyHotkey(flipped) || sdkBinding.VerifyHotkey(flipped) {
			t.Fatalf("hotkey %x: changed signature %x verifies", hotkey, flipped)
		}

		revoke := random.fleetRevoke()
		payload = parityRevokePayload(revoke)
		if got, err := revoke.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("payload of %+v: %x, %v; reference %x", revoke, got, err, payload)
		}
		digest, err = revoke.Digest()
		if err != nil || digest != parityKeccak(payload) {
			t.Fatalf("digest of %x: %x, %v", payload, digest, err)
		}
		if got, err := sdkprotocol.FleetRevoke(revoke).Digest(); err != nil || got != crypto.Keccak256Hash(payload) {
			t.Fatalf("sdk digest of %x: %x, %v", payload, got, err)
		}
		signature, err = revoke.SignClient(client.product)
		if err != nil {
			t.Fatal(err)
		}
		checkEd25519Parity(t, random, client, digest[:], signature, func(signature []byte) bool {
			return revoke.VerifyClient(client.public[:], signature)
		})
	}
}

// The committed fleet manifest: hex identities and members in client id order.
func TestParityFleetManifest(t *testing.T) {
	random := parityRandomForTest(t)
	prefixed := func(data []byte) string { return "0x" + hex.EncodeToString(data) }
	for range parityRounds {
		manifest := FleetManifest{
			Schema: FleetManifestSchema, ChainID: random.uint(64), Netuid: uint16(random.uint(16)), Coordinator: random.address(),
			FleetID: random.hash(), Hotkey: random.hash(), Generation: random.uint(64),
		}
		for range 1 + random.intn(6) {
			manifest.Members = append(manifest.Members, FleetMember{ClientID: random.id(), ClientKey: random.hash()})
		}
		members := []parityRaw{}
		taken := map[[16]byte]bool{}
		for range manifest.Members {
			var least *FleetMember
			for i := range manifest.Members {
				member := &manifest.Members[i]
				if !taken[member.ClientID] && (least == nil || bytes.Compare(member.ClientID[:], least.ClientID[:]) < 0) {
					least = member
				}
			}
			taken[least.ClientID] = true
			members = append(members, parityObject("client_id", prefixed(least.ClientID[:]), "client_key", prefixed(least.ClientKey[:])))
		}
		want := string(parityObject("schema", "urnetwork-fleet-manifest-v1", "chain_id", manifest.ChainID, "netuid", manifest.Netuid,
			"coordinator", prefixed(manifest.Coordinator[:]), "fleet_id", prefixed(manifest.FleetID[:]), "hotkey", prefixed(manifest.Hotkey[:]),
			"generation", manifest.Generation, "members", members))
		if got, err := manifest.Canonical(); err != nil || string(got) != want {
			t.Fatalf("manifest %s, %v; reference %s", got, err, want)
		}
		if got, err := manifest.CommitmentHash(); err != nil || got != sha256.Sum256([]byte(want)) {
			t.Fatalf("commitment of %s: %x, %v", want, got, err)
		}
		if _, err := ParseFleetManifest([]byte(want)); err != nil {
			t.Fatalf("reference manifest %s: %v", want, err)
		}
	}
}

// Checks one operator statement: the product's signature is decred's over the
// reference digest, its JSON is the reference text, and no changed signature
// verifies.
func checkOperatorStatementParity(t *testing.T, random *parityRandom, key paritySecp256k1Key, encoded []byte, digest [32]byte, signature [65]byte, err error,
	statement func(signature [65]byte) parityRaw, verify func(signature [65]byte) error) {
	t.Helper()
	if want := key.sign(digest); err != nil || signature != want {
		t.Fatalf("digest %x: signature %x, %v; decred %x", digest, signature, err, want)
	}
	if want := string(statement(signature)); string(encoded) != want {
		t.Fatalf("statement %s; reference %s", encoded, want)
	}
	if err := verify(signature); err != nil {
		t.Fatalf("digest %x: the signature of %s is refused: %v", digest, key.address, err)
	}
	for _, changed := range parityChangedSecp256k1(random, signature) {
		if verify(changed) == nil {
			t.Fatalf("digest %x: changed signature %x of %s verifies", digest, changed, key.address)
		}
	}
}

// The operator's secp256k1 statements about client keys.
func TestParityClientKeyStatements(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range parityRounds {
		key := random.secp256k1Key(t)
		domain := random.historyDomain()
		if got, err := domain.Digest(); err != nil || got != sha256.Sum256(append([]byte("urnetwork-operator-client-key-domain-v1\x00"), parityDomainPacked(domain)...)) {
			t.Fatalf("domain %+v: digest %x, %v", domain, got, err)
		}

		registration := ClientKeyRegistration{
			Domain: domain, ClientID: random.id(), NetworkID: random.id(), Generation: max(2, random.uint(64)), Present: i%2 == 0,
			PreviousHash: random.hash(), EffectiveBoundary: random.boundary(),
		}
		if registration.Present {
			registration.PublicKey = random.hash()
		}
		if i%3 == 0 {
			registration.Generation, registration.PreviousHash = 1, [32]byte{}
		}
		boundary := registration.EffectiveBoundary
		registrationV2 := ClientKeyRegistrationV2{
			Domain: domain, ClientID: registration.ClientID, Generation: registration.Generation, Present: registration.Present,
			PublicKey: registration.PublicKey, PreviousHash: registration.PreviousHash, EffectiveBoundary: boundary,
		}
		err := SignClientKeyRegistration(&registration, key.product)
		digest := sha256.Sum256(parityPacked("urnetwork-operator-client-key-registration-v1\x00", parityDomainPacked(domain), registration.ClientID,
			registration.NetworkID, registration.Generation, registration.Present, registration.PublicKey, registration.PreviousHash,
			boundary.Epoch, boundary.Block, boundary.Hash, key.address))
		encoded, bytesErr := registration.Bytes()
		checkOperatorStatementParity(t, random, key, encoded, digest, registration.Signature, errors.Join(err, bytesErr),
			func(signature [65]byte) parityRaw {
				return parityObject("schema", "urnetwork-operator-client-key-registration-v1", "domain", parityDomainObject(domain),
					"client_id", registration.ClientID, "network_id", registration.NetworkID, "generation", registration.Generation,
					"present", registration.Present, "public_key", registration.PublicKey, "previous_hash", registration.PreviousHash,
					"effective_boundary", parityBoundaryObject(boundary), "signer", key.address, "signature", signature)
			}, func(signature [65]byte) error {
				changed := registration
				changed.Signature = signature
				return changed.VerifySignature()
			})
		if got, err := registration.ContentHash(); err != nil || got != sha256.Sum256(encoded) {
			t.Fatalf("content hash of %s: %x, %v", encoded, got, err)
		}

		err = SignClientKeyRegistrationV2(&registrationV2, key.product)
		digest = sha256.Sum256(parityPacked("urnetwork-client-key-registration-v2\x00", parityDomainPacked(domain), registration.ClientID,
			registration.Generation, registration.Present, registration.PublicKey, registration.PreviousHash,
			boundary.Epoch, boundary.Block, boundary.Hash, key.address))
		encoded, bytesErr = registrationV2.Bytes()
		checkOperatorStatementParity(t, random, key, encoded, digest, registrationV2.Signature, errors.Join(err, bytesErr),
			func(signature [65]byte) parityRaw {
				return parityObject("schema", "urnetwork-client-key-registration-v2", "domain", parityDomainObject(domain),
					"client_id", registration.ClientID, "generation", registration.Generation,
					"present", registration.Present, "public_key", registration.PublicKey, "previous_hash", registration.PreviousHash,
					"effective_boundary", parityBoundaryObject(boundary), "signer", key.address, "signature", signature)
			}, func(signature [65]byte) error {
				changed := registrationV2
				changed.Signature = signature
				return changed.VerifySignature()
			})

		request := ClientKeyObservationRequest{
			ClientID: registration.ClientID, ValidatorHotkey: random.hash(), NativeBlock: random.uint(64), NativeHash: random.hash(),
			NativeEpoch: random.uint(64) - 1, DecisionBoundary: random.boundary(), Nonce: random.hash(),
		}
		observation := ClientKeyObservation{
			Domain: domain, ClientID: registration.ClientID, Generation: registration.Generation, RegistrationHash: random.hash(), Request: request,
		}
		err = SignClientKeyObservation(&observation, key.product)
		digest = sha256.Sum256(parityPacked("urnetwork-operator-client-key-observation-v1\x00", parityDomainPacked(domain), observation.ClientID,
			observation.Generation, observation.RegistrationHash, request.ClientID, request.ValidatorHotkey, request.NativeBlock, request.NativeHash,
			request.NativeEpoch, request.DecisionBoundary.Epoch, request.DecisionBoundary.Block, request.DecisionBoundary.Hash, request.Nonce, key.address))
		encoded, bytesErr = observation.Bytes()
		checkOperatorStatementParity(t, random, key, encoded, digest, observation.Signature, errors.Join(err, bytesErr),
			func(signature [65]byte) parityRaw {
				return parityObject("schema", "urnetwork-operator-client-key-observation-v1", "domain", parityDomainObject(domain),
					"client_id", observation.ClientID, "generation", observation.Generation, "registration_hash", observation.RegistrationHash,
					"request", parityObject("client_id", request.ClientID, "validator_hotkey", request.ValidatorHotkey, "native_block", request.NativeBlock,
						"native_hash", request.NativeHash, "native_epoch", request.NativeEpoch,
						"decision_boundary", parityBoundaryObject(request.DecisionBoundary), "nonce", request.Nonce),
					"signer", key.address, "signature", signature)
			}, func(signature [65]byte) error {
				changed := observation
				changed.Signature = signature
				return changed.VerifySignature()
			})
	}
}

// The validator's upload and class headers: a packed intent, its sha256 under
// the VPK's signature, and both in unpadded base64url.
func TestParityValidatorHeaders(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds {
		vpk := random.ed25519Key(t)
		upload := ValidatorAttemptUploadIntent{
			ActivationHash: random.hash(), VPK: vpk.public, ReplicaNoID: random.uint(64), SessionHash: random.hash(),
			Kind: byte(1 + random.intn(3)), ContentHash: random.hash(), Size: random.uint(53), NotAfter: random.uint(53),
		}
		payload := parityPacked("urnetwork/validator-attempt-upload/v1:POST:/sn/attempt-artifact\x00", upload.ActivationHash, upload.VPK,
			upload.ReplicaNoID, upload.SessionHash, upload.Kind, upload.ContentHash, upload.Size, upload.NotAfter)
		if got, err := upload.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("upload payload of %+v: %x, %v; reference %x", upload, got, err, payload)
		}
		header, err := upload.Sign(vpk.product)
		checkHeaderParity(t, random, vpk, payload, header, err, func(header string) bool {
			decoded, err := VerifyValidatorAttemptUploadHeader(header)
			return err == nil && decoded == upload
		})
		reservation := sha256.Sum256(parityPacked("urnetwork/validator-upload-object/v1\x00", upload.ActivationHash, upload.Kind, upload.ContentHash, upload.Size))
		if got, err := upload.ObjectReservationHash(); err != nil || got != reservation {
			t.Fatalf("reservation of %+v: %x, %v; reference %x", upload, got, err, reservation)
		}

		class := ValidatorClassIntent{
			ActivationHash: random.hash(), VPK: vpk.public, ReplicaNoID: random.uint(64), SessionHash: random.hash(), NotAfter: random.uint(53),
		}
		payload = parityPacked("urnetwork/validator-class/v1:POST:/sn/validator-class\x00", class.ActivationHash, class.VPK, class.ReplicaNoID,
			class.SessionHash, class.NotAfter)
		if got, err := class.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("class payload of %+v: %x, %v; reference %x", class, got, err, payload)
		}
		header, err = class.Sign(vpk.product)
		checkHeaderParity(t, random, vpk, payload, header, err, func(header string) bool {
			decoded, err := VerifyValidatorClassHeader(header)
			return err == nil && decoded == class
		})
	}
}

func checkHeaderParity(t *testing.T, random *parityRandom, vpk parityEd25519Key, payload []byte, header string, err error, verify func(header string) bool) {
	t.Helper()
	digest := sha256.Sum256(payload)
	encode := func(payload []byte, signature []byte) string {
		return base64.RawURLEncoding.EncodeToString(append(bytes.Clone(payload), signature...))
	}
	envelope, decodeErr := base64.RawURLEncoding.DecodeString(header)
	if err = errors.Join(err, decodeErr); err != nil || len(envelope) != len(payload)+64 || !bytes.Equal(envelope[:len(payload)], payload) {
		t.Fatalf("header %q, %v; reference payload %x", header, err, payload)
	}
	checkEd25519Parity(t, random, vpk, digest[:], envelope[len(payload):], func(signature []byte) bool { return verify(encode(payload, signature)) })
	if changed := encode(parityFlipped(random, payload), envelope[len(payload):]); verify(changed) {
		t.Fatalf("header %q verifies over a changed payload", changed)
	}
	if padded := header + "="; verify(padded) {
		t.Fatalf("padded header %q verifies", padded)
	}
}

// The validator's evidence activation and headers, signed by the VPK and by
// the hotkey, as STValidatorEvidence hashes them.
func TestParityValidatorEvidence(t *testing.T) {
	random := parityRandomForTest(t)
	for i := range parityRounds {
		vpk, hotkey := random.ed25519Key(t), random.sr25519Key(t)
		public := paritySr25519Public(t, hotkey)
		domain := ValidatorEvidenceActivationDomain{
			ChainID: random.uint(64), GenesisHash: random.hash(), Netuid: uint16(random.uint(16)), Coordinator: random.address(),
			SettlementVault: random.address(), DeploymentIDHash: random.hash(), PolicyHash: random.hash(), Epoch: random.uint(62) - 1,
		}
		activation := ValidatorEvidenceActivation{
			Domain: domain, Hotkey: public, NoID: random.uint(64), VPK: vpk.public, FirstSequence: 1, NativeBlock: random.uint(64),
			NativeHash: random.hash(), EVMBlock: random.uint(64), EVMHash: random.hash(),
		}
		if i%2 == 0 {
			activation.FirstSequence, activation.PriorRoot = 1+random.uint(63), random.hash()
		}
		payload := parityPacked("urnetwork/validator-evidence-activation/v1\x00", domain.ChainID, domain.GenesisHash, domain.Netuid, domain.Coordinator,
			domain.SettlementVault, domain.DeploymentIDHash, domain.PolicyHash, domain.Epoch, activation.Hotkey, activation.NoID, activation.VPK,
			activation.FirstSequence, activation.PriorRoot, activation.NativeBlock, activation.NativeHash, activation.EVMBlock, activation.EVMHash)
		if got, err := activation.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("activation payload of %+v: %x, %v; reference %x", activation, got, err, payload)
		}
		if got, err := DecodeValidatorEvidenceActivationPayload(payload); err != nil || got != activation {
			t.Fatalf("decoded %+v, %v; reference %+v", got, err, activation)
		}
		for _, changed := range [][]byte{payload[:len(payload)-1], append(bytes.Clone(payload), 0), nil} {
			if _, err := DecodeValidatorEvidenceActivationPayload(changed); err == nil {
				t.Fatalf("activation payload of %d bytes decodes", len(changed))
			}
		}
		activationHash := sha256.Sum256(payload)
		signature, err := activation.SignVPK(vpk.product)
		checkEvidenceParity(t, random, vpk, hotkey, activationHash, activation.Digest, signature, err, activation.VerifyVPK, activation.VerifyHotkey)

		header := ValidatorEvidenceHeader{
			Domain: ValidatorEvidenceDomain{
				ChainID: domain.ChainID, GenesisHash: domain.GenesisHash, Netuid: domain.Netuid, Coordinator: domain.Coordinator,
				SettlementVault: domain.SettlementVault, DeploymentIDHash: domain.DeploymentIDHash, PolicyHash: domain.PolicyHash,
				ActivationEpoch: domain.Epoch, ActivationHash: activationHash,
			},
			Hotkey: public, NoID: activation.NoID, Epoch: domain.Epoch + random.uint(62), Kind: 1, VPK: vpk.public,
			BoundaryBlock: random.uint(64), BoundaryHash: random.hash(), CensusHash: random.hash(), PayloadHash: random.hash(), PayloadBytes: random.uint(64),
		}
		if got, err := activation.EvidenceDomain(); err != nil || got != header.Domain {
			t.Fatalf("evidence domain %+v, %v; reference %+v", got, err, header.Domain)
		}
		// A terminal census has no subject; an audit hashes its coordinates.
		subjectHash := [32]byte{}
		if i%2 == 0 {
			header.Kind = 2
			header.Subject = ValidatorEvidenceSubject{ObservationEpoch: header.Epoch + random.uint(62), NativeEpoch: random.uint(64) - 1}
			subjectHash = sha256.Sum256(parityPacked("urnetwork/validator-evidence-audit-subject/v1\x00", header.Subject.ObservationEpoch, header.Subject.NativeEpoch))
		}
		if got, err := header.SubjectHash(); err != nil || got != subjectHash {
			t.Fatalf("subject of %+v: %x, %v; reference %x", header, got, err, subjectHash)
		}
		payload = parityPacked("urnetwork/validator-evidence-header/v1\x00", domain.ChainID, domain.GenesisHash, domain.Netuid, domain.Coordinator,
			domain.SettlementVault, domain.DeploymentIDHash, domain.PolicyHash, domain.Epoch, activationHash, header.Hotkey, header.NoID, header.Epoch,
			header.Kind, subjectHash, header.VPK, header.BoundaryBlock, header.BoundaryHash, header.CensusHash, header.PayloadHash, header.PayloadBytes)
		if got, err := header.Payload(); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("header payload of %+v: %x, %v; reference %x", header, got, err, payload)
		}
		slot := sha256.Sum256(parityPacked("urnetwork/validator-evidence-slot/v1\x00", domain.ChainID, domain.GenesisHash, domain.Netuid, domain.Coordinator,
			domain.SettlementVault, domain.DeploymentIDHash, header.Hotkey, header.NoID, header.Epoch, header.Kind, subjectHash))
		if got, err := header.SlotKey(); err != nil || got != slot {
			t.Fatalf("slot of %+v: %x, %v; reference %x", header, got, err, slot)
		}
		signature, err = header.SignVPK(vpk.product)
		checkEvidenceParity(t, random, vpk, hotkey, sha256.Sum256(payload), header.Digest, signature, err, header.VerifyVPK, header.VerifyHotkey)
	}
}

func checkEvidenceParity(t *testing.T, random *parityRandom, vpk parityEd25519Key, hotkey *sr25519.KeyPair, want [32]byte, digest func() ([32]byte, error),
	signature []byte, err error, verifyVpk func(signature []byte) bool, verifyHotkey func(signature []byte) bool) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := digest(); err != nil || got != want {
		t.Fatalf("digest %x, %v; reference %x", got, err, want)
	}
	checkEd25519Parity(t, random, vpk, want[:], signature, verifyVpk)
	hotkeySignature := paritySr25519Sign(t, hotkey, want[:])
	if !verifyHotkey(hotkeySignature[:]) {
		t.Fatalf("hotkey %x: the curve25519-voi signature %x of %x is refused", paritySr25519Public(t, hotkey), hotkeySignature, want)
	}
	for _, changed := range [][]byte{parityFlipped(random, hotkeySignature[:]), hotkeySignature[:63], nil, signature} {
		if verifyHotkey(changed) {
			t.Fatalf("hotkey %x: changed signature %x of %x verifies", paritySr25519Public(t, hotkey), changed, want)
		}
	}
}
