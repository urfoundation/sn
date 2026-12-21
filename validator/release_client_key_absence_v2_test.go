//go:build linux || darwin

package validator

// A bound provider its network removed has no current key at the operator:
// the operator serves no history for it and the public current key read says
// none. Before signed absences existed, the operator could only refuse such a
// member, and every steering pass of the epoch failed on it. These controls
// serve the operator's signed absence for one bound provider, through the real
// batch reader, capture custody, collector and historical verifier, and
// require the provider to be scored exactly as an unbound one, its row to keep
// the absence capture's hash, and every verifier to refuse an absence that a
// current key, another request, another domain or another signer contradicts.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/protocol"
	"github.com/urnetwork/connect"
)

// The fixed synthetic observation time of the absences below, unix seconds.
const releaseClientKeyAbsenceTestObservedAt = uint64(1766300600)

// One operator-signed no-current-key capture for the exact request, wrapped as
// the server publishes it. The signer is the fixture's operator root unless
// the caller names another test owner.
func releaseClientKeyTestAbsenceResponse(t testing.TB, deployment string, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, signer string) []byte {
	t.Helper()
	return releaseClientKeyTestReasonResponse(t, deployment, domain, request, signer, protocol.ClientKeyAbsenceNoCurrentKey)
}

// The operator's signed capture under any reason a client has no served
// history: an absence, or an unserved statement of a client that has a key.
func releaseClientKeyTestReasonResponse(t testing.TB, deployment string, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, signer string, reason string) []byte {
	t.Helper()
	if reason == protocol.ClientKeyUnservedHistoryTooLarge || reason == protocol.ClientKeyUnservedNoServedHistory {
		unserved := protocol.ClientKeyUnservedObservation{Domain: domain, ClientID: request.ClientID, Reason: reason, ObservedAt: releaseClientKeyAbsenceTestObservedAt, Request: request}
		if err := protocol.SignClientKeyUnservedObservation(&unserved, releaseClientKeyTestSigner(t, signer)); err != nil {
			t.Fatal(err)
		}
		encoded, err := unserved.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(protocol.ClientKeyUnservedResponse{Unserved: releaseClientKeyTestEnvelope(t, domain, deployment, protocol.ClientKeyUnservedEvidenceKind, encoded)})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	absence := protocol.ClientKeyAbsenceObservation{Domain: domain, ClientID: request.ClientID, Reason: reason, ObservedAt: releaseClientKeyAbsenceTestObservedAt, Request: request}
	if err := protocol.SignClientKeyAbsenceObservation(&absence, releaseClientKeyTestSigner(t, signer)); err != nil {
		t.Fatal(err)
	}
	encoded, err := absence.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(protocol.ClientKeyAbsenceResponse{Absence: releaseClientKeyTestEnvelope(t, domain, deployment, protocol.ClientKeyAbsenceEvidenceKind, encoded)})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// A reader of a batch operator whose member function answers each request with
// a history (releaseClientKeyTestResponse) or a statement of why there is none.
func newReleaseClientKeyAbsenceTestReader(t testing.TB, cfg *ReleaseConfig, noID uint64, member func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte) *HTTPClientKeyHistoryReader {
	t.Helper()
	return newReleaseClientKeyMembersTestReader(t, cfg, noID, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, _ int) []byte {
		return member(domain, request)
	})
}

// The member function also has the number of clients in the request's batch.
func newReleaseClientKeyMembersTestReader(t testing.TB, cfg *ReleaseConfig, noID uint64, member func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, clients int) []byte) *HTTPClientKeyHistoryReader {
	t.Helper()
	owned := *cfg
	domain := protocol.ClientKeyHistoryDomain{ChainID: owned.ChainID, GenesisHash: common.HexToHash(owned.GenesisHash), Netuid: owned.Netuid, Coordinator: common.HexToAddress(owned.Coordinator), SettlementVault: common.HexToAddress(owned.SettlementVault), DeploymentIDHash: sha256.Sum256([]byte(owned.DeploymentID)), PolicyHash: common.HexToHash(owned.PolicyHash), NoID: noID}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if r.Method != http.MethodPost || r.URL.Path != "/sn/client-key/observations" || r.Header.Get("Authorization") != "Bearer client-key-test" || r.Header.Get(protocol.ClientKeyObservationMembersHeader) != protocol.ClientKeyObservationMembersV1 {
			http.Error(w, "invalid capture", 400)
			return
		}
		encoded, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxClientKeyObservationBatchRequestBytes+1))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		batch, err := protocol.DecodeClientKeyObservationBatchRequest(encoded)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		response := protocol.ClientKeyObservationBatchResponse{Responses: make([]json.RawMessage, len(batch.Requests))}
		for index, request := range batch.Requests {
			response.Responses[index] = member(domain, request, len(batch.Requests))
		}
		body, err := json.Marshal(response)
		if err != nil || uint64(len(body)) > batch.MaximumResponseBytes {
			http.Error(w, "excessive fixture batch", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(endpoint.Close)
	reader, err := NewHTTPClientKeyHistoryReader(endpoint.URL, func() string { return "client-key-test" })
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

// Serves the operator's signed absence for absentId and the fixture history
// for every other member; the public current key read says none for absentId.
func releaseClientKeyAbsenceTestRemove(t testing.TB, fixture *releaseHeadV2TestFixture, noID uint64, absentId connect.Id) {
	t.Helper()
	measurement := fixture.steerer.contexts[noID]
	reader := newReleaseClientKeyAbsenceTestReader(t, fixture.steerer.cfg, noID, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
		if connect.Id(request.ClientID) == absentId {
			return releaseClientKeyTestAbsenceResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, "12")
		}
		return releaseClientKeyTestResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
	})
	measurement.ClientKeyHistory = reader
	lookup := measurement.ClientKey
	measurement.ClientKey = func(clientId connect.Id) ([32]byte, bool, error) {
		if clientId == absentId {
			return [32]byte{}, false, nil
		}
		return lookup(clientId)
	}
}

