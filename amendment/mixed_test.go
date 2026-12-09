package amendment

// Tests of version 3, capture the flag with a mixed draw and an award cap
// (CAPTURETHEFLAG-DRAW-MIX.md).

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// ctfMixedLine is CAPTURETHEFLAG-DRAW-MIX.md's line, with testCarry in place of
// the carry contract.
const ctfMixedLine = "UR settlement amendment v3: chain 964, sn 25, no 1, from epoch 12, capture the flag, ctf pool 4294967297, carry " + testCarry + ", shares pool 4/10 ctf 1/10 head 5/10, head cedes to pool, slots 5 providers 5 extenders, countries iso 3166-1 249, presence half epoch, units egress prefix, draw drand quicknet 60s after census mixed with operator secret committed in census, award cap 5 alpha"

// The design's version 3 line reads as version 2's terms, the mixed draw and a
// 5 α award cap; the constructor writes it, and "no award cap" is a line too.
func TestTheMixedLineParses(t *testing.T) {
	entry := mustParse(t, ctfMixedLine)
	want := CtfTerms{
		CtfPool:         4_294_967_297,
		Carry:           common.HexToAddress(testCarry),
		Shares:          Shares{Pool: Ratio{Num: 4, Den: 10}, Ctf: Ratio{Num: 1, Den: 10}, Head: Ratio{Num: 5, Den: 10}},
		HeadCedesToPool: true,
		ProviderSlots:   5,
		ExtenderSlots:   5,
		Countries:       249,
		Presence:        Ratio{Num: 1, Den: 2},
		Units:           UnitsEgressPrefix,
		DrawDelay:       time.Minute,
		MixedDraw:       true,
		AwardCapRao:     5_000_000_000,
	}
	if entry.Version != V3 || entry.Kind() != KindCaptureTheFlag || entry.Ctf == nil || *entry.Ctf != want || entry.Extender != nil || entry.FromEpoch != 12 || entry.Ctf.AwardCapAlpha() != 5 {
		t.Fatalf("%+v %+v", entry, entry.Ctf)
	}
	written, err := NewCaptureTheFlagMixed(964, 25, 1, 12, common.HexToAddress(testCarry), 5).Line()
	if err != nil || written != ctfMixedLine {
		t.Fatalf("got  %q, %v\nwant %q", written, err, ctfMixedLine)
	}
	uncapped := strings.Replace(ctfMixedLine, "award cap 5 alpha", "no award cap", 1)
	entry = mustParse(t, uncapped)
	if !entry.Ctf.MixedDraw || entry.Ctf.AwardCapRao != 0 {
		t.Fatalf("%+v", entry.Ctf)
	}
	if written, err := NewCaptureTheFlagMixed(964, 25, 1, 12, common.HexToAddress(testCarry), 0).Line(); err != nil || written != uncapped {
		t.Fatalf("got %q, %v", written, err)
	}
	// Version 2's terms are not version 3's.
	if v2 := mustParse(t, ctfLine); v2.Ctf.MixedDraw || v2.Ctf.AwardCapRao != 0 {
		t.Fatalf("%+v", v2.Ctf)
	}
	// And it is the line the design documents give, the carry contract aside.
	for _, document := range []string{"../CAPTURETHEFLAG-DRAW-MIX.md", "../CAPTURETHEFLAG.md"} {
		raw, err := os.ReadFile(document)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), strings.Replace(ctfMixedLine, testCarry, "0x<carry contract>", 1)) {
			t.Fatalf("%s does not give the line", document)
		}
	}
}

// Every operator, epoch and cap a version 3 line can state reads back as written,
// within a line's length.
func TestTheMixedVariableTerms(t *testing.T) {
	for _, entry := range []*Entry{
		NewCaptureTheFlagMixed(964, 25, 2, 9, common.HexToAddress(testCarry), 1),
		NewCaptureTheFlagMixed(964, 25, 1, 12, common.HexToAddress(testCarry), 0),
		NewCaptureTheFlagMixed(1<<64-1, 65_535, 4_294_967_295, 1<<64-1, common.HexToAddress(testCarry), MaxAwardCapAlpha),
	} {
		line, err := entry.Line()
		if err != nil {
			t.Fatal(err)
		}
		if len(line) > maxLineBytes {
			t.Fatalf("%d bytes", len(line))
		}
		parsed := mustParse(t, line)
		if *parsed.Ctf != *entry.Ctf || parsed.NoID != entry.NoID || parsed.FromEpoch != entry.FromEpoch || parsed.Version != V3 {
			t.Fatalf("%+v", parsed.Ctf)
		}
	}
}

