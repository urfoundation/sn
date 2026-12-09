//go:build linux || darwin

// A bound-client census read against the api's hourly upload budget. The
// transport keeps the api's own order: it charges every client of a POST before
// any work, refuses with 429 when the hour holds no more charges, and refuses
// with 413 when the real planner doesn't admit the RPC work of the clients'
// registration blocks, with the charges spent either way. Hours are counted,
// never waited for.
package validator

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// The api's plural route as a transport with an hourly budget. An admitted POST
// goes to next. Safe concurrently.
type releaseClientKeyCensusBudget struct {
	// the charges one hour holds
	hourCharges int
	// each client's registration block
	registrationBlocks map[[16]byte]uint64
	domain             protocol.ClientKeyHistoryDomain
	next               http.RoundTripper

	stateLock sync.Mutex
	// the charges made in the current hour
	charged int
	// the clients of every POST, in order
	posts []int
}

// A synthetic domain: the planner checks its shape, not its values.
func releaseClientKeyCensusBudgetDomain() protocol.ClientKeyHistoryDomain {
	return protocol.ClientKeyHistoryDomain{ChainID: 945, GenesisHash: [32]byte{1}, Netuid: 1, Coordinator: common.Address{2}, SettlementVault: common.Address{3}, DeploymentIDHash: [32]byte{4}, PolicyHash: [32]byte{5}, NoID: 1}
}

// Charges the POST's clients in order, then plans their RPC work, as the api's
// handler and controller do.
func (self *releaseClientKeyCensusBudget) admit(requests []protocol.ClientKeyObservationRequest) (int, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.posts = append(self.posts, len(requests))
	for range requests {
		if self.hourCharges <= self.charged {
			return http.StatusTooManyRequests, nil
		}
		self.charged += 1
	}
	decision := requests[0].DecisionBoundary
	queries := []stabi.ClientKeyAuthorityQuery{{Domain: self.domain, Boundary: decision}}
	planned := map[uint64]bool{decision.Block: true}
	for _, request := range requests {
		block := self.registrationBlocks[request.ClientID]
		if planned[block] {
			continue
		}
		planned[block] = true
		boundary := protocol.ClientKeyEffectiveBoundary{Epoch: decision.Epoch, Block: block}
		binary.BigEndian.PutUint64(boundary.Hash[24:], block)
		queries = append(queries, stabi.ClientKeyAuthorityQuery{Domain: self.domain, Boundary: boundary})
	}
	_, err := stabi.PlanClientKeyAuthorityRpc(queries, stabi.ClientKeyAuthorityRpcLimits{MaximumRequests: protocol.MaxClientKeyObservationBatchRpcRequests, MaximumMethods: protocol.MaxClientKeyObservationBatchRpcMethods, MaximumBytes: protocol.MaxClientKeyObservationBatchControlBytes})
	if errors.Is(err, stabi.ErrClientKeyAuthorityRpcWork) {
		return http.StatusRequestEntityTooLarge, nil
	}
	return http.StatusOK, err
}

func (self *releaseClientKeyCensusBudget) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := request.GetBody()
	if err != nil {
		return nil, err
	}
	encoded, err := io.ReadAll(body)
	if err := errors.Join(err, body.Close()); err != nil {
		return nil, err
	}
	batch, err := protocol.DecodeClientKeyObservationBatchRequest(encoded)
	if err != nil {
		return nil, err
	}
	status, err := self.admit(batch.Requests)
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK {
		return self.next.RoundTrip(request)
	}
	header := http.Header{}
	if status == http.StatusTooManyRequests {
		header.Set("Retry-After", "3000")
	} else {
		header.Set("X-Ur-Client-Key-Batch-Admission", "work")
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: header, Body: io.NopCloser(bytes.NewReader(nil)), Request: request}, nil
}

// Starts the next hour.
func (self *releaseClientKeyCensusBudget) nextHour() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.charged = 0
}

// The clients of every POST so far, and the current hour's charges.
func (self *releaseClientKeyCensusBudget) count() ([]int, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.posts), self.charged
}

// Answers an admitted POST with the smallest decodable response per client.
type releaseClientKeyCensusAnswer struct{}

