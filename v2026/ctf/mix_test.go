package ctf

// Tests of the mixed draw and the award cap (CAPTURETHEFLAG-DRAW-MIX.md): a
// party that can forge drand's rounds cannot choose a draw's winner without
// the operator's draw secret, an auditor reproduces a mixed draw from the
// published objects alone, and no award, one win in one country and role, is
// more than the award cap.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/urfoundation/sn/v2026/ledger"
)

// testDrawSecret is the operator's draw secret in these tests. Fixed bytes
// keep the tests deterministic; the server derives each epoch's secret from a
// key it keeps private.
var testDrawSecret = bytes.Repeat([]byte{0x5c}, DrawSecretBytes)

var mixedRules = Rules{Mixed: true}

// mixedCensus is census c with the test draw secret.
func mixedCensus(c *Census) *Census {
	c.Secret = testDrawSecret
	return c
}

// frCensus has n provider units in FR, unit i holding client i, so a draw
// there has n units for its five slots.
func frCensus(k uint64, n int) *Census {
	c := &Census{NoID: testNoID, Epoch: k}
	for i := 1; i <= n; i++ {
		c.Candidates = append(c.Candidates, provider(i, "fr", i))
	}
	return c
}

// frWinners returns the units that win FR's provider draw with seed.
func frWinners(candidates []Candidate, seed [32]byte) [][32]byte {
	d := DrawCensus(candidates, seed, nil)
	var units [][32]byte
	for _, w := range d.Winners[PotIndex(cc("fr").Index(), RoleProvider)] {
		units = append(units, w.Unit)
	}
	return units
}

// testColdkeys gives clients 1 to 64 coldkeys 1 to 64.
var testColdkeys = func() map[[16]byte][32]byte {
	out := map[[16]byte][32]byte{}
	for n := 1; n <= 64; n++ {
		out[id(n)] = key(n)
	}
	return out
}()

// firstBuild builds a pool's first root, for epoch k alone, with the epoch's
// rules; the census objects given include whatever the operator supplies.
func firstBuild(t *testing.T, k uint64, rules Rules, census *committed, objects ledger.Objects, f uint64) (*Ledger, BuildInput) {
	t.Helper()
	input := EpochInput{Epoch: k, Rules: rules, Pulse: testPulse(DrawRound(census.time)), Coldkeys: testColdkeys}
	input.Census = &CensusInput{Hash: census.objects.Hash, Block: census.block, Time: census.time, Objects: objects}
	in := BuildInput{NoID: testNoID, ChainID: testChainID, Netuid: testNetuid, Epoch: k, FirstEpoch: k, CarryColdkey: carryKey,
		Epochs: []EpochInput{input}, FundedThrough: map[uint64]uint256.Int{k: u(f)}}
	l, err := Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return l, in
}

