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
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/protocol"
	"github.com/urnetwork/connect"
)

// Fixed synthetic times of the absences below, unix seconds.
const (
	releaseClientKeyAbsenceTestRemovedAt  = uint64(1766300000)
	releaseClientKeyAbsenceTestObservedAt = uint64(1766300600)
)

// One operator-signed absence capture for the exact request, wrapped as the
// server publishes it. The signer is the fixture's operator root unless the
// caller names another test owner.
func releaseClientKeyTestAbsenceResponse(t testing.TB, deployment string, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, signer string) []byte {
	t.Helper()
	absence := protocol.ClientKeyAbsenceObservation{Domain: domain, ClientID: request.ClientID, Reason: protocol.ClientKeyAbsenceRemoved, LastGeneration: 1, LastRegistrationHash: [32]byte{0x51}, RemovedAt: releaseClientKeyAbsenceTestRemovedAt, ObservedAt: releaseClientKeyAbsenceTestObservedAt, Request: request}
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

// A batch operator whose member function answers each request: a history
// (releaseClientKeyTestResponse), an absence or a refusal. Every batch's
// census is recorded in arrival order.
type releaseClientKeyAbsenceTestOperator struct {
	mu      sync.Mutex
	batches [][][16]byte
}

func (self *releaseClientKeyAbsenceTestOperator) census() [][][16]byte {
	self.mu.Lock()
	defer self.mu.Unlock()
	return slices.Clone(self.batches)
}

func newReleaseClientKeyAbsenceTestReader(t testing.TB, cfg *ReleaseConfig, noID uint64, member func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte) (*HTTPClientKeyHistoryReader, *releaseClientKeyAbsenceTestOperator) {
	t.Helper()
	owned := *cfg
	domain := protocol.ClientKeyHistoryDomain{ChainID: owned.ChainID, GenesisHash: common.HexToHash(owned.GenesisHash), Netuid: owned.Netuid, Coordinator: common.HexToAddress(owned.Coordinator), SettlementVault: common.HexToAddress(owned.SettlementVault), DeploymentIDHash: sha256.Sum256([]byte(owned.DeploymentID)), PolicyHash: common.HexToHash(owned.PolicyHash), NoID: noID}
	operator := &releaseClientKeyAbsenceTestOperator{}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if r.Method != http.MethodPost || r.URL.Path != "/sn/client-key/observations" || r.Header.Get("Authorization") != "Bearer client-key-test" {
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
		census := make([][16]byte, len(batch.Requests))
		response := protocol.ClientKeyObservationBatchResponse{Responses: make([]json.RawMessage, len(batch.Requests))}
		for index, request := range batch.Requests {
			census[index] = request.ClientID
			response.Responses[index] = member(domain, request)
		}
		operator.mu.Lock()
		operator.batches = append(operator.batches, census)
		operator.mu.Unlock()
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
	return reader, operator
}

// Serves the operator's signed absence for absentId and the fixture history
// for every other member; the public current key read says none for absentId.
func releaseClientKeyAbsenceTestRemove(t testing.TB, fixture *releaseHeadV2TestFixture, noID uint64, absentId connect.Id) *releaseClientKeyAbsenceTestOperator {
	t.Helper()
	measurement := fixture.steerer.contexts[noID]
	reader, operator := newReleaseClientKeyAbsenceTestReader(t, fixture.steerer.cfg, noID, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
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
	return operator
}

// The root cause, end to end: a bound provider its network removed. Steering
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
		reader, _ := newReleaseClientKeyAbsenceTestReader(t, fixture.steerer.cfg, 9, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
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

// A refused member keeps no capture while its verified siblings keep theirs,
// so the retry of the same decision asks the operator for the refused member
// alone, and the refusal names its cause.
func TestReleaseClientKeyBatchRefusedMemberRetainsSiblingsAndRetriesAlone(t *testing.T) {
	t.Parallel()
	fixture := newReleaseKeyMismatchHistoricalTestFixture(t)
	// a fresh validator state holds no capture for the decision yet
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
	refusedId := fixture.victimId
	reader, operator := newReleaseClientKeyAbsenceTestReader(t, &fixture.history.cfg, 1, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
		if connect.Id(request.ClientID) == refusedId {
			body, err := json.Marshal(protocol.ClientKeyObservationRefusal{Refused: protocol.ClientKeyRefusalFollowsDecision})
			if err != nil {
				t.Fatal(err)
			}
			return body
		}
		return releaseClientKeyTestResponse(t, fixture.history.cfg.DeploymentID, domain, request, [][32]byte{{0x31}})
	})
	for attempt := range 2 {
		budget := releaseHeadV2Budget{limit: fixture.history.cfg.EvidenceV2.Bounds.MaxControlBytes}
		keyCtx, keyReads, err := newReleaseClientKeyAuthorityV2Reads(t.Context(), fixture.chain, &fixture.history.cfg, fixture.artifact, hotkey, &budget)
		if err != nil {
			t.Fatal(err)
		}
		captures, err := captureReleaseClientKeysV2(keyCtx, fixture.chain, reader, fixture.history.cfg.StateDir, domain, requests, protocol.MaxClientKeyHistoryResponseBytes, fixture.history.cfg.EvidenceV2.Bounds.MaxHistoryBytes)
		err = keyReads.finish(err)
		var refusal *releaseClientKeyRefusalV2Error
		if err == nil || captures != nil || !errors.As(err, &refusal) || refusal.code != protocol.ClientKeyRefusalFollowsDecision || refusal.clientID != [16]byte(refusedId) {
			t.Fatalf("attempt %d: a refused member did not fail its decision with its cause: %v", attempt, err)
		}
	}
	census := operator.census()
	if len(census) != 2 || len(census[0]) != 2 || len(census[1]) != 1 || census[1][0] != [16]byte(refusedId) {
		t.Fatalf("the retry asked again for members whose captures were retained: %x", census)
	}
	for _, request := range requests {
		path, err := releaseClientKeyCaptureV2Path(fixture.history.cfg.StateDir, domain, request)
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(path)
		if retained := statErr == nil; retained == (connect.Id(request.ClientID) == refusedId) {
			t.Fatalf("member %s retention differs from its result: %v", connect.Id(request.ClientID), statErr)
		}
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
	reader, _ := newReleaseClientKeyAbsenceTestReader(t, &fixture.history.cfg, 1, func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest) []byte {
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
	if err := keyReads.finish(err); err != nil || len(captures) != 2 || captures[0].statement.absence == nil || captures[1].statement.absence != nil {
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