// End to end: a bound provider its network removed. Steering
// must continue, record the operator's signed absence as the row's capture
// with a zero local key, score the provider exactly as unbound, and seal an
// artifact the verifier replays to the same decision from retained bytes.
func TestReleaseHeadV2RemovedBoundClientSignedAbsenceScoresProviderAsUnbound(t *testing.T) {
	t.Parallel()
	fixture := newReleaseHeadV2TestFixture(t, 15)
	index, victimId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
	oracle := releaseKeyMismatchTestUnboundOracle(t, fixture.measurement, index)
	releaseClientKeyAbsenceTestRemove(t, fixture, 9, victimId)
	result, err := fixture.gather(t.Context(), fixture.options(t))
	if err != nil {
		t.Fatalf("a removed bound client failed the steering attempt: %v", err)
	}
	row := result.Bindings[index]
	if result.Bound[9][victimId] || !row.Active || row.LocalClientKey != releaseHex32([32]byte{}) || row.ClientKeyObservationHash == "" {
		t.Fatalf("the removed client's binding still counted or lost its signed absence: %+v", row)
	}
	if !reflect.DeepEqual(result.Weights, oracle.want.SelectedHead) || !reflect.DeepEqual(result.Bound, oracle.want.BoundProviders) || !reflect.DeepEqual(result.StaleBindings, oracle.want.StaleBindings) || !reflect.DeepEqual(result.HeadEMA, oracle.artifact.HeadEMA) {
		t.Fatal("the removed client was not scored exactly as an unbound provider")
	}
	matched := 0
	for _, binding := range result.Bindings {
		clientId, err := connect.ParseId(binding.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		if binding.Active && clientId != victimId {
			if !result.Bound[binding.NoID][clientId] || binding.ClientKeyObservationHash == "" {
				t.Fatalf("sibling binding %s lost its membership or capture", binding.ClientID)
			}
			matched++
		}
	}
	if matched == 0 {
		t.Fatal("no sibling binding remained to show that the batch's other members still count")
	}
	// Retained bytes alone: no credential, so no new signed statement.
	for _, owner := range fixture.steerer.contexts {
		owner.ClientKeyHistory.byJwt = func() string { return "" }
	}
	rows := releaseClientKeyAbsenceTestRetainedRows(t, fixture)
	if !reflect.DeepEqual(rows, result.Bindings) {
		t.Fatal("collector rows differ from the independently observed chain rows and retained captures")
	}
	artifact := cloneReleaseMeasurementArtifact(t, fixture.measurement.artifact)
	artifact.Inputs, artifact.Bindings, artifact.HeadEMA = result.Inputs, result.Bindings, result.HeadEMA
	encoded, hash, err := SealReleaseMeasurementArtifactV2(t.Context(), artifact, releaseKeyMismatchTestOptions(t, fixture.measurement, rows))
	if err != nil || hash != ReleaseMeasurementContentHash(encoded) {
		t.Fatalf("the collector's artifact did not seal: %v", err)
	}
	_, verified, err := DecodeReleaseMeasurementArtifactV2(t.Context(), encoded, releaseKeyMismatchTestOptions(t, fixture.measurement, rows))
	if err != nil || !reflect.DeepEqual(verified.Decision, oracle.want) {
		t.Fatalf("the verifier did not reproduce the collector's unbound decision: %v", err)
	}
	fixture.assertNoEMACommit(t)
}

// releaseKeyMismatchTestRetainedRows for captures of either form: each active
// row's local key comes only from its retained signed capture.
func releaseClientKeyAbsenceTestRetainedRows(t *testing.T, fixture *releaseHeadV2TestFixture) []ReleaseBindingMeasurement {
	t.Helper()
	custody := &releaseEvidenceV2StartupReferences{remaining: fixture.steerer.cfg.EvidenceV2.Bounds.MaxHistoryBytes}
	defer func() {
		if err := errors.Join(custody.check(), custody.close()); err != nil {
			t.Fatal(err)
		}
	}()
	rows := make([]ReleaseBindingMeasurement, 0, len(fixture.measurement.artifact.Bindings))
	for _, original := range fixture.measurement.artifact.Bindings {
		clientId, err := connect.ParseId(original.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		chain := fixture.rpc.bindingKVs[clientId]
		row := ReleaseBindingMeasurement{
			NoID: original.NoID, ClientID: original.ClientID, Active: chain.Active,
			FleetID: chain.FleetID, Hotkey: chain.Hotkey, ClientKey: chain.ClientKey, LocalClientKey: releaseHex32([32]byte{}),
			CommitmentHash: chain.CommitmentHash, Generation: chain.Generation, ValidFromEpoch: chain.ValidFromEpoch, ValidToEpoch: chain.ValidToEpoch,
			CleanedAtEpoch: chain.CleanedAtEpoch, RecordUID: chain.RecordUID, Cleaned: chain.Cleaned,
		}
		if chain.Active {
			row.LiveUID, row.LiveUIDFound = fixture.hotkeys[common.HexToHash(chain.Hotkey)]
			domain, request, err := releaseClientKeyDecisionV2(fixture.steerer.cfg, row.NoID, fixture.steerer.hotkey.PublicKey(), fixture.measurement.artifact, clientId)
			if err != nil {
				t.Fatal(err)
			}
			path, err := releaseClientKeyCaptureV2Path(fixture.steerer.cfg.StateDir, domain, request)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := custody.read(t.Context(), path, releaseClientKeyHistoryTestResponseBytes, false)
			if err != nil {
				t.Fatal(err)
			}
			statement, err := verifyReservedReleaseClientKeyStatementV2(t.Context(), fixture.steerer.chain, encoded, releaseClientKeyHistoryTestResponseBytes, domain, request, true)
			if err != nil {
				t.Fatal(err)
			}
			row.LocalClientKey = statement.localClientKey()
			row.ClientKeyObservationHash = ReleaseMeasurementContentHash(encoded)
		}
		rows = append(rows, row)
	}
	return rows
}

// A bound client that has a current key, but no signed key for the decision:
// it rotated after the decision, here to another key and back to the bound one,
// its history is too large even for a batch of its own, or the operator serves
// none. No key's evidence counts for the binding, the attempt completes, and
// the steering journal counts the binding under its own reason.
func TestReleaseHeadV2ClientWithoutADecisionKeyScoresProviderAsUnbound(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		current [32]byte
		reason  string
		code    string
	}{
		{current: [32]byte{0x77}, reason: protocol.ClientKeyAbsenceSuperseded, code: "head_client_key_superseded"},
		{current: [32]byte{0x31}, reason: protocol.ClientKeyAbsenceSuperseded, code: "head_client_key_superseded"},
		{current: [32]byte{0x31}, reason: protocol.ClientKeyUnservedHistoryTooLarge, code: "head_client_history_too_large"},
		{current: [32]byte{0x31}, reason: protocol.ClientKeyUnservedNoServedHistory, code: "head_client_history_unserved"},
	} {
		current := test.current
		fixture := newReleaseHeadV2TestFixture(t, 2)
		index, victimId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
		oracle := releaseKeyMismatchTestUnboundOracle(t, fixture.measurement, index)
		reader := newReleaseClientKeyAbsenceTestReader(t, fixture.steerer.cfg, 9, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
			if connect.Id(request.ClientID) == victimId {
				return releaseClientKeyTestReasonResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, "12", test.reason)
			}
			return releaseClientKeyTestResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
		})
		measurement := fixture.steerer.contexts[9]
		measurement.ClientKeyHistory = reader
		lookup := measurement.ClientKey
		measurement.ClientKey = func(clientId connect.Id) ([32]byte, bool, error) {
			if clientId == victimId {
				return current, true, nil
			}
			return lookup(clientId)
		}
		output := &releaseDiagnosticCapture{written: make(chan struct{}, 4)}
		ctx, journal, err := newReleaseDiagnostics(t.Context(), output, func() time.Time { return time.Unix(1_800_000_000, 0) })
		if err != nil {
			t.Fatal(err)
		}
		result, err := fixture.gather(ctx, fixture.options(t))
		if err != nil {
			t.Fatalf("a bound client under %s (current key %x) failed the steering attempt: %v", test.reason, current[:1], err)
		}
		<-output.written
		if err := journal.close(); err != nil {
			t.Fatal(err)
		}
		if line := output.String(); strings.Count(line, "\n") != 1 || !strings.Contains(line, "domain=steering code="+test.code+" ") || !strings.Contains(line, " attempt=1 ") || !strings.Contains(line, " operator_id=9 operator_known=true ") {
			t.Fatalf("the journal did not count one binding under %s: %q", test.reason, line)
		}
		row := result.Bindings[index]
		if result.Bound[9][victimId] || row.LocalClientKey != releaseHex32([32]byte{}) || row.ClientKeyObservationHash == "" || !reflect.DeepEqual(result.Weights, oracle.want.SelectedHead) || !reflect.DeepEqual(result.Bound, oracle.want.BoundProviders) {
			t.Fatalf("the client was not scored exactly as an unbound provider (key %x): %+v", current[:1], row)
		}
		fixture.assertNoEMACommit(t)
	}
}

