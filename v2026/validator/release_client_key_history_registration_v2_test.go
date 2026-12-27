//go:build linux || darwin

package validator

import (
	"encoding/json"
	"testing"

	"github.com/urfoundation/sn/v2026/protocol"
)

// Registration v2 histories as the operator serves them: v1 generations, the
// one v1 -> v2 step re-stating the v1 head, then v2 generations. withheld
// drops the v1 generations from the served census, as the server does once it
// serves v2 only; observed, when not zero, overrides the generation the
// observation names.
func releaseClientKeyTestResponseV2(t testing.TB, deployment string, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, v1Keys, v2Keys [][32]byte, withheld bool, observed uint64) []byte {
	t.Helper()
	key := releaseClientKeyTestSigner(t, "12")
	response := protocol.ClientKeyHistoryResponse{}
	var prior *protocol.ClientKeyHistoryRegistration
	var head protocol.ClientKeyHistoryRegistration
	add := func(registration protocol.ClientKeyHistoryRegistration, kind string, served bool) {
		t.Helper()
		if err := registration.Follows(prior); err != nil {
			t.Fatal(err)
		}
		encoded, err := registration.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if served {
			response.History = append(response.History, releaseClientKeyTestEnvelope(t, domain, deployment, kind, encoded))
		}
		head = registration
		prior = &head
	}
	previous := func() [32]byte {
		t.Helper()
		if prior == nil {
			return [32]byte{}
		}
		hash, err := prior.ContentHash()
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	generation := uint64(0)
	for _, publicKey := range v1Keys {
		generation++
		next := protocol.ClientKeyRegistration{Domain: domain, ClientID: request.ClientID, NetworkID: [16]byte{0x77}, Generation: generation, Present: publicKey != ([32]byte{}), PublicKey: publicKey, PreviousHash: previous(), EffectiveBoundary: request.DecisionBoundary}
		if err := protocol.SignClientKeyRegistration(&next, key); err != nil {
			t.Fatal(err)
		}
		add(next.AsHistory(), protocol.ClientKeyRegistrationEvidenceKind, !withheld)
	}
	if len(v1Keys) != 0 {
		generation++
		step := protocol.ClientKeyRegistrationV2{Domain: domain, ClientID: request.ClientID, Generation: generation, Present: head.Present(), PublicKey: head.PublicKey(), PreviousHash: previous(), EffectiveBoundary: request.DecisionBoundary}
		if err := protocol.SignClientKeyRegistrationV2(&step, key); err != nil {
			t.Fatal(err)
		}
		add(step.AsHistory(), protocol.ClientKeyRegistrationV2EvidenceKind, true)
	}
	for _, publicKey := range v2Keys {
		generation++
		next := protocol.ClientKeyRegistrationV2{Domain: domain, ClientID: request.ClientID, Generation: generation, Present: publicKey != ([32]byte{}), PublicKey: publicKey, PreviousHash: previous(), EffectiveBoundary: request.DecisionBoundary}
		if err := protocol.SignClientKeyRegistrationV2(&next, key); err != nil {
			t.Fatal(err)
		}
		add(next.AsHistory(), protocol.ClientKeyRegistrationV2EvidenceKind, true)
	}
	hash, err := head.ContentHash()
	if err != nil {
		t.Fatal(err)
	}
	if observed == 0 {
		observed = head.Generation()
	}
	observation := protocol.ClientKeyObservation{Domain: domain, ClientID: request.ClientID, Generation: observed, RegistrationHash: hash, Request: request}
	if err := protocol.SignClientKeyObservation(&observation, key); err != nil {
		t.Fatal(err)
	}
	encoded, err := observation.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	response.Observation = releaseClientKeyTestEnvelope(t, domain, deployment, protocol.ClientKeyObservationEvidenceKind, encoded)
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

const releaseClientKeyRegistrationV2TestResponseBytes = 64 * 1024

// A validator reads every history shape registration v2 serves, and measures
// the head's key whichever schema states it.
func TestReleaseClientKeyCaptureV2ReadsRegistrationV2Histories(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		v1Keys     [][32]byte
		v2Keys     [][32]byte
		withheld   bool
		generation uint64
		key        [32]byte
		served     int
	}{
		{name: "first registered under v2", v2Keys: [][32]byte{{0x31}}, generation: 1, key: [32]byte{0x31}, served: 1},
		{name: "v1 then the step", v1Keys: [][32]byte{{0x31}, {0x32}}, generation: 3, key: [32]byte{0x32}, served: 3},
		{name: "served from the step", v1Keys: [][32]byte{{0x31}, {0x32}}, v2Keys: [][32]byte{{0x33}}, withheld: true, generation: 4, key: [32]byte{0x33}, served: 2},
		{name: "served from the step of a withdrawn key", v1Keys: [][32]byte{{0x31}, {}}, v2Keys: [][32]byte{{0x34}}, withheld: true, generation: 4, key: [32]byte{0x34}, served: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newReleaseClientKeyAuthorityV2TestFixture(t)
			ctx, owner := fixture.owner(t, t.Context(), 4*1024*1024)
			encoded := releaseClientKeyTestResponseV2(t, fixture.cfg.DeploymentID, fixture.domain, fixture.request, test.v1Keys, test.v2Keys, test.withheld, 0)
			response, err := protocol.DecodeClientKeyHistoryResponse(encoded, releaseClientKeyRegistrationV2TestResponseBytes)
			if err != nil || len(response.History) != test.served {
				t.Fatalf("served %d generations, want %d: %v", len(response.History), test.served, err)
			}
			head, err := verifyReleaseClientKeyCaptureV2(ctx, fixture.chain, encoded, releaseClientKeyRegistrationV2TestResponseBytes, fixture.domain, fixture.request, false)
			if err != nil || head.Version() != 2 || head.Generation() != test.generation || head.PublicKey() != test.key || releaseCapturedLocalClientKeyV2(head) != releaseHex32(test.key) {
				t.Fatalf("head version %d generation %d: %v", head.Version(), head.Generation(), err)
			}
			if err := owner.finish(nil); err != nil {
				t.Fatal(err)
			}
			queries, err := releaseClientKeyBatchV2Queries(t.Context(), releaseClientKeyCapturedV2Response{encoded: encoded, maximum: releaseClientKeyRegistrationV2TestResponseBytes, domain: fixture.domain, request: fixture.request}, false)
			if err != nil || len(queries) == 0 {
				t.Fatalf("the batch source refused a registration v2 history: %v", err)
			}
		})
	}
}