// verifyFirst audits a pool's first root for epoch k, reading objects only
// through fetcher.
func verifyFirst(t *testing.T, l *Ledger, k uint64, rules Rules, census *committed, fetcher ledger.Objects, f uint64) *Result {
	t.Helper()
	res, err := Verify(context.Background(), VerifyInput{
		NoID: testNoID, ChainID: testChainID, Netuid: testNetuid, FirstEpoch: k, CarryColdkey: carryKey,
		Pending: l.Commit, FundedThrough: map[uint64]uint256.Int{k: u(f)},
		Epochs:  map[uint64]EpochFacts{k: {Rules: rules, Census: census.facts(), Pulse: testPulse(DrawRound(census.time))}},
		Fetcher: fetcher, Custody: ledger.NewMemoryCustody(), MaxFetchBytes: ledger.DefaultMaxFetchBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A mixed census commits its draw secret by reference, last in its header,
// and the secret is not among the objects published before the commitment.
// A v1 header naming a secret, or a v2 header naming none, is not canonical.
func TestMixedCensusCommitsTheSecret(t *testing.T) {
	objects, err := EncodeCensus(mixedCensus(epochCensus(8)))
	if err != nil {
		t.Fatal(err)
	}
	secret := ledger.RefOf(testDrawSecret)
	if objects.Secret == nil || *objects.Secret != secret {
		t.Fatalf("secret reference %v", objects.Secret)
	}
	if !bytes.HasPrefix(objects.Header, []byte(`{"schema":"urnetwork-ctf-census-v2",`)) || !bytes.HasSuffix(objects.Header, []byte(`,"secret":"`+secret.String()+`"}`)) {
		t.Fatalf("header %s", objects.Header)
	}
	for ref, data := range objects.Objects {
		if ref == secret || bytes.Equal(data, testDrawSecret) {
			t.Fatal("the draw secret is among the objects published before the commitment")
		}
	}
	h, err := DecodeCensusHeader(objects.Header)
	if err != nil || h.Secret == nil || *h.Secret != secret {
		t.Fatalf("decoded header %+v: %v", h, err)
	}
	// Before the reveal the census decodes without its secret; after it, with.
	c, err := DecodeCensus(objects.Header, objects.Objects)
	if err != nil || c.Secret != nil {
		t.Fatalf("before the reveal: %v %x", err, c.Secret)
	}
	revealed := maps.Clone(objects.Objects)
	revealed[secret] = testDrawSecret
	if c, err = DecodeCensus(objects.Header, revealed); err != nil || !bytes.Equal(c.Secret, testDrawSecret) {
		t.Fatalf("after the reveal: %v %x", err, c.Secret)
	}

	plain, err := EncodeCensus(epochCensus(8))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Secret != nil || bytes.Contains(plain.Header, []byte(`"secret"`)) || plain.Hash == objects.Hash {
		t.Fatalf("v1 header %s", plain.Header)
	}
	for name, header := range map[string][]byte{
		"v1 naming a secret": bytes.Replace(objects.Header, []byte(CensusSchemaMixed), []byte(CensusSchema), 1),
		"v2 naming none":     bytes.Replace(plain.Header, []byte(CensusSchema), []byte(CensusSchemaMixed), 1),
	} {
		if _, err := DecodeCensusHeader(header); !errors.Is(err, ErrCensusNotCanonical) {
			t.Errorf("%s: %v", name, err)
		}
	}
	short := epochCensus(8)
	short.Secret = testDrawSecret[:DrawSecretBytes-1]
	if _, err := EncodeCensus(short); !errors.Is(err, ErrDrawSecret) {
		t.Fatalf("a 31-byte secret: %v", err)
	}
}

// A mixed seed is keccak256 of exactly the documented bytes: the v1 seed's
// input, under its own domain, and the draw secret. Every input moves it.
func TestSeedMixed(t *testing.T) {
	census := ledger.RefOf([]byte("census"))
	var randomness, secret [32]byte
	for i := range randomness {
		randomness[i], secret[i] = byte(i), byte(0xa0+i)
	}
	seed := SeedMixed(964, 25, PoolID(1), 8, census, randomness, secret)
	var b []byte
	b = append(b, "urnetwork/ctf-draw/v2"...)
	b = binary.BigEndian.AppendUint64(b, 964)
	b = binary.BigEndian.AppendUint16(b, 25)
	b = binary.BigEndian.AppendUint64(b, 4_294_967_297)
	b = binary.BigEndian.AppendUint64(b, 8)
	b = append(b, census[:]...)
	b = append(b, randomness[:]...)
	b = append(b, secret[:]...)
	if len(b) != 21+8+2+8+8+32+32+32 || [32]byte(crypto.Keccak256(b)) != seed {
		t.Fatal("seed")
	}
	if got, want := hex.EncodeToString(seed[:]), "147f153c70bcec6989f01dfb85224cc941437e77c38a581a9c7f8f968a3f16a1"; got != want {
		t.Errorf("seed %s, pinned %s", got, want)
	}
	var otherSecret [32]byte
	otherSecret[31] = 1
	others := [][32]byte{
		Seed(964, 25, PoolID(1), 8, census, randomness),
		SeedMixed(965, 25, PoolID(1), 8, census, randomness, secret),
		SeedMixed(964, 26, PoolID(1), 8, census, randomness, secret),
		SeedMixed(964, 25, PoolID(2), 8, census, randomness, secret),
		SeedMixed(964, 25, PoolID(1), 9, census, randomness, secret),
		SeedMixed(964, 25, PoolID(1), 8, ledger.RefOf([]byte("other")), randomness, secret),
		SeedMixed(964, 25, PoolID(1), 8, census, secret, secret),
		SeedMixed(964, 25, PoolID(1), 8, census, randomness, otherSecret),
	}
	for i, other := range others {
		if other == seed {
			t.Fatalf("input %d does not move the seed", i)
		}
	}
}

// The threat the mix answers. A party that can forge drand's signatures
// knows every round's randomness before drand publishes it, and the census,
// which is published before its commitment. The test grants it the worst
// case: it chooses which of 160 rounds seeds the draw. With drand alone it
// then makes a unit of its choice win, every time. With the operator's draw
// secret mixed in it can evaluate the draw only against a guess of the
// secret: its picks win at chance, and it never predicts the winners.
func TestForgedDrandCannotPickWinner(t *testing.T) {
	withTestKey(t) // the forger holds drand's signing key
	const units, tries = 40, 160
	poolID := PoolID(testNoID)
	// randomness is try i's round: its census time, whose draw round it is,
	// and the round's randomness, which the forger computes in advance.
	randomness := func(i int) (uint64, [32]byte) {
		round := testRound + uint64(i)
		time := RoundTime(round) - DrawDelay
		if DrawRound(time) != round {
			t.Fatalf("time %d draws round %d, not %d", time, DrawRound(time), round)
		}
		return time, testPulse(round).Randomness()
	}
	// grind returns, per target unit, the first try whose seed makes it win.
	grind := func(candidates []Candidate, seed func(r [32]byte) [32]byte) []int {
		picks := make([]int, units+1)
		for target := 1; target <= units; target++ {
			picks[target] = -1
			for i := range tries {
				_, r := randomness(i)
				if slices.Contains(frWinners(candidates, seed(r)), unitHash(target)) {
					picks[target] = i
					break
				}
			}
		}
		return picks
	}

	// Drand alone: the forger finds a round that makes each target win.
	plain, err := EncodeCensus(frCensus(8, units))
	if err != nil {
		t.Fatal(err)
	}
	candidates := frCensus(8, units).Candidates
	plainPicks := grind(candidates, func(r [32]byte) [32]byte { return Seed(testChainID, testNetuid, poolID, 8, plain.Hash, r) })
	for target := 1; target <= units; target++ {
		if plainPicks[target] < 0 {
			t.Fatalf("drand alone: no round of %d makes unit %d win", tries, target)
		}
	}

	// Mixed: the forger grinds against its guess of the secret. Its picks
	// win only at chance (5 of 40 units win any draw, so 5 hits are
	// expected), and its prediction is never the draw.
	mixed, err := EncodeCensus(mixedCensus(frCensus(8, units)))
	if err != nil {
		t.Fatal(err)
	}
	var guess [32]byte
	forged := func(r [32]byte) [32]byte { return SeedMixed(testChainID, testNetuid, poolID, 8, mixed.Hash, r, guess) }
	mixedPicks := grind(candidates, forged)
	hits, predicted := 0, 0
	for target := 1; target <= units; target++ {
		if mixedPicks[target] < 0 {
			t.Fatalf("mixed: the forger found no round for unit %d", target)
		}
		_, r := randomness(mixedPicks[target])
		actual := frWinners(candidates, SeedMixed(testChainID, testNetuid, poolID, 8, mixed.Hash, r, [32]byte(testDrawSecret)))
		if slices.Contains(actual, unitHash(target)) {
			hits++
		}
		if slices.Equal(actual, frWinners(candidates, forged(r))) {
			predicted++
		}
	}
	if hits > 12 || predicted != 0 {
		t.Fatalf("mixed: the forger's picks won %d of %d draws, and it predicted %d", hits, units, predicted)
	}
	t.Logf("drand alone: the forger picked %d of %d winners; mixed: %d of %d", units, units, hits, units)

	// The composed path: the round the forger chose for its unit 7 seeds the
	// draw. Built by drand alone, unit 7 wins; built mixed, the winners are
	// those of the secret's seed, not the forger's prediction.
	time, _ := randomness(plainPicks[7])
	plainCommitted := commit(t, frCensus(8, units), time)
	built, _ := firstBuild(t, 8, Rules{}, plainCommitted, maps.Clone(plainCommitted.objects.Objects), 2490*1_000_000)
	if !awarded(built.Epochs[0], unitHash(7)) {
		t.Fatal("drand alone: the forger's round did not award its unit")
	}
	time, r := randomness(mixedPicks[7])
	mixedCommitted := commit(t, mixedCensus(frCensus(8, units)), time)
	objects := maps.Clone(mixedCommitted.objects.Objects)
	objects[*mixedCommitted.objects.Secret] = testDrawSecret
	built, _ = firstBuild(t, 8, mixedRules, mixedCommitted, objects, 2490*1_000_000)
	e := built.Epochs[0]
	if !e.Mixed || e.Secret != [32]byte(testDrawSecret) || e.Randomness != r || e.Seed != SeedMixed(testChainID, testNetuid, poolID, 8, mixed.Hash, r, [32]byte(testDrawSecret)) {
		t.Fatalf("mixed epoch: mixed %t seed %x", e.Mixed, e.Seed)
	}
	var winners [][32]byte
	for _, a := range e.Awards {
		winners = append(winners, a.Unit)
	}
	if !slices.Equal(winners, frWinners(candidates, e.Seed)) || slices.Equal(winners, frWinners(candidates, forged(r))) {
		t.Fatalf("mixed winners %x", winners)
	}
}

// awarded reports whether unit has an award in e.
func awarded(e *EpochResult, unit [32]byte) bool {
	for _, a := range e.Awards {
		if a.Unit == unit {
			return true
		}
	}
	return false
}

// An auditor reproduces a mixed draw from the published objects alone: the
// root publishes the draw secret its census committed, and anyone recomputes
// the winners from the census, the secret and drand's pulse. A withheld or
// substituted secret is missing, never a reason to approve or to cancel the
// draw, and an auditor holding the other rules refuses the root.
func TestMixedDrawReproducedFromPublishedObjects(t *testing.T) {
	withTestKey(t)
	const f = 2490*1_000_000 + 3
	census := commit(t, mixedCensus(epochCensus(8)), testTime)
	secret := *census.objects.Secret
	objects := maps.Clone(census.objects.Objects)
	objects[secret] = testDrawSecret
	l, in := firstBuild(t, 8, mixedRules, census, objects, f)
	if data, ok := l.Objects[secret]; !ok || !bytes.Equal(data, testDrawSecret) {
		t.Fatal("the root does not publish the draw secret")
	}
	expectPass(t, verifyFirst(t, l, 8, mixedRules, census, l.Objects, f))

	// Anyone recomputes the winners from the published objects.
	header, err := DecodeHeader(l.Header)
	if err != nil {
		t.Fatal(err)
	}
	published, err := DecodeCensus(l.Objects[*header.Epochs[0].Census], l.Objects)
	if err != nil || !bytes.Equal(published.Secret, testDrawSecret) {
		t.Fatalf("published census: %v", err)
	}
	pulse := testPulse(header.Epochs[0].Round)
	if err := pulse.Verify(); err != nil || header.Epochs[0].Round != DrawRound(census.time) {
		t.Fatalf("pulse of round %d: %v", header.Epochs[0].Round, err)
	}
	seed := SeedMixed(testChainID, testNetuid, PoolID(testNoID), 8, census.objects.Hash, pulse.Randomness(), [32]byte(published.Secret))
	draw := DrawCensus(published.Candidates, seed, nil)
	rows, err := DecodeAwards(l.Objects[header.Epochs[0].Awards])
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for role := RoleProvider; role <= RoleExtender; role++ {
		for c := range NumCountries {
			for _, w := range draw.Winners[PotIndex(c, role)] {
				if i >= len(rows) || rows[i].Unit != w.Unit || rows[i].ClientID != w.ClientID || rows[i].Rank != w.Rank {
					t.Fatalf("award row %d is not the recomputed winner %+v", i, w)
				}
				i++
			}
		}
	}
	if i != len(rows) || i == 0 {
		t.Fatalf("%d winners, %d rows", i, len(rows))
	}

	// Withheld, or served with other bytes: missing, so no approval.
	withheld := maps.Clone(l.Objects)
	delete(withheld, secret)
	other := maps.Clone(l.Objects)
	other[secret] = bytes.Repeat([]byte{0x01}, DrawSecretBytes)
	for name, fetcher := range map[string]ledger.Objects{"withheld": withheld, "other bytes": other} {
		res := verifyFirst(t, l, 8, mixedRules, census, fetcher, f)
		if res.Err == nil || res.Action() == ledger.ActionApprove || !slices.Contains(res.Missing, secret) {
			t.Errorf("%s secret: check %v action %v missing %v: %v", name, res.Check, res.Action(), res.Missing, res.Err)
		}
	}
	// An auditor holding the rules of drand alone finds this census not
	// canonical, so no draw, and refuses a root that drew it.
	expectFailure(t, verifyFirst(t, l, 8, Rules{}, census, l.Objects, f), CheckSeed, ErrRound)

	// The builder needs the secret to draw.
	in.Epochs[0].Census.Objects = maps.Clone(census.objects.Objects)
	if _, err := Build(context.Background(), in); !errors.Is(err, ErrCensusUnavailable) {
		t.Fatalf("a build without the secret: %v", err)
	}
}

// The epoch's rules decide the census schema: a census without a draw secret
// under mixed rules, or with one under the rules of drand alone, gives no
// draw, and so does a committed secret that is not 32 bytes. Build and Verify
// agree on each.
func TestMixedRulesBindTheCensus(t *testing.T) {
	withTestKey(t)
	const f = 2490 * 1_000_000
	plain := commit(t, epochCensus(8), testTime)
	mixed := commit(t, mixedCensus(epochCensus(8)), testTime)
	revealed := maps.Clone(mixed.objects.Objects)
	revealed[*mixed.objects.Secret] = testDrawSecret

	// A secret of 33 bytes, and the empty object, committed in place of one.
	long := append(bytes.Clone(testDrawSecret), 0)
	withSecret := func(secret []byte) (*committed, ledger.Objects) {
		header := bytes.Replace(mixed.objects.Header, []byte(mixed.objects.Secret.String()), []byte(ledger.RefOf(secret).String()), 1)
		c := &committed{objects: &CensusObjects{Hash: ledger.RefOf(header), Header: header, Objects: maps.Clone(mixed.objects.Objects)}, time: testTime, block: mixed.block}
		delete(c.objects.Objects, mixed.objects.Hash)
		c.objects.Objects[c.objects.Hash] = header
		objects := maps.Clone(c.objects.Objects)
		if len(secret) > 0 {
			objects[ledger.RefOf(secret)] = secret
		}
		return c, objects
	}
	longCensus, longObjects := withSecret(long)
	emptyCensus, emptyObjects := withSecret(nil)

	for _, c := range []struct {
		name    string
		rules   Rules
		census  *committed
		objects ledger.Objects
		want    error
	}{
		{"v1 census, mixed rules", mixedRules, plain, plain.objects.Objects, ErrCensusRules},
		{"v2 census, drand alone", Rules{}, mixed, revealed, ErrCensusRules},
		{"a 33-byte secret", mixedRules, longCensus, longObjects, ErrDrawSecret},
		{"the empty secret", mixedRules, emptyCensus, emptyObjects, ErrDrawSecret},
	} {
		l, _ := firstBuild(t, 8, c.rules, c.census, maps.Clone(c.objects), f)
		e := l.Epochs[0]
		if e.Drawn || !errors.Is(e.CensusErr, c.want) || len(e.Awards) != 0 {
			t.Errorf("%s: drawn %t, %v", c.name, e.Drawn, e.CensusErr)
			continue
		}
		res := verifyFirst(t, l, 8, c.rules, c.census, l.Objects, f)
		if res.Err != nil {
			t.Errorf("%s: the auditor disagrees: %v %v", c.name, res.Check, res.Err)
		}
	}
	// The drawn controls.
	for _, c := range []struct {
		name    string
		rules   Rules
		census  *committed
		objects ledger.Objects
	}{
		{"v1 census, drand alone", Rules{}, plain, plain.objects.Objects},
		{"v2 census, mixed rules", mixedRules, mixed, revealed},
	} {
		l, _ := firstBuild(t, 8, c.rules, c.census, maps.Clone(c.objects), f)
		if e := l.Epochs[0]; !e.Drawn || e.Mixed != c.rules.Mixed || e.CensusErr != nil {
			t.Errorf("%s: drawn %t mixed %t, %v", c.name, e.Drawn, e.Mixed, e.CensusErr)
		}
		expectPass(t, verifyFirst(t, l, 8, c.rules, c.census, l.Objects, f))
	}
}

// buildCapped is the worked example's epoch (§6) over its root, drawn mixed
// under an award cap, with the carry's return or without.
func buildCapped(t *testing.T, awardCap uint256.Int, recycled uint64) (*Ledger, func(Rules, *Ledger) *Result) {
	t.Helper()
	withTestKey(t)
	ctx := context.Background()
	base := newExampleRoot(t)
	census := commit(t, mixedCensus(exampleCensus(9)), testTime)
	objects := maps.Clone(census.objects.Objects)
	objects[*census.objects.Secret] = testDrawSecret
	f := uint64(exampleFresh) + recycled
	rules := Rules{Mixed: true, AwardCap: awardCap}
	in := BuildInput{
		NoID: testNoID, ChainID: testChainID, Netuid: testNetuid, Epoch: 9, FirstEpoch: testFirst, CarryColdkey: carryKey,
		Previous: base.previous,
		Epochs: []EpochInput{{
			Epoch: 9, Rules: rules, Census: &CensusInput{Hash: census.objects.Hash, Block: census.block, Time: census.time, Objects: objects},
			Pulse: testPulse(testRound), Recycled: u(recycled), Coldkeys: coldkeysOf(func(n uint64) [32]byte { return key(int(n)) }, exampleCensus(9)),
		}},
		FundedThrough: map[uint64]uint256.Int{9: sum(base.previous.Root.Total, u(f))},
	}
	l, err := Build(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	audit := func(rules Rules, l *Ledger) *Result {
		published := maps.Clone(base.objects)
		maps.Copy(published, l.Objects)
		res, err := Verify(ctx, VerifyInput{
			NoID: testNoID, ChainID: testChainID, Netuid: testNetuid, FirstEpoch: testFirst, CarryColdkey: carryKey,
			Pending: l.Commit, Previous: &base.previous.Root, FundedThrough: in.FundedThrough,
			Epochs:  map[uint64]EpochFacts{9: {Rules: rules, Census: census.facts(), Pulse: testPulse(testRound), Recycled: u(recycled)}},
			Fetcher: published, Custody: ledger.NewMemoryCustody(), MaxFetchBytes: ledger.DefaultMaxFetchBytes,
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	return l, audit
}

// checkCap checks that no award of e exceeds the cap, that the cap held back
// exactly what the uncapped walk would have paid beyond it, and that the
// root still conserves every rao: paid plus the carry account is the funding.
func checkCap(t *testing.T, l, uncapped *Ledger, awardCap uint256.Int) {
	t.Helper()
	e, open := l.Epochs[0], uncapped.Epochs[0]
	if !e.AwardCap.Eq(&awardCap) || len(e.Awards) != len(open.Awards) {
		t.Fatalf("cap %s, %d awards", e.AwardCap.Dec(), len(e.Awards))
	}
	var held uint256.Int
	for i := range e.Awards {
		a, b := &e.Awards[i], &open.Awards[i]
		var took, would uint256.Int
		took.Add(&a.Slot, &a.Pot)
		would.Add(&b.Slot, &b.Pot)
		if took.Gt(&awardCap) || a.Unit != b.Unit || a.Deferred != (!e.Matured && !a.Pot.IsZero()) {
			t.Fatalf("award %d: took %s of cap %s", i, took.Dec(), awardCap.Dec())
		}
		want := would
		if want.Gt(&awardCap) {
			want = awardCap
		}
		if !took.Eq(&want) {
			t.Fatalf("award %d: took %s, want %s", i, took.Dec(), want.Dec())
		}
		var diff uint256.Int
		diff.Sub(&would, &took)
		held.Add(&held, &diff)
	}
	if !e.Held.Eq(&held) {
		t.Fatalf("held %s, want %s", e.Held.Dec(), held.Dec())
	}
	// What the cap held back stays in the pots.
	var carriedMore uint256.Int
	carriedMore.Sub(&e.Carried, &open.Carried)
	if !carriedMore.Eq(&held) {
		t.Fatalf("the pots carry %s more, the cap held %s", carriedMore.Dec(), held.Dec())
	}
	var all uint256.Int
	for _, d := range l.Deltas {
		all.Add(&all, &d.Delta)
	}
	if !all.Eq(&e.Funding) || !l.Commit.Total.Eq(&uncapped.Commit.Total) {
		t.Fatalf("deltas %s, funding %s", all.Dec(), e.Funding.Dec())
	}
}

// The per-draw prize cap holds: at 1 α, the worked example's TM winner, who
// would take 2.45 α, takes 1 α (its slot amount and 0.95 α of its pot share),
// and the 1.45 α held back stays in TM's pot; every other award is below the
// cap and unchanged. The auditor recomputes the cap, so it refuses an
// uncapped root under capped rules and a capped root under uncapped rules.
func TestAwardCapHolds(t *testing.T) {
	owed := uint64(0)
	for _, v := range examplePots {
		owed += v
	}
	awardCap := AlphaRao(1)
	if awardCap.Uint64() != 1_000_000_000 {
		t.Fatalf("1 α is %s rao", awardCap.Dec())
	}
	l, audit := buildCapped(t, awardCap, owed)
	uncapped, _ := buildCapped(t, uint256.Int{}, owed)
	checkCap(t, l, uncapped, awardCap)
	e := l.Epochs[0]
	tm := examplePot("tm", RoleProvider)
	if p := e.Pots[tm]; p.In.Uint64() != 12_006_415_000 || p.Out.Uint64() != 9_797_234_640+1_449_308_660 {
		t.Fatalf("TM pot in %s out %s", p.In.Dec(), p.Out.Dec())
	}
	for _, a := range e.Awards {
		if a.Country == cc("tm") && (a.Slot.Uint64() != exampleSlot || a.Pot.Uint64() != 1_000_000_000-exampleSlot) {
			t.Fatalf("TM award slot %s pot %s", a.Slot.Dec(), a.Pot.Dec())
		}
	}
	if e.Held.Uint64() != 1_449_308_660 {
		t.Fatalf("held %s", e.Held.Dec())
	}
	expectPass(t, audit(Rules{Mixed: true, AwardCap: awardCap}, l))
	expectFailure(t, audit(Rules{Mixed: true, AwardCap: awardCap}, uncapped), CheckAmounts, ErrAwardAmount)
	expectFailure(t, audit(Rules{Mixed: true}, l), CheckAmounts, ErrAwardAmount)
}

// A cap below the slot amount caps the slot too, and the slot amount held
// back joins the pot; with the carry late, the pending awards are capped.
func TestAwardCapBelowSlotAndPending(t *testing.T) {
	const awardCap = 10_000_000
	owed := uint64(0)
	for _, v := range examplePots {
		owed += v
	}
	l, audit := buildCapped(t, u(awardCap), owed)
	uncapped, _ := buildCapped(t, uint256.Int{}, owed)
	checkCap(t, l, uncapped, u(awardCap))
	e := l.Epochs[0]
	for _, a := range e.Awards {
		if a.Slot.Uint64() != awardCap || !a.Pot.IsZero() {
			t.Fatalf("award slot %s pot %s", a.Slot.Dec(), a.Pot.Dec())
		}
	}
	// DE's providers had no pot: the five held slot amounts start one.
	if de := e.Pots[examplePot("de", RoleProvider)]; de.Out.Uint64() != 5*(exampleSlot-awardCap) {
		t.Fatalf("DE pot out %s", de.Out.Dec())
	}
	expectPass(t, audit(Rules{Mixed: true, AwardCap: u(awardCap)}, l))

	// The carry is late: TM's pot share waits as a pending award, capped.
	late, lateAudit := buildCapped(t, AlphaRao(1), 0)
	lateOpen, _ := buildCapped(t, uint256.Int{}, 0)
	checkCap(t, late, lateOpen, AlphaRao(1))
	e = late.Epochs[0]
	if e.Matured {
		t.Fatal("matured without the carry")
	}
	for _, p := range e.Pending {
		if p.Country == cc("tm") && p.Amount.Uint64() != 1_000_000_000-exampleSlot {
			t.Fatalf("TM pending %s", p.Amount.Dec())
		}
	}
	expectPass(t, lateAudit(Rules{Mixed: true, AwardCap: AlphaRao(1)}, late))
}