// A client whose history does not fit beside its batch's others is asked for
// alone, under the same request, before anything is decided about it. Served
// alone, it is scored as if the batch had carried it. Its siblings are asked
// for once either way.
func TestReleaseHeadV2CrowdedClientIsAskedForAlone(t *testing.T) {
	t.Parallel()
	gather := func(crowd bool) (releaseHeadResult, map[connect.Id][]protocol.ClientKeyObservationRequest, connect.Id) {
		fixture := newReleaseHeadV2TestFixture(t, 2)
		_, crowdedId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
		asked := map[connect.Id][]protocol.ClientKeyObservationRequest{}
		var stateLock sync.Mutex
		fixture.steerer.contexts[9].ClientKeyHistory = newReleaseClientKeyMembersTestReader(t, fixture.steerer.cfg, 9, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, clients int) []byte {
			stateLock.Lock()
			defer stateLock.Unlock()
			clientId := connect.Id(request.ClientID)
			asked[clientId] = append(asked[clientId], request)
			if crowd && clientId == crowdedId && clients != 1 {
				return []byte(protocol.ClientKeyObservationCrowdedMember)
			}
			return releaseClientKeyTestResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
		})
		result, err := fixture.gather(t.Context(), fixture.options(t))
		if err != nil {
			t.Fatalf("a crowded batch (%t) failed the steering attempt: %v", crowd, err)
		}
		fixture.assertNoEMACommit(t)
		stateLock.Lock()
		defer stateLock.Unlock()
		return result, asked, crowdedId
	}
	want, _, _ := gather(false)
	result, asked, crowdedId := gather(true)
	if !result.Bound[9][crowdedId] || !reflect.DeepEqual(result.Weights, want.Weights) || !reflect.DeepEqual(result.Bound, want.Bound) {
		t.Fatal("a client served alone was not scored as in an uncrowded batch")
	}
	if len(asked) < 2 {
		t.Fatal("the crowded client had no sibling")
	}
	for clientId, requests := range asked {
		if clientId != crowdedId && len(requests) != 1 || clientId == crowdedId && (len(requests) != 2 || requests[0] != requests[1]) {
			t.Fatalf("client %s was asked for %d times, or under another request", clientId, len(requests))
		}
	}
}