func (self releaseClientKeyCensusAnswer) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := request.GetBody()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var batch protocol.ClientKeyObservationBatchRequest
	if err := json.NewDecoder(body).Decode(&batch); err != nil {
		return nil, err
	}
	member, err := json.Marshal(protocol.ClientKeyHistoryResponse{History: [][]byte{{1}}, Observation: []byte{1}})
	if err != nil {
		return nil, err
	}
	response := protocol.ClientKeyObservationBatchResponse{}
	for range batch.Requests {
		response.Responses = append(response.Responses, member)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Content-Type": {"application/json"}}, ContentLength: int64(len(encoded)), Body: io.NopCloser(bytes.NewReader(encoded)), Request: request}, nil
}

// A reader of clients whose registrations are in distinct blocks but for the
// first shared ones, in an hour of hourCharges charges.
func newReleaseClientKeyCensusBudget(t *testing.T, hourCharges int, clients int, shared int) (*HTTPClientKeyHistoryReader, *releaseClientKeyCensusBudget, []protocol.ClientKeyObservationRequest) {
	t.Helper()
	budget := &releaseClientKeyCensusBudget{hourCharges: hourCharges, registrationBlocks: map[[16]byte]uint64{}, domain: releaseClientKeyCensusBudgetDomain(), next: releaseClientKeyCensusAnswer{}}
	requests := make([]protocol.ClientKeyObservationRequest, clients)
	for index := range requests {
		requests[index] = protocol.ClientKeyObservationRequest{ValidatorHotkey: [32]byte{1}, NativeBlock: 101, NativeHash: [32]byte{2}, NativeEpoch: 3, DecisionBoundary: protocol.ClientKeyEffectiveBoundary{Epoch: 4, Block: 1000, Hash: [32]byte{5}}, Nonce: [32]byte{6}}
		binary.BigEndian.PutUint64(requests[index].ClientID[8:], uint64(index+1))
		budget.registrationBlocks[requests[index].ClientID] = uint64(max(index, shared-1) + 1)
	}
	reader, err := NewHTTPClientKeyHistoryReader("https://api.example", func() string { return "test-session" })
	if err != nil {
		t.Fatal(err)
	}
	reader.client.Transport = budget
	return reader, budget, requests
}

// 38 clients registered in 34 blocks don't fit one RPC plan, so each is charged
// for the refused POST and again for its envelope. An hour of 256 charges holds
// two whole reads.
func TestReleaseClientKeyCensusOf38ChargesEveryClientTwice(t *testing.T) {
	t.Parallel()
	reader, budget, requests := newReleaseClientKeyCensusBudget(t, 256, 38, 5)
	for read := 1; read <= 2; read += 1 {
		responses, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes)
		if err != nil || len(responses) != len(requests) {
			t.Fatalf("read %d: %d responses, %v", read, len(responses), err)
		}
		posts, charged := budget.count()
		if charged != read*2*38 || !slices.Equal(posts[4*(read-1):], []int{38, 16, 16, 6}) {
			t.Fatalf("read %d: %d charges, POSTs %v", read, charged, posts)
		}
	}
}

// The same census against an hour of 32 charges is refused at its first POST in
// every hour, retains nothing, and spends the hour. The owner pauses for the
// refusal's hint, cut to its limit, so it asks again all day.
func TestReleaseClientKeyCensusOf38NeverPassesA32ChargeHour(t *testing.T) {
	t.Parallel()
	reader, budget, requests := newReleaseClientKeyCensusBudget(t, 32, 38, 5)
	for hour := 1; hour <= 24; hour += 1 {
		responses, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes)
		var refusal *clientKeyObservationHttpStatusError
		if responses != nil || !errors.As(err, &refusal) || refusal.status != http.StatusTooManyRequests {
			t.Fatalf("hour %d: %d responses, %v", hour, len(responses), err)
		}
		if pause := releaseRateLimitPause(err, DefaultReleaseSteeringSettings()); pause != 5*time.Minute {
			t.Fatalf("hour %d: pause %s", hour, pause)
		}
		posts, charged := budget.count()
		if charged != 32 || len(posts) != hour {
			t.Fatalf("hour %d: %d charges in %d POSTs", hour, charged, len(posts))
		}
		budget.nextHour()
	}
}

