package amendment

// Tests of version 4, the egress hash scheme: one random key per settlement epoch,
// deleted a day after its epoch (WHITEPAPER.md §8.4).

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// egressHashLine is mainnet/SETTLEMENT-AMENDMENTS.md's version 4 line, from epoch
// 15 in place of <E>.
const egressHashLine = "UR settlement amendment v4: chain 964, sn 25, no 1, from epoch 15, egress hash scheme mainnet-epoch-v1, one random key per settlement epoch, units egress prefix, key deleted one day after its epoch"

func egressHashLineAt(t testing.TB, noID, epoch uint64) string {
	t.Helper()
	line, err := NewEgressHashScheme(testChain, testNetuid, noID, epoch).Line()
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// The design's version 4 line reads as the scheme's terms, the constructor writes
// it, and it is the line the documents give.
func TestTheEgressHashLineParses(t *testing.T) {
	entry := mustParse(t, egressHashLine)
	want := EgressHashTerms{Scheme: "mainnet-epoch-v1", KeyPerSettlementEpoch: true, Units: UnitsEgressPrefix, KeyDeletedAfter: 24 * time.Hour}
	if entry.Version != V4 || entry.Kind() != KindEgressHash || entry.EgressHash == nil || *entry.EgressHash != want || entry.Extender != nil || entry.Ctf != nil {
		t.Fatalf("%+v %+v", entry, entry.EgressHash)
	}
	if entry.ChainID != 964 || entry.Netuid != 25 || entry.NoID != 1 || entry.FromEpoch != 15 || entry.Configured() || entry.Signature != nil {
		t.Fatalf("%+v", entry)
	}
	if KindEgressHash.String() != "the egress hash scheme" || EgressHashScheme != "mainnet-epoch-v1" {
		t.Fatal(KindEgressHash.String(), EgressHashScheme)
	}
	written, err := NewEgressHashScheme(964, 25, 1, 15).Line()
	if err != nil || written != egressHashLine {
		t.Fatalf("got  %q, %v\nwant %q", written, err, egressHashLine)
	}
	for _, c := range []byte(egressHashLine) {
		if c < 0x20 || c > 0x7e {
			t.Fatalf("a hardware wallet could not show byte %x", c)
		}
	}
	// The answer is a copy: changing a clone's terms changes nothing in the entry.
	clone := entry.clone()
	clone.EgressHash.Scheme = "other"
	if entry.EgressHash.Scheme != EgressHashScheme {
		t.Fatal("the clone shares its terms")
	}
	document := "../mainnet/SETTLEMENT-AMENDMENTS.md"
	raw, err := os.ReadFile(document)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), strings.Replace(egressHashLine, "from epoch 15", "from epoch <E>", 1)) {
		t.Fatalf("%s does not give the line", document)
	}
}

// Every chain, subnet, operator and first epoch a version 4 line can state reads
// back as written.
func TestTheEgressHashVariableTerms(t *testing.T) {
	for _, entry := range []*Entry{
		NewEgressHashScheme(964, 25, 2, 9),
		NewEgressHashScheme(945, 1, 4_294_967_295, 0),
		NewEgressHashScheme(1<<64-1, 65_535, 1, 1<<64-1),
	} {
		line, err := entry.Line()
		if err != nil {
			t.Fatal(err)
		}
		if len(line) > maxLineBytes {
			t.Fatalf("%d bytes", len(line))
		}
		parsed := mustParse(t, line)
		if parsed.Version != V4 || *parsed.EgressHash != *entry.EgressHash || parsed.NoID != entry.NoID || parsed.FromEpoch != entry.FromEpoch || parsed.ChainID != entry.ChainID || parsed.Netuid != entry.Netuid {
			t.Fatalf("%+v %+v", parsed, parsed.EgressHash)
		}
		if again, err := parsed.Line(); err != nil || again != line {
			t.Fatal(again, err)
		}
	}
}