// Crowded is an answer about a batch of several clients, and never a client's
// result. A batch of one answered so fails the read, as an unknown form does.
func TestHTTPClientKeyHistoryReaderRefusesACrowdedBatchOfOne(t *testing.T) {
	t.Parallel()
	fixture := newReleaseHeadV2TestFixture(t, 2)
	reader := newReleaseClientKeyMembersTestReader(t, fixture.steerer.cfg, 9, func(protocol.ClientKeyHistoryDomain, protocol.ClientKeyObservationRequest, int) []byte {
		return []byte(protocol.ClientKeyObservationCrowdedMember)
	})
	requests := make([]protocol.ClientKeyObservationRequest, 2)
	for index := range requests {
		requests[index] = protocol.ClientKeyObservationRequest{ClientID: [16]byte{byte(index + 1)}, ValidatorHotkey: [32]byte{1}, NativeBlock: 101, NativeHash: [32]byte{2}, NativeEpoch: 3, DecisionBoundary: protocol.ClientKeyEffectiveBoundary{Epoch: 4, Block: 100, Hash: [32]byte{5}}, Nonce: [32]byte{6, byte(index + 1)}}
	}
	for _, count := range []int{1, 2} {
		if result, err := reader.ReadBatch(t.Context(), requests[:count], protocol.MaxClientKeyObservationBatchResponseBytes); result != nil || err == nil || !strings.Contains(err.Error(), "batch of one client was answered as crowded") {
			t.Fatalf("%d clients: a crowded answer became a result: %d, %v", count, len(result), err)
		}
	}
}

