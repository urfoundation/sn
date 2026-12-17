package amendment

// The cap safe harbor, settlement amendment version 5 (mainnet/CAP-SAFE-HARBOR.md).
//
// A deposit for epoch e prices epoch e-1's usage statement, and a statement exists
// only once e-1's settlement v2 root is committed in its root window. Until then the
// deposit cannot be priced, and the pool has no weight: from e's start until the
// root is committed, for all of e when the root misses its window (the signed
// policy's unavailable_action, zero_pool_weight_after_root_window), so one missed
// root costs a second epoch. From its first epoch, the cap safe harbor makes a
// deposit of exactly the epoch cap in force compliant while e-1's root is not
// committed, inside its window or after it, and keeps it compliant once e-1's
// statement verifies, whatever that usage would owe below the cap. The pool's weight
// is what verified usage earns: e-1's own once its statement verifies, and until
// then the last verified usage, the statement of the latest earlier epoch whose root
// was committed in its own window, at most CapSafeHarborLookbackEpochs back. The
// operator pays the most any usage could owe, so a late or missed root never makes
// weight cheaper, and the cap buys no weight beyond verified usage. Any other amount
// is judged as without the amendment. Its line states no term beyond its deployment,
// operator and first epoch:
//
//	UR settlement amendment v5: chain 964, sn 25, no 1, from epoch 12, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs
//
// Only a signed entry puts it in force. Configuration never stands in for it
// (ParseFallback refuses its line), because the operator's server and every
// validator must switch at the same epoch, and only the signed file is the same for
// all of them. It is its own kind, so it leaves the other amendments alone and they
// leave it alone.

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

const (
	// V5 states the cap safe harbor.
	V5 Version = 5
	// KindCapSafeHarbor is the cap safe harbor, stated by version 5 lines. Kind 3 is
	// the egress hash scheme's (version 4).
	KindCapSafeHarbor Kind = 4
	// CapSafeHarborLookbackEpochs is how far before an uncommitted source epoch the
	// last verified usage may be: the latest of the epochs from source-1 down to
	// source-CapSafeHarborLookbackEpochs whose root was committed in its own window.
	// A version 5 line states it, so another value is another version.
	CapSafeHarborLookbackEpochs = 8
)

// The words a version 5 line states after its first epoch.
var capSafeHarborClauses = []string{
	"cap safe harbor",
	"deposit exactly the epoch cap",
	"compliant while the source root is not committed or once its statement verifies",
	"pool weight from last verified usage within " + strconv.Itoa(CapSafeHarborLookbackEpochs) + " epochs",
}

// NewCapSafeHarbor is a version 5 entry, unsigned: the cap safe harbor for operator
// noID from fromEpoch, the first epoch whose deposit it judges.
func NewCapSafeHarbor(chainID uint64, netuid uint16, noID, fromEpoch uint64) *Entry {
	return &Entry{Version: V5, ChainID: chainID, Netuid: netuid, NoID: noID, FromEpoch: fromEpoch}
}

// validateCapSafeHarbor requires a version 5 entry to hold exactly what its line
// states: its deployment, operator and first epoch, and none of another version's
// terms.
func (e *Entry) validateCapSafeHarbor() error {
	held := *e
	held.Signature, held.configured = nil, false
	if !reflect.DeepEqual(&held, NewCapSafeHarbor(e.ChainID, e.Netuid, e.NoID, e.FromEpoch)) {
		return fmt.Errorf("amendment: %s holds terms a v5 line does not state", e)
	}
	return nil
}

// capSafeHarborClausesOf are a version 5 entry's clauses after its version.
func (e *Entry) capSafeHarborClausesOf() []string {
	return append([]string{
		"chain " + strconv.FormatUint(e.ChainID, 10),
		"sn " + strconv.FormatUint(uint64(e.Netuid), 10),
		"no " + strconv.FormatUint(e.NoID, 10),
		"from epoch " + strconv.FormatUint(e.FromEpoch, 10),
	}, capSafeHarborClauses...)
}

// parseCapSafeHarbor reads a version 5 line, rest being what follows its version, as
// strictly as ParseLine reads the others: exactly the text Line writes.
func parseCapSafeHarbor(line, rest string) (*Entry, error) {
	clauses := strings.Split(rest, clauseSeparator)
	if count := 4 + len(capSafeHarborClauses); len(clauses) != count {
		return nil, fmt.Errorf("amendment: a v5 line has %d clauses after its version, separated by %q; this one has %d", count, clauseSeparator, len(clauses))
	}
	values := [4]uint64{}
	for index, field := range []struct {
		words     string
		low, high uint64
	}{{"chain ", 1, ^uint64(0)}, {"sn ", 1, 1<<16 - 1}, {"no ", 1, ctfPoolBase - 1}, {"from epoch ", 0, ^uint64(0)}} {
		text, ok := strings.CutPrefix(clauses[index], field.words)
		if !ok {
			return nil, fmt.Errorf("amendment: clause %d of a v5 line is %q, want %q and its value", index+1, clauses[index], field.words)
		}
		value, err := parseWhole(text)
		if err == nil && (value < field.low || value > field.high) {
			err = fmt.Errorf("%d is not %d to %d", value, field.low, field.high)
		}
		if err != nil {
			return nil, fmt.Errorf("amendment: clause %d, %q: %w", index+1, clauses[index], err)
		}
		values[index] = value
	}
	entry := NewCapSafeHarbor(values[0], uint16(values[1]), values[2], values[3])
	for index, want := range entry.capSafeHarborClausesOf() {
		if clauses[index] != want {
			return nil, fmt.Errorf("amendment: clause %d of a v5 line is %q, want %q", index+1, clauses[index], want)
		}
	}
	if written, err := entry.Line(); err != nil || written != line {
		return nil, fmt.Errorf("amendment: the line does not read back as written: %v", err)
	}
	return entry, nil
}

// CapSafeHarborAt is the signed cap safe harbor entry in force for operator noID in
// epoch, the epoch of the deposit it judges: the one with the latest first epoch at
// or before it, copied, or nil for none. Configuration never stands in for it. As
// for At, a nil file is ErrUnknown and one not verified ErrUnverified.
func (f *File) CapSafeHarborAt(noID, epoch uint64) (*Entry, error) {
	if f == nil {
		return nil, ErrUnknown
	}
	if !f.verified {
		return nil, ErrUnverified
	}
	return inForce(f.entries, KindCapSafeHarbor, noID, epoch), nil
}