// Almost-right version 4 lines are refused: every fixed clause exactly, in its
// place, once, and no other version's terms under v4.
func TestEgressHashNearMissLinesAreRefused(t *testing.T) {
	v4 := egressHashLine
	misses := map[string]string{
		"another scheme":          replaceClause(t, v4, "egress hash scheme ", "egress hash scheme mainnet-epoch-v2"),
		"the policy's key id":     replaceClause(t, v4, "egress hash scheme ", "egress hash scheme mainnet-v1"),
		"a testnet scheme":        replaceClause(t, v4, "egress hash scheme ", "egress hash scheme testnet-epoch-v1"),
		"no scheme value":         replaceClause(t, v4, "egress hash scheme ", "egress hash scheme"),
		"scheme without its word": replaceClause(t, v4, "egress hash scheme ", "egress hash mainnet-epoch-v1"),
		"a key per tempo":         replaceClause(t, v4, "one random key", "one random key per tempo"),
		"a key per epoch":         replaceClause(t, v4, "one random key", "one random key per epoch"),
		"two keys":                replaceClause(t, v4, "one random key", "two random keys per settlement epoch"),
		"asn units":               replaceClause(t, v4, "units ", "units asn"),
		"exact address units":     replaceClause(t, v4, "units ", "units egress address"),
		"deleted after two days":  replaceClause(t, v4, "key deleted", "key deleted two days after its epoch"),
		"deleted after 1 day":     replaceClause(t, v4, "key deleted", "key deleted 1 day after its epoch"),
		"never deleted":           replaceClause(t, v4, "key deleted", "key kept"),
		"v3's words under v4":     strings.Replace(ctfMixedLine, " v3:", " v4:", 1),
		"v1's words under v4":     strings.Replace(extenderLine, " v1:", " v4:", 1),
		"v4's words under v1":     strings.Replace(v4, " v4:", " v1:", 1),
		"v4's words under v3":     strings.Replace(v4, " v4:", " v3:", 1),
		"version 5":               strings.Replace(v4, " v4:", " v5:", 1),
		"trailing space":          v4 + " ",
		"trailing period":         v4 + ".",
		"a semicolon":             strings.Replace(v4, ", one random key", "; one random key", 1),
		"epoch 015":               replaceClause(t, v4, "from epoch ", "from epoch 015"),
		"epoch placeholder":       replaceClause(t, v4, "from epoch ", "from epoch <E>"),
	}
	head, rest, _ := strings.Cut(v4, ": ")
	clauses := strings.Split(rest, ", ")
	join := func(parts []string) string { return head + ": " + strings.Join(parts, ", ") }
	for i := range clauses {
		misses["without clause "+clauses[i]] = join(slices.Delete(slices.Clone(clauses), i, i+1))
		misses["with clause "+clauses[i]+" twice"] = join(slices.Insert(slices.Clone(clauses), i, clauses[i]))
		if i+1 < len(clauses) && clauses[i] != clauses[i+1] {
			swapped := slices.Clone(clauses)
			swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
			misses["with "+clauses[i]+" after the next"] = join(swapped)
		}
	}
	for name, line := range misses {
		if line == egressHashLine {
			t.Fatalf("%s: the case is no miss", name)
		}
		if entry, err := ParseLine(line); err == nil {
			t.Errorf("%s: parsed %q as %+v", name, line, entry)
		}
	}
	// No single change to the line's fixed words, of any character, reads as a line.
	for _, at := range fixedPositions(v4) {
		other := byte('x')
		if v4[at] == other {
			other = 'y'
		}
		for name, changed := range map[string]string{
			"dropped":     v4[:at] + v4[at+1:],
			"changed":     v4[:at] + string(other) + v4[at+1:],
			"space added": v4[:at] + " " + v4[at:],
			"comma added": v4[:at] + "," + v4[at:],
		} {
			if entry, err := ParseLine(changed); err == nil {
				t.Errorf("byte %d %s: parsed %q as %+v", at, name, changed, entry)
			}
		}
	}
}

