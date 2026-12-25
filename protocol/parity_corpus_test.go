package protocol

// A committed corpus of fleet consents for the SDK's port, whose module links
// neither go-ethereum nor curve25519-voi. The reference computes every value,
// so the SDK is checked against those libraries and not against this package.
//
// Run `go test ./protocol -run TestParityCorpus -update-parity` to rewrite it,
// then copy it to the SDK's sn/protocol/testdata.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	voied25519 "github.com/oasisprotocol/curve25519-voi/primitives/ed25519"
	"github.com/oasisprotocol/curve25519-voi/primitives/sr25519"
)

var updateParity = flag.Bool("update-parity", false, "rewrite "+parityCorpusPath)

const (
	parityCorpusPath = "testdata/fleet_consent_parity_corpus.json"
	// The corpus comes from this fixed label, so it regenerates byte for byte.
	parityCorpusSeed = "urnetwork/sn/fleet consent parity corpus v1"
)

// Byte fields are hex. Seeds are synthetic and belong to this corpus only.
type parityCorpus struct {
	Bindings []parityCorpusBinding `json:"bindings"`
	Revokes  []parityCorpusRevoke  `json:"revokes"`
}

type parityCorpusBinding struct {
	ChainId         uint64 `json:"chain_id"`
	Netuid          uint16 `json:"netuid"`
	Coordinator     string `json:"coordinator"`
	FleetId         string `json:"fleet_id"`
	HotkeySeed      string `json:"hotkey_seed"`
	Hotkey          string `json:"hotkey"`
	ClientId        string `json:"client_id"`
	ClientSeed      string `json:"client_seed"`
	ClientKey       string `json:"client_key"`
	Generation      uint64 `json:"generation"`
	ValidFromEpoch  uint64 `json:"valid_from_epoch"`
	ValidToEpoch    uint64 `json:"valid_to_epoch"`
	CommitmentHash  string `json:"commitment_hash"`
	Payload         string `json:"payload"`
	Digest          string `json:"digest"`
	ClientSignature string `json:"client_signature"`
	HotkeySignature string `json:"hotkey_signature"`
}

type parityCorpusRevoke struct {
	ChainId         uint64 `json:"chain_id"`
	Netuid          uint16 `json:"netuid"`
	Coordinator     string `json:"coordinator"`
	ClientId        string `json:"client_id"`
	ClientSeed      string `json:"client_seed"`
	Generation      uint64 `json:"generation"`
	EffectiveEpoch  uint64 `json:"effective_epoch"`
	Payload         string `json:"payload"`
	Digest          string `json:"digest"`
	ClientSignature string `json:"client_signature"`
}

func buildParityCorpus(t *testing.T) parityCorpus {
	t.Helper()
	random := newParityRandom(parityCorpusSeed)
	signSr25519 := func(key *sr25519.KeyPair, message []byte) []byte {
		// The nonce comes from the seeded source, for a reproducible file.
		signature, err := key.Sign(random.source, sr25519.NewSigningContext([]byte("substrate")).NewTranscriptBytes(message))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := signature.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	corpus := parityCorpus{}
	for range 16 {
		hotkeySeed, clientSeed := random.hash(), random.hash()
		hotkey, client := parityKeyFromSeed(t, hotkeySeed), voied25519.NewKeyFromSeed(clientSeed[:])
		binding := random.fleetBinding([32]byte(client[32:]), paritySr25519Public(t, hotkey))
		payload := parityBindingPayload(binding)
		digest := crypto.Keccak256(payload)
		corpus.Bindings = append(corpus.Bindings, parityCorpusBinding{
			ChainId: binding.ChainID, Netuid: binding.Netuid, Coordinator: hex.EncodeToString(binding.Coordinator[:]),
			FleetId: hex.EncodeToString(binding.FleetID[:]), HotkeySeed: hex.EncodeToString(hotkeySeed[:]), Hotkey: hex.EncodeToString(binding.Hotkey[:]),
			ClientId: hex.EncodeToString(binding.ClientID[:]), ClientSeed: hex.EncodeToString(clientSeed[:]), ClientKey: hex.EncodeToString(binding.ClientKey[:]),
			Generation: binding.Generation, ValidFromEpoch: binding.ValidFromEpoch, ValidToEpoch: binding.ValidToEpoch,
			CommitmentHash: hex.EncodeToString(binding.CommitmentHash[:]), Payload: hex.EncodeToString(payload), Digest: hex.EncodeToString(digest),
			ClientSignature: hex.EncodeToString(voied25519.Sign(client, digest)), HotkeySignature: hex.EncodeToString(signSr25519(hotkey, digest)),
		})

		revoke := random.fleetRevoke()
		payload = parityRevokePayload(revoke)
		digest = crypto.Keccak256(payload)
		corpus.Revokes = append(corpus.Revokes, parityCorpusRevoke{
			ChainId: revoke.ChainID, Netuid: revoke.Netuid, Coordinator: hex.EncodeToString(revoke.Coordinator[:]), ClientId: hex.EncodeToString(revoke.ClientID[:]),
			ClientSeed: hex.EncodeToString(clientSeed[:]), Generation: revoke.Generation, EffectiveEpoch: revoke.EffectiveEpoch,
			Payload: hex.EncodeToString(payload), Digest: hex.EncodeToString(digest), ClientSignature: hex.EncodeToString(voied25519.Sign(client, digest)),
		})
	}
	return corpus
}

func TestParityCorpus(t *testing.T) {
	corpus := buildParityCorpus(t)
	got, err := json.MarshalIndent(corpus, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *updateParity {
		if err := os.WriteFile(parityCorpusPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(parityCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the reference no longer gives %s", parityCorpusPath)
	}
}