// 17 clients registered in 15 blocks are one POST and one charge each. An hour
// of 32 charges holds one such read and refuses the second.
func TestReleaseClientKeyCensusOf17FitsA32ChargeHourOnce(t *testing.T) {
	t.Parallel()
	reader, budget, requests := newReleaseClientKeyCensusBudget(t, 32, 17, 3)
	if responses, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes); err != nil || len(responses) != 17 {
		t.Fatalf("first read: %d responses, %v", len(responses), err)
	}
	var refusal *clientKeyObservationHttpStatusError
	if _, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes); !errors.As(err, &refusal) || refusal.status != http.StatusTooManyRequests {
		t.Fatalf("second read in the hour: %v", err)
	}
	budget.nextHour()
	if responses, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes); err != nil || len(responses) != 17 {
		t.Fatalf("next hour: %d responses, %v", len(responses), err)
	}
	if posts, _ := budget.count(); !slices.Equal(posts, []int{17, 17, 17}) {
		t.Fatalf("POSTs %v", posts)
	}
}

// The charges one read makes, for censuses registered in distinct blocks: twice
// the clients once the census outgrows one RPC plan. 128 clients are exactly
// 256 charges, and 129 are refused.
func TestReleaseClientKeyCensusChargesByClientCount(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		clients int
		charges int
		fits    bool
	}{
		{clients: 16, charges: 16, fits: true},
		{clients: 24, charges: 24, fits: true},
		{clients: 25, charges: 50, fits: true},
		{clients: 64, charges: 128, fits: true},
		{clients: 128, charges: 256, fits: true},
		{clients: 129, charges: 256, fits: false},
	} {
		reader, budget, requests := newReleaseClientKeyCensusBudget(t, 256, c.clients, 1)
		responses, err := reader.ReadBatch(t.Context(), requests, protocol.MaxClientKeyObservationBatchResponseBytes)
		if _, charged := budget.count(); charged != c.charges || (err == nil) != c.fits || c.fits && len(responses) != c.clients {
			t.Errorf("%d clients: %d charges, %d responses, %v; want %d charges, fits=%t", c.clients, charged, len(responses), err, c.charges, c.fits)
		}
	}
}

// Read in sixteens, each with its own retained captures, the census needs one
// charge per client and survives a refusal: after a 429 the next hour asks only
// for the clients the first hour didn't reach.
func TestReleaseClientKeyCensusInSixteensResumesAfterA429(t *testing.T) {
	t.Parallel()
	fixture := newReleaseClientKeyAuthorityV2TestFixture(t)
	fixture.cfg.StateDir = newReleaseHeadV2TestStateDir(t)
	requests := releaseClientKeyHistoryBatchV2Requests(fixture, 38)
	reader := newReleaseHeadV2ClientKeyReader(t, &fixture.cfg, fixture.domain.NoID)
	budget := &releaseClientKeyCensusBudget{hourCharges: 32, registrationBlocks: map[[16]byte]uint64{}, domain: releaseClientKeyCensusBudgetDomain(), next: reader.client.Transport}
	for index, request := range requests {
		budget.registrationBlocks[request.ClientID] = uint64(index + 1)
	}
	reader.client.Transport = budget
	capture := func() (int, error) {
		ctx, owner := fixture.owner(t, t.Context(), protocol.MaxClientKeyObservationBatchControlBytes)
		captured := 0
		for start := 0; start < len(requests); start += protocol.ClientKeyObservationFallbackBatchClients {
			end := min(start+protocol.ClientKeyObservationFallbackBatchClients, len(requests))
			captures, err := captureReleaseClientKeysV2(ctx, fixture.chain, reader, fixture.cfg.StateDir, fixture.domain, requests[start:end], protocol.MaxClientKeyObservationBatchResponseBytes, 1024*1024*1024)
			if err != nil {
				return captured, owner.finish(err)
			}
			captured += len(captures)
		}
		return captured, owner.finish(nil)
	}
	captured, err := capture()
	var refusal *clientKeyObservationHttpStatusError
	if captured != 32 || !errors.As(err, &refusal) || refusal.status != http.StatusTooManyRequests {
		t.Fatalf("first hour: %d captured, %v", captured, err)
	}
	budget.nextHour()
	captured, err = capture()
	if captured != 38 || err != nil {
		t.Fatalf("second hour: %d captured, %v", captured, err)
	}
	posts, charged := budget.count()
	if charged != 6 || fmt.Sprint(posts) != "[16 16 6 6]" {
		t.Fatalf("%d charges in the second hour, POSTs %v", charged, posts)
	}
}