// A client removed, or registered, between the current key read and the
// operator's signature: the read is made once more after the statement, agrees
// with it, and the attempt completes on the signed state.
func TestReleaseHeadV2ClientChangedBetweenKeyReadAndStatement(t *testing.T) {
	t.Parallel()
	for _, removed := range []bool{true, false} {
		fixture := newReleaseHeadV2TestFixture(t, 2)
		index, victimId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
		measurement := fixture.steerer.contexts[9]
		lookup := measurement.ClientKey
		if removed {
			releaseClientKeyAbsenceTestRemove(t, fixture, 9, victimId)
		}
		var reads []connect.Id
		measurement.ClientKey = func(clientId connect.Id) ([32]byte, bool, error) {
			reads = append(reads, clientId)
			if clientId != victimId {
				return lookup(clientId)
			}
			prior := 0
			for _, read := range reads {
				if read == victimId {
					prior++
				}
			}
			// the first read precedes the change, the second follows it
			if (prior == 1) == removed {
				return [32]byte{0x31}, true, nil
			}
			return [32]byte{}, false, nil
		}
		result, err := fixture.gather(t.Context(), fixture.options(t))
		if err != nil {
			t.Fatalf("a client that changed during the attempt (removed=%t) failed it: %v", removed, err)
		}
		row := result.Bindings[index]
		want := releaseHex32([32]byte{0x31})
		if removed {
			want = releaseHex32([32]byte{})
		}
		if row.LocalClientKey != want || row.ClientKeyObservationHash == "" || result.Bound[9][victimId] == removed {
			t.Fatalf("the row differs from the signed state (removed=%t): %+v", removed, row)
		}
		count := map[connect.Id]int{}
		for _, read := range reads {
			count[read]++
		}
		for clientId, reads := range count {
			if want := map[bool]int{true: 2, false: 1}[clientId == victimId]; reads != want {
				t.Fatalf("client %s had %d current key reads, not %d", clientId, reads, want)
			}
		}
		fixture.assertNoEMACommit(t)
	}
}