// Almost-right version 3 lines are refused: the cap's words and number exactly,
// and the draw's words of the version.
func TestMixedNearMissLinesAreRefused(t *testing.T) {
	v3 := ctfMixedLine
	misses := map[string]string{
		"cap 0":                   strings.Replace(v3, "award cap 5 alpha", "award cap 0 alpha", 1),
		"cap with a leading zero": strings.Replace(v3, "award cap 5 alpha", "award cap 05 alpha", 1),
		"cap over the bound":      strings.Replace(v3, "award cap 5 alpha", "award cap 1000000001 alpha", 1),
		"cap in tenths":           strings.Replace(v3, "award cap 5 alpha", "award cap 0.5 alpha", 1),
		"negative cap":            strings.Replace(v3, "award cap 5 alpha", "award cap -5 alpha", 1),
		"cap without its unit":    strings.Replace(v3, "award cap 5 alpha", "award cap 5", 1),
		"cap in rao":              strings.Replace(v3, "award cap 5 alpha", "award cap 5000000000 rao", 1),
		"capital Alpha":           strings.Replace(v3, "award cap 5 alpha", "award cap 5 Alpha", 1),
		"the α sign":              strings.Replace(v3, "award cap 5 alpha", "award cap 5 α", 1),
		"no cap clause":           strings.Replace(v3, ", award cap 5 alpha", "", 1),
		"two cap clauses":         v3 + ", no award cap",
		"none, misspelled":        strings.Replace(v3, "award cap 5 alpha", "no cap", 1),
		"version 2's draw":        strings.Replace(v3, " mixed with operator secret committed in census", "", 1),
		"the mixed draw in v2":    strings.Replace(ctfLine, "after census", "after census mixed with operator secret committed in census", 1),
		"a cap in v2":             ctfLine + ", award cap 5 alpha",
		"version 4":               strings.Replace(v3, " v3:", " v4:", 1),
	}
	for name, line := range misses {
		if entry, err := ParseLine(line); err == nil {
			t.Errorf("%s: read as %+v", name, entry.Ctf)
		}
	}
}

// An entry whose terms a version 3 line does not state writes no line.
func TestTermsAMixedLineDoesNotStateAreRefused(t *testing.T) {
	for name, change := range map[string]func(*Entry){
		"v3 drawn by drand alone":  func(e *Entry) { e.Ctf.MixedDraw = false },
		"a cap of part of an α":    func(e *Entry) { e.Ctf.AwardCapRao += 1 },
		"a cap over the bound":     func(e *Entry) { e.Ctf.AwardCapRao = (MaxAwardCapAlpha + 1) * raoPerAlpha },
		"v2 with a mixed draw":     func(e *Entry) { e.Version = V2 },
		"v2 with an award cap":     func(e *Entry) { e.Version, e.Ctf.MixedDraw = V2, false },
		"no carry":                 func(e *Entry) { e.Ctf.Carry = common.Address{} },
		"another draw delay in v3": func(e *Entry) { e.Ctf.DrawDelay = 2 * time.Minute },
	} {
		entry := NewCaptureTheFlagMixed(964, 25, 1, 12, common.HexToAddress(testCarry), 5)
		change(entry)
		if line, err := entry.Line(); err == nil {
			t.Errorf("%s: wrote %q", name, line)
		}
	}
}

// Version 3 is capture the flag's kind, so from its first epoch it replaces a
// version 2 entry of the same operator, and a file holds both in order.
func TestTheMixedEntryReplacesVersion2(t *testing.T) {
	key, signer := testKey(t)
	mixed, err := NewCaptureTheFlagMixed(testChain, testNetuid, 1, 12, common.HexToAddress(testCarry), 5).Line()
	if err != nil {
		t.Fatal(err)
	}
	file := verifiedFile(t, fileText(t, key, ctfLineAt(t, 1, 8), mixed), signer)
	for epoch, want := range map[uint64]Version{8: V2, 11: V2, 12: V3, 1 << 40: V3} {
		in, err := file.At(1, epoch, nil)
		if err != nil || in.CaptureTheFlag == nil || in.CaptureTheFlag.Version != want || in.CaptureTheFlag.Ctf.MixedDraw != (want == V3) {
			t.Fatalf("epoch %d: %+v %v", epoch, in.CaptureTheFlag, err)
		}
	}
	// Two entries of the kind from one epoch are refused, whatever their version.
	if _, err := ParseFile([]byte(fileText(t, key, ctfLineAt(t, 1, 12), mixed))); err == nil {
		t.Fatal("a v2 and a v3 entry from one epoch")
	}
	// A configured version 3 line stands in like a version 2 one.
	fallback, err := ParseFallback(testChain, testNetuid, []string{mixed})
	if err != nil {
		t.Fatal(err)
	}
	empty := verifiedFile(t, fileText(t, key), signer)
	if in, err := empty.At(1, 12, fallback); err != nil || in.CaptureTheFlag == nil || !in.CaptureTheFlag.Configured() || in.CaptureTheFlag.Version != V3 {
		t.Fatalf("%+v %v", in.CaptureTheFlag, err)
	}
}
