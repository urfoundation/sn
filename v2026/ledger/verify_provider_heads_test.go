package ledger

// Check 6 under the epoch 8 late-binding window's provider pool credit
// (protocol/fleet_late_binding_epoch8.go, owner 2026-11-29): a Heads that is a
// ProviderHeadOracle decides provider rows' head_excluded by
// ProviderHeadBindings, and the extender census's head-bound flags still by
// HeadBindings.
//
// The defect: check 6 held epoch 8's provider rows to the window's bindings,
// so a row that keeps a window device in the pool for its work before the
// validator release, not head excluded, was refused.

import (
	"context"
	"maps"
	"testing"

	"github.com/urfoundation/sn/v2026/protocol"
)

// providerHeads answers provider rows from provider and everything else as
// heads does.
type providerHeads struct {
	heads
	provider heads
}

func (h providerHeads) ProviderHeadBindings(ctx context.Context, epoch uint64) (map[[16]byte]bool, error) {
	return h.provider[epoch], nil
}

// Epoch 8's rows: client 1 bound only through the window, in the pool for its
// work before the release; client 2 bound by an ordinary binding, head
// excluded; client 3 unbound. The window's bindings count client 1 as bound,
// the coordinator's own answers do not. A Heads that answers provider rows
// apart passes the rows and refuses client 1 head excluded; one that does not
// holds the rows to the window's bindings, as before.
func TestVerifyHoldsProviderRowsToProviderHeadBindings(t *testing.T) {
	const epoch = 8
	window := heads{epoch: {id(1): true, id(2): true}}
	coordinator := heads{epoch: {id(1): false, id(2): true}}
	oracle := providerHeads{heads: window, provider: coordinator}
	rows := []protocol.LedgerUsageRow{row(1, 1, 100, false), row(2, 2, 260, true), row(3, 3, 75, false)}
	build := func(rows []protocol.LedgerUsageRow) *Ledger {
		l, err := Build(context.Background(), BuildInput{NoID: testNoID, Epoch: epoch, FirstEpoch: epoch, Epochs: []EpochInput{{Epoch: epoch, Rows: rows}}, FundedThrough: funded(epoch, 1_000_000)})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	verify := func(l *Ledger, heads HeadOracle) *Result {
		return mustVerify(t, VerifyInput{NoID: testNoID, FirstEpoch: epoch, Pending: l.Commit, Seq: 1, FundedThrough: funded(epoch, 1_000_000), Fetcher: l.Objects, Custody: NewMemoryCustody(), Heads: heads, MaxFetchBytes: DefaultMaxFetchBytes})
	}
	credited := build(rows)
	expectPass(t, verify(credited, oracle))
	expectFailure(t, verify(credited, window), CheckHeadExclusion, ActionRefuse, ErrHeadFlagCleared)

	excluded := build([]protocol.LedgerUsageRow{row(1, 1, 147, true), row(2, 2, 260, true), row(3, 3, 75, false)})
	expectFailure(t, verify(excluded, oracle), CheckHeadExclusion, ActionRefuse, ErrHeadFlagSet)
	expectPass(t, verify(excluded, window))
	expectFailure(t, verify(build([]protocol.LedgerUsageRow{row(1, 1, 100, false), row(2, 2, 260, false), row(3, 3, 75, false)}), oracle), CheckHeadExclusion, ActionRefuse, ErrHeadFlagCleared)
}

// The extender census keeps HeadBindings when provider rows are answered
// apart: x24, head-bound in epoch 12 by HeadBindings and not by
// ProviderHeadBindings, must still carry the census's head-bound flag.
func TestVerifyHoldsTheExtenderCensusToHeadBindings(t *testing.T) {
	s := newScenario(t)
	l := s.buildExtenders(t, nil, &ExtenderInput{Bytes: z12, Census: census12()})
	provider := extenderHeads()
	for epoch := range provider {
		provider[epoch] = maps.Clone(provider[epoch])
		delete(provider[epoch], id(24))
	}
	in := s.extendersFrom(l.Commit, l.Objects, 12)
	in.Heads = providerHeads{heads: extenderHeads(), provider: provider}
	expectPass(t, mustVerify(t, in))

	s.custody = cloneCustodyAfterF(t, s)
	cleared := census12()
	cleared[3].Flags = CensusActive
	forged := s.buildExtenders(t, nil, &ExtenderInput{Bytes: z12, Census: cleared})
	in = s.extendersFrom(forged.Commit, forged.Objects, 12)
	in.Heads = providerHeads{heads: extenderHeads(), provider: provider}
	expectFailure(t, mustVerify(t, in), CheckHeadExclusion, ActionRefuse, ErrHeadFlagCleared)
}