// A key reappearing contradicts the operator's signed absence: the collector
// refuses the attempt rather than record either key.
func TestReleaseHeadV2RefusesSignedAbsenceContradictedByCurrentKey(t *testing.T) {
	t.Parallel()
	fixture := newReleaseHeadV2TestFixture(t, 2)
	_, victimId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
	releaseClientKeyAbsenceTestRemove(t, fixture, 9, victimId)
	measurement := fixture.steerer.contexts[9]
	lookup := measurement.ClientKey
	measurement.ClientKey = func(clientId connect.Id) ([32]byte, bool, error) {
		if clientId == victimId {
			return [32]byte{0x31}, true, nil
		}
		return lookup(clientId)
	}
	result, err := fixture.gather(t.Context(), fixture.options(t))
	if err == nil || !strings.Contains(err.Error(), "operator-signed key absence differs from the independently read current key") || !reflect.DeepEqual(result, releaseHeadResult{}) {
		t.Fatalf("the collector accepted an absence its current key read contradicts: %v", err)
	}
	fixture.assertNoEMACommit(t)
}

// An absence that answers another request, another domain or another signer
// than the operator root at the decision boundary confers nothing.
func TestReleaseHeadV2RefusesAbsenceOfAnotherRequestDomainOrSigner(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"signer", "nonce", "domain"} {
		fixture := newReleaseHeadV2TestFixture(t, 2)
		_, victimId := releaseKeyMismatchTestVictim(t, fixture.measurement.artifact, 9)
		releaseClientKeyAbsenceTestRemove(t, fixture, 9, victimId)
		measurement := fixture.steerer.contexts[9]
		honest := measurement.ClientKeyHistory
		reader := newReleaseClientKeyAbsenceTestReader(t, fixture.steerer.cfg, 9, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
			if connect.Id(request.ClientID) != victimId {
				return releaseClientKeyTestResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
			}
			switch fault {
			case "signer":
				return releaseClientKeyTestAbsenceResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, "14")
			case "nonce":
				request.Nonce[0]++
			case "domain":
				domain.PolicyHash[0]++
			}
			return releaseClientKeyTestAbsenceResponse(t, fixture.steerer.cfg.DeploymentID, domain, request, "12")
		})
		measurement.ClientKeyHistory = reader
		result, err := fixture.gather(t.Context(), fixture.options(t))
		if err == nil || !reflect.DeepEqual(result, releaseHeadResult{}) {
			t.Fatalf("the collector accepted an absence with a changed %s", fault)
		}
		measurement.ClientKeyHistory = honest
		fixture.assertNoEMACommit(t)
	}
}