// A served history keeps its first generation unless the v2 step starts it,
// and its head is the generation the observation names.
func TestReleaseClientKeyCaptureV2RefusesRegistrationV2HistoriesWithoutTheirStart(t *testing.T) {
	t.Parallel()
	fixture := newReleaseClientKeyAuthorityV2TestFixture(t)
	ctx, owner := fixture.owner(t, t.Context(), 4*1024*1024)
	t.Cleanup(func() { _ = owner.finish(nil) })
	source := func(encoded []byte) releaseClientKeyCapturedV2Response {
		return releaseClientKeyCapturedV2Response{encoded: encoded, maximum: releaseClientKeyRegistrationV2TestResponseBytes, domain: fixture.domain, request: fixture.request}
	}

	// a v1 history served without generation one
	v1 := releaseClientKeyTestResponseV2(t, fixture.cfg.DeploymentID, fixture.domain, fixture.request, [][32]byte{{0x31}, {0x32}}, nil, false, 0)
	response, err := protocol.DecodeClientKeyHistoryResponse(v1, releaseClientKeyRegistrationV2TestResponseBytes)
	if err != nil {
		t.Fatal(err)
	}
	response.History = response.History[1:]
	suffix, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := verifyReleaseClientKeyCaptureV2(ctx, fixture.chain, suffix, releaseClientKeyRegistrationV2TestResponseBytes, fixture.domain, fixture.request, false); err == nil || head != (protocol.ClientKeyHistoryRegistration{}) {
		t.Fatal("a v1 history served from generation two verified")
	}
	if _, err := releaseClientKeyBatchV2Queries(t.Context(), source(suffix), false); err == nil {
		t.Fatal("the batch source read a v1 history served from generation two")
	}

	// an observation of another generation than the served head
	moved := releaseClientKeyTestResponseV2(t, fixture.cfg.DeploymentID, fixture.domain, fixture.request, [][32]byte{{0x31}}, [][32]byte{{0x32}}, true, 4)
	if head, err := verifyReleaseClientKeyCaptureV2(ctx, fixture.chain, moved, releaseClientKeyRegistrationV2TestResponseBytes, fixture.domain, fixture.request, false); err == nil || head != (protocol.ClientKeyHistoryRegistration{}) {
		t.Fatal("an observation of another generation verified the served head")
	}
	if _, err := releaseClientKeyBatchV2Queries(t.Context(), source(moved), false); err == nil {
		t.Fatal("the batch source read an observation of another generation")
	}

	// a served history with a generation missing between the step and its head
	gap := releaseClientKeyTestResponseV2(t, fixture.cfg.DeploymentID, fixture.domain, fixture.request, [][32]byte{{0x31}}, [][32]byte{{0x32}, {0x33}}, true, 0)
	response, err = protocol.DecodeClientKeyHistoryResponse(gap, releaseClientKeyRegistrationV2TestResponseBytes)
	if err != nil || len(response.History) != 3 {
		t.Fatalf("served %d generations: %v", len(response.History), err)
	}
	response.History = append(response.History[:1], response.History[2:]...)
	gapped, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyReleaseClientKeyCaptureV2(ctx, fixture.chain, gapped, releaseClientKeyRegistrationV2TestResponseBytes, fixture.domain, fixture.request, false); err == nil {
		t.Fatal("a served history with a missing v2 generation verified")
	}
}