// An entry whose terms a version 4 line does not state writes no line, signs
// nothing and verifies under no line's signature.
func TestTermsAnEgressHashLineDoesNotStateAreRefused(t *testing.T) {
	key, signer := testKey(t)
	for name, change := range map[string]func(*Entry){
		"another scheme":        func(e *Entry) { e.EgressHash.Scheme = "mainnet-v1" },
		"one key for all":       func(e *Entry) { e.EgressHash.KeyPerSettlementEpoch = false },
		"asn units":             func(e *Entry) { e.EgressHash.Units = "asn" },
		"kept two days":         func(e *Entry) { e.EgressHash.KeyDeletedAfter = 48 * time.Hour },
		"never deleted":         func(e *Entry) { e.EgressHash.KeyDeletedAfter = 0 },
		"no terms":              func(e *Entry) { e.EgressHash = nil },
		"the extender pool too": func(e *Entry) { e.Extender = NewExtenders(1, 1, 1, 1).Extender },
		"capture the flag too": func(e *Entry) {
			e.Ctf = NewCaptureTheFlagMixed(964, 25, 1, 15, common.HexToAddress(testCarry), 5).Ctf
		},
		"as version 1": func(e *Entry) { e.Version = V1 },
		"as version 3": func(e *Entry) { e.Version = V3 },
		"operator 0":   func(e *Entry) { e.NoID = 0 },
	} {
		entry := NewEgressHashScheme(testChain, testNetuid, 1, 15)
		change(entry)
		if line, err := entry.Line(); err == nil {
			t.Errorf("%s: wrote %q", name, line)
		}
		if err := entry.Sign(key); err == nil {
			t.Errorf("%s: signed", name)
		}
		good := signed(t, key, mustParse(t, egressHashLine))
		entry.Signature = good.Signature
		if err := entry.Verify(testChain, testNetuid, signer); err == nil {
			t.Errorf("%s: verified under the line's signature", name)
		}
	}
	// Another version's entry holding the scheme's terms writes no line either.
	for _, entry := range []*Entry{
		NewExtenders(testChain, testNetuid, 1, 8),
		NewCaptureTheFlag(testChain, testNetuid, 1, 8, common.HexToAddress(testCarry)),
		NewCaptureTheFlagMixed(testChain, testNetuid, 1, 12, common.HexToAddress(testCarry), 5),
	} {
		terms := egressHashTerms()
		entry.EgressHash = &terms
		if line, err := entry.Line(); err == nil {
			t.Errorf("v%d with the scheme's terms: wrote %q", entry.Version, line)
		}
	}
}

// A signature binds the line: the first epoch, the operator and the deployment.
func TestTheSignatureBindsTheEgressHashLine(t *testing.T) {
	key, signer := testKey(t)
	entry := signed(t, key, mustParse(t, egressHashLine))
	if err := entry.Verify(testChain, testNetuid, signer); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Entry){
		"first epoch": func(e *Entry) { e.FromEpoch++ },
		"operator":    func(e *Entry) { e.NoID = 2 },
		"chain":       func(e *Entry) { e.ChainID = 945 },
		"subnet":      func(e *Entry) { e.Netuid = 26 },
	} {
		changed := entry.clone()
		change(changed)
		if err := changed.Verify(changed.ChainID, changed.Netuid, signer); err == nil {
			t.Fatalf("%s: a changed entry verified", name)
		}
	}
}