// Startup and archive replay read a removed client's retained absence at its
// pinned decision: the row keeps a zero local key, the shared projection
// excludes the binding as the collector did, and an artifact claiming any
// local key for the absent client is refused.
func TestReleaseEvidenceV2DecisionHistoricalAbsenceReplaysAsUnbound(t *testing.T) {
	t.Parallel()
	fixture := newReleaseKeyMismatchHistoricalTestFixture(t)
	// The victim's capture is re-taken as an absence for a fresh validator
	// state, at the same decision.
	fixture.history.cfg.StateDir = newReleaseHeadV2TestStateDir(t)
	hotkey := fixture.history.initial[fixture.history.participants[0].NoID].InitialCut.Activation.Hotkey
	var requests []protocol.ClientKeyObservationRequest
	var domain protocol.ClientKeyHistoryDomain
	for _, clientId := range []connect.Id{fixture.victimId, fixture.matchedId} {
		var request protocol.ClientKeyObservationRequest
		var err error
		domain, request, err = releaseClientKeyDecisionV2(&fixture.history.cfg, 1, hotkey, fixture.artifact, clientId)
		if err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	reader := newReleaseClientKeyAbsenceTestReader(t, &fixture.history.cfg, 1, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
		if connect.Id(request.ClientID) == fixture.victimId {
			return releaseClientKeyTestAbsenceResponse(t, fixture.history.cfg.DeploymentID, domain, request, "12")
		}
		return releaseClientKeyTestResponse(t, fixture.history.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
	})
	budget := releaseHeadV2Budget{limit: fixture.history.cfg.EvidenceV2.Bounds.MaxControlBytes}
	keyCtx, keyReads, err := newReleaseClientKeyAuthorityV2Reads(t.Context(), fixture.chain, &fixture.history.cfg, fixture.artifact, hotkey, &budget)
	if err != nil {
		t.Fatal(err)
	}
	captures, err := captureReleaseClientKeysV2(keyCtx, fixture.chain, reader, fixture.history.cfg.StateDir, domain, requests, protocol.MaxClientKeyHistoryResponseBytes, fixture.history.cfg.EvidenceV2.Bounds.MaxHistoryBytes)
	if err := keyReads.finish(err); err != nil || len(captures) != 2 || captures[0].statement.keylessReason != protocol.ClientKeyAbsenceNoCurrentKey || captures[1].statement.keylessReason != "" {
		t.Fatalf("the absence capture prerequisite failed: %v", err)
	}
	for index, clientId := range []connect.Id{fixture.victimId, fixture.matchedId} {
		row := &fixture.artifact.Bindings[fixture.positions[clientId]]
		row.LocalClientKey, row.ClientKeyObservationHash = captures[index].statement.localClientKey(), captures[index].contentHash
	}
	sources, err := fixture.read(t, fixture.artifact)
	if err != nil {
		t.Fatalf("historical replay refused a retained signed absence: %v", err)
	}
	if !slices.Equal(sources.bindings, fixture.artifact.Bindings) || sources.bindings[fixture.positions[fixture.victimId]].LocalClientKey != releaseHex32([32]byte{}) {
		t.Fatal("historical binding sources differ from the collector's rows")
	}
	providerKVs := map[uint64]map[connect.Id]bool{}
	for _, operator := range fixture.decision.query.operators {
		providerKVs[operator.noID] = map[connect.Id]bool{}
		for _, clientId := range operator.providerIDs {
			providerKVs[operator.noID][clientId] = true
		}
	}
	projection := &ReleaseMeasurementArtifact{Schema: ReleaseMeasurementSchemaV2, SettlementEpoch: fixture.artifact.SettlementEpoch, Policy: fixture.history.cfg.Policy, Bindings: sources.bindings}
	_, bound, _, _, _, err := releaseMeasurementBindingObservations(projection, providerKVs)
	if err != nil || bound[1][fixture.victimId] || !bound[1][fixture.matchedId] {
		t.Fatalf("historical sources did not reproduce the collector's exclusion: %v", err)
	}
	for _, key := range [][32]byte{{0x31}, releaseKeyMismatchTestClientKey} {
		artifact := cloneReleaseMeasurementArtifact(t, fixture.artifact)
		artifact.Bindings[fixture.positions[fixture.victimId]].LocalClientKey = releaseHex32(key)
		if _, err := fixture.read(t, artifact); err == nil || !strings.Contains(err.Error(), "historical local client key differs from its retained operator-signed capture") {
			t.Fatalf("historical replay admitted a local key for an absent client: %v", err)
		}
	}
}
