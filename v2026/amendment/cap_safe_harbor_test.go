package amendment

import (
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// capSafeHarborLine is mainnet/CAP-SAFE-HARBOR.md's line, from epoch 12.
const capSafeHarborLine = "UR settlement amendment v5: chain 964, sn 25, no 1, from epoch 12, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs"

func capSafeHarborLineAt(t testing.TB, noID, epoch uint64) string {
	t.Helper()
	line, err := NewCapSafeHarbor(testChain, testNetuid, noID, epoch).Line()
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// The design's line is the line this package writes and reads, its own kind, with
// nothing but its deployment, operator and first epoch.
func TestCapSafeHarborTheDesignLineParses(t *testing.T) {
	entry := mustParse(t, capSafeHarborLine)
	want := &Entry{Version: V5, ChainID: 964, Netuid: 25, NoID: 1, FromEpoch: 12}
	if entry.Version != want.Version || entry.ChainID != want.ChainID || entry.Netuid != want.Netuid || entry.NoID != want.NoID || entry.FromEpoch != want.FromEpoch || entry.Extender != nil || entry.Ctf != nil || entry.Signature != nil {
		t.Fatalf("%+v", entry)
	}
	if entry.Kind() != KindCapSafeHarbor || entry.Kind().String() != "the cap safe harbor" || entry.Kind() == KindExtenders || entry.Kind() == KindCaptureTheFlag || entry.Kind() == Kind(3) {
		t.Fatalf("kind %d %q", entry.Kind(), entry.Kind())
	}
	if line := capSafeHarborLineAt(t, 1, 12); line != capSafeHarborLine || len(line) > maxLineBytes {
		t.Fatalf("Line writes %q (%d bytes)", line, len(line))
	}
	if CapSafeHarborLookbackEpochs != 8 || !strings.HasSuffix(capSafeHarborLine, "within 8 epochs") {
		t.Fatal("the line states the lookback")
	}
}

// Every one-character change to a version 5 line's words is refused, and so is any
// clause out of place, a value out of range, and another version's number.
func TestCapSafeHarborNearMissesAreRefused(t *testing.T) {
	positions := fixedPositions(capSafeHarborLine)
	if len(positions) < len(capSafeHarborLine)/2 {
		t.Fatalf("only %d fixed positions", len(positions))
	}
	for _, at := range positions {
		other := byte('x')
		if capSafeHarborLine[at] == other {
			other = 'y'
		}
		for name, changed := range map[string]string{
			"dropped":     capSafeHarborLine[:at] + capSafeHarborLine[at+1:],
			"changed":     capSafeHarborLine[:at] + string(other) + capSafeHarborLine[at+1:],
			"comma added": capSafeHarborLine[:at] + "," + capSafeHarborLine[at:],
		} {
			if entry, err := ParseLine(changed); err == nil {
				t.Errorf("byte %d %s: parsed %q as %+v", at, name, changed, entry)
			}
		}
	}
	for name, line := range map[string]string{
		"no operator":        strings.Replace(capSafeHarborLine, "no 1,", "no 0,", 1),
		"a CTF pool id":      strings.Replace(capSafeHarborLine, "no 1,", "no 4294967297,", 1),
		"no subnet":          strings.Replace(capSafeHarborLine, "sn 25,", "sn 0,", 1),
		"a subnet too large": strings.Replace(capSafeHarborLine, "sn 25,", "sn 65536,", 1),
		"no chain":           strings.Replace(capSafeHarborLine, "chain 964,", "chain 0,", 1),
		"a leading zero":     strings.Replace(capSafeHarborLine, "from epoch 12,", "from epoch 012,", 1),
		"another lookback":   strings.Replace(capSafeHarborLine, "within 8 epochs", "within 9 epochs", 1),
		"a clause short":     strings.Replace(capSafeHarborLine, ", deposit exactly the epoch cap", "", 1),
		"a clause more":      capSafeHarborLine + ", forever",
		"clauses swapped":    strings.Replace(capSafeHarborLine, "cap safe harbor, deposit exactly the epoch cap", "deposit exactly the epoch cap, cap safe harbor", 1),
		"version 4's words":  strings.Replace(capSafeHarborLine, "amendment v5:", "amendment v4:", 1),
		"version 6":          strings.Replace(capSafeHarborLine, "amendment v5:", "amendment v6:", 1),
		"version 05":         strings.Replace(capSafeHarborLine, "amendment v5:", "amendment v05:", 1),
	} {
		if entry, err := ParseLine(line); err == nil {
			t.Errorf("%s: parsed %q as %+v", name, line, entry)
		}
	}
}

// A version 5 entry states no terms of another version: one that holds any is no
// line at all.
func TestCapSafeHarborHoldsNoOtherTerms(t *testing.T) {
	extender, ctf := extenderTerms(), ctfTerms(1, common.HexToAddress(testCarry))
	for name, entry := range map[string]*Entry{
		"extender terms": {Version: V5, ChainID: testChain, Netuid: testNetuid, NoID: 1, FromEpoch: 12, Extender: &extender},
		"CTF terms":      {Version: V5, ChainID: testChain, Netuid: testNetuid, NoID: 1, FromEpoch: 12, Ctf: &ctf},
	} {
		if line, err := entry.Line(); err == nil {
			t.Errorf("%s: wrote %q", name, line)
		}
	}
	key, signer := testKey(t)
	entry := signed(t, key, NewCapSafeHarbor(testChain, testNetuid, 1, 12))
	if err := entry.Verify(testChain, testNetuid, signer); err != nil {
		t.Fatal(err)
	}
	if err := entry.Verify(945, testNetuid, signer); err == nil {
		t.Fatal("another chain verified")
	}
	other, _ := testKey(t)
	if err := signed(t, other, NewCapSafeHarbor(testChain, testNetuid, 1, 12)).Verify(testChain, testNetuid, signer); err == nil {
		t.Fatal("another signer verified")
	}
	moved := *entry
	moved.FromEpoch = 11
	if err := moved.Verify(testChain, testNetuid, signer); err == nil {
		t.Fatal("the signature of epoch 12's line verified epoch 11's")
	}
}

// Only a signed entry puts the safe harbor in force, for its operator from its first
// epoch until a later one of its kind; the other kinds neither see it nor move it.
func TestCapSafeHarborInForceByEpoch(t *testing.T) {
	key, signer := testKey(t)
	file := verifiedFile(t, fileText(t, key,
		extendersLine(t, 1, 9),
		capSafeHarborLineAt(t, 1, 12),
		capSafeHarborLineAt(t, 2, 12),
		capSafeHarborLineAt(t, 1, 15),
	), signer)
	for _, c := range []struct {
		noID, epoch uint64
		harbor      int64
	}{
		{1, 0, -1}, {1, 11, -1}, {1, 12, 12}, {1, 14, 12}, {1, 15, 15}, {1, 1 << 40, 15},
		{2, 11, -1}, {2, 12, 12}, {2, 20, 12}, {3, 20, -1},
	} {
		entry, err := file.CapSafeHarborAt(c.noID, c.epoch)
		if err != nil {
			t.Fatal(err)
		}
		if fromEpoch(entry) != c.harbor {
			t.Errorf("no %d, epoch %d: the safe harbor from %d, want %d", c.noID, c.epoch, fromEpoch(entry), c.harbor)
		}
		if entry != nil && (entry.NoID != c.noID || entry.Kind() != KindCapSafeHarbor || entry.Configured() || entry.Verify(testChain, testNetuid, signer) != nil) {
			t.Errorf("no %d, epoch %d: %+v", c.noID, c.epoch, entry)
		}
		in, err := file.At(c.noID, c.epoch, nil)
		if err != nil {
			t.Fatal(err)
		}
		if in.CaptureTheFlag != nil || in.Extenders != nil && in.Extenders.Kind() != KindExtenders || c.noID == 1 && c.epoch >= 9 && fromEpoch(in.Extenders) != 9 {
			t.Errorf("no %d, epoch %d: the safe harbor moved another kind: %+v", c.noID, c.epoch, in)
		}
	}
	// The answer is a copy.
	entry, _ := file.CapSafeHarborAt(1, 12)
	entry.FromEpoch, entry.Signature[0] = 1, entry.Signature[0]^1
	if again, _ := file.CapSafeHarborAt(1, 12); again == nil || again.FromEpoch != 12 || again.Verify(testChain, testNetuid, signer) != nil {
		t.Fatalf("%+v", again)
	}
	// A later entry of its kind must take effect later; other kinds interleave.
	if _, err := ParseFile([]byte(fileText(t, key, capSafeHarborLineAt(t, 1, 12), capSafeHarborLineAt(t, 1, 12)))); err == nil {
		t.Fatal("two entries of one kind at one epoch")
	}
	if _, err := ParseFile([]byte(fileText(t, key, capSafeHarborLineAt(t, 1, 12), extendersLine(t, 1, 11)))); err == nil {
		t.Fatal("an entry listed after one it takes effect before")
	}
}

// Nothing answers from no file or an unverified one, as for At.
func TestCapSafeHarborAtNeedsAVerifiedFile(t *testing.T) {
	var none *File
	if entry, err := none.CapSafeHarborAt(1, 12); entry != nil || !errors.Is(err, ErrUnknown) {
		t.Fatal(entry, err)
	}
	key, _ := testKey(t)
	file, err := ParseFile([]byte(fileText(t, key, capSafeHarborLineAt(t, 1, 12))))
	if err != nil {
		t.Fatal(err)
	}
	if entry, err := file.CapSafeHarborAt(1, 12); entry != nil || !errors.Is(err, ErrUnverified) {
		t.Fatal(entry, err)
	}
	_, signer := testKey(t)
	if err := file.Verify(testChain, testNetuid, signer); err == nil {
		t.Fatal("another signer's file verified")
	}
	if entry, err := file.CapSafeHarborAt(1, 12); entry != nil || !errors.Is(err, ErrUnverified) {
		t.Fatal(entry, err)
	}
}

// Configuration never stands in for the safe harbor: a configured line of it is
// refused, alone or beside the others, so no reader can switch to it on its own.
func TestCapSafeHarborIsNeverConfigured(t *testing.T) {
	for name, lines := range map[string][]string{
		"alone":             {capSafeHarborLineAt(t, 1, 12)},
		"beside the others": {extendersLine(t, 1, 8), ctfLineAt(t, 1, 8), capSafeHarborLineAt(t, 1, 12)},
	} {
		if fallback, err := ParseFallback(testChain, testNetuid, lines); err == nil || !strings.Contains(err.Error(), "only a signed entry") {
			t.Errorf("%s: %+v, %v", name, fallback, err)
		}
	}
	// A signed file with the entry is still read with a configured fallback of other
	// kinds, and the fallback never answers for the safe harbor.
	key, signer := testKey(t)
	file := verifiedFile(t, fileText(t, key, extendersLine(t, 1, 9)), signer)
	fallback, err := ParseFallback(testChain, testNetuid, []string{ctfLineAt(t, 1, 8)})
	if err != nil {
		t.Fatal(err)
	}
	if in, err := file.At(1, 12, fallback); err != nil || in.CaptureTheFlag == nil || !in.CaptureTheFlag.Configured() {
		t.Fatal(in, err)
	}
	if entry, err := file.CapSafeHarborAt(1, 12); entry != nil || err != nil {
		t.Fatal(entry, err)
	}
}