// Version 4 is its own kind: it is in force from its first epoch for its operator,
// beside the extender pool's and capture the flag's entries, and replaces neither.
func TestTheEgressHashEntryIsItsOwnKind(t *testing.T) {
	key, signer := testKey(t)
	mixed, err := NewCaptureTheFlagMixed(testChain, testNetuid, 1, 12, common.HexToAddress(testCarry), 5).Line()
	if err != nil {
		t.Fatal(err)
	}
	file := verifiedFile(t, fileText(t, key,
		extendersLine(t, 1, 8),
		ctfLineAt(t, 1, 8),
		mixed,
		egressHashLineAt(t, 1, 15),
		egressHashLineAt(t, 2, 15),
		egressHashLineAt(t, 1, 20),
	), signer)
	for _, c := range []struct {
		noID, epoch                uint64
		extenders, ctf, egressHash int64
	}{
		{noID: 1, epoch: 8, extenders: 8, ctf: 8, egressHash: -1},
		{noID: 1, epoch: 14, extenders: 8, ctf: 12, egressHash: -1},
		{noID: 1, epoch: 15, extenders: 8, ctf: 12, egressHash: 15},
		{noID: 1, epoch: 19, extenders: 8, ctf: 12, egressHash: 15},
		{noID: 1, epoch: 20, extenders: 8, ctf: 12, egressHash: 20},
		{noID: 1, epoch: 1 << 40, extenders: 8, ctf: 12, egressHash: 20},
		{noID: 2, epoch: 14, extenders: -1, ctf: -1, egressHash: -1},
		{noID: 2, epoch: 15, extenders: -1, ctf: -1, egressHash: 15},
		{noID: 3, epoch: 100, extenders: -1, ctf: -1, egressHash: -1},
	} {
		in, err := file.At(c.noID, c.epoch, nil)
		if err != nil {
			t.Fatal(err)
		}
		if fromEpoch(in.Extenders) != c.extenders || fromEpoch(in.CaptureTheFlag) != c.ctf || fromEpoch(in.EgressHash) != c.egressHash {
			t.Errorf("no %d, epoch %d: extenders from %d, ctf from %d, egress hash from %d; want %d, %d and %d", c.noID, c.epoch,
				fromEpoch(in.Extenders), fromEpoch(in.CaptureTheFlag), fromEpoch(in.EgressHash), c.extenders, c.ctf, c.egressHash)
		}
		if in.EgressHash != nil && (in.EgressHash.Kind() != KindEgressHash || in.EgressHash.NoID != c.noID || in.EgressHash.Verify(testChain, testNetuid, signer) != nil) {
			t.Errorf("no %d, epoch %d: %+v", c.noID, c.epoch, in.EgressHash)
		}
		if in.CaptureTheFlag != nil && in.CaptureTheFlag.Kind() != KindCaptureTheFlag {
			t.Errorf("no %d, epoch %d: a version 4 entry answered for capture the flag", c.noID, c.epoch)
		}
	}
	// Two entries of the kind for one operator from one epoch are refused, and one
	// that takes effect before an entry listed ahead of it.
	if _, err := ParseFile([]byte(fileText(t, key, egressHashLineAt(t, 1, 15), egressHashLineAt(t, 1, 15)))); err == nil {
		t.Fatal("two v4 entries from one epoch")
	}
	if _, err := ParseFile([]byte(fileText(t, key, mixed, egressHashLineAt(t, 1, 11)))); err == nil {
		t.Fatal("a v4 entry that takes effect before one listed ahead of it")
	}
	// A configured version 4 line stands in where no signed entry of its kind is in
	// force, and only there.
	fallback, err := ParseFallback(testChain, testNetuid, []string{egressHashLineAt(t, 1, 10)})
	if err != nil {
		t.Fatal(err)
	}
	if in, err := file.At(1, 12, fallback); err != nil || in.EgressHash == nil || !in.EgressHash.Configured() || in.EgressHash.FromEpoch != 10 {
		t.Fatalf("%+v %v", in.EgressHash, err)
	}
	if in, err := file.At(1, 15, fallback); err != nil || in.EgressHash == nil || in.EgressHash.Configured() || in.EgressHash.FromEpoch != 15 {
		t.Fatalf("%+v %v", in.EgressHash, err)
	}
}
