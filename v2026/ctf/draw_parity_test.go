// The draw in parity with independent implementations: pulses with
// kilic/bls12-381, where the package verifies with gnark-crypto; seeds and
// tickets with go-ethereum's keccak over byte strings built apart from the
// package's; and the draw itself with a reference that sorts whole pots.
package ctf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bls12-381/fp"
	"github.com/ethereum/go-ethereum/crypto"
	kilic "github.com/kilic/bls12-381"

	"github.com/urfoundation/sn/v2026/crv4"
)

// parityRand returns a generator whose seed is new in every run and logged, so
// each run compares other inputs and a failure can be run again. It is seeded
// so that one number replays the test's inputs.
func parityRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := rand.Uint64()
	t.Logf("parity seed %#x", seed)
	return rand.New(rand.NewPCG(seed, 0))
}

func parityBytes(random *rand.Rand, length int) []byte {
	out := make([]byte, length)
	for i := range out {
		out[i] = byte(random.Uint32())
	}
	return out
}

func parityHash(random *rand.Rand) [32]byte {
	return [32]byte(parityBytes(random, 32))
}

// referenceMessage is H(sha256(round)), the point a quicknet signature
// multiplies.
func referenceMessage(t *testing.T, round uint64) *kilic.PointG1 {
	t.Helper()
	message := sha256.Sum256(new(big.Int).SetUint64(round).FillBytes(make([]byte, 8)))
	point, err := kilic.NewG1().HashToCurve(message[:], []byte("BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_"))
	if err != nil {
		t.Fatal(err)
	}
	return point
}

// referenceVerify checks a pulse as drand's scheme does, over kilic: the
// signature is a compressed point of the subgroup and
// e(signature, g2) = e(H(sha256(round)), key).
func referenceVerify(t *testing.T, key *kilic.PointG2, pulse *Pulse) error {
	t.Helper()
	signature, err := kilic.NewG1().FromCompressed(pulse.Signature)
	if err != nil {
		return err
	}
	engine := kilic.NewEngine()
	engine.AddPairInv(signature, kilic.NewG2().One()).AddPair(referenceMessage(t, pulse.Round), key)
	if !engine.Check() {
		return errors.New("the pairings differ")
	}
	return nil
}

// withParityKey makes a generated key quicknet's for the test, and returns it
// with its signer.
func withParityKey(t *testing.T, random *rand.Rand) (*kilic.PointG2, func(uint64) *kilic.PointG1) {
	t.Helper()
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	secret := new(big.Int).SetBytes(parityBytes(random, 32))
	secret.Mod(secret, g1.Q())
	key := g2.MulScalarBig(g2.New(), g2.One(), secret)
	saved := quicknetPublicKey
	t.Cleanup(func() { quicknetPublicKey = saved })
	if _, err := quicknetPublicKey.SetBytes(g2.ToCompressed(key)); err != nil {
		t.Fatal(err)
	}
	return key, func(round uint64) *kilic.PointG1 {
		return g1.MulScalarBig(g1.New(), referenceMessage(t, round), secret)
	}
}

// Quicknet's own pulse of round 1000 (draw_test.go) verifies on both sides
// against its pinned key, and for no other round.
func TestPulseMatchesReferenceOnQuicknetRounds(t *testing.T) {
	raw, err := hex.DecodeString(crv4.QuicknetPublicKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	key, err := kilic.NewG2().FromCompressed(raw)
	if err != nil {
		t.Fatal(err)
	}
	for round, signatureHex := range map[uint64]string{
		1000: quicknetRound1000,
	} {
		signature, err := hex.DecodeString(signatureHex)
		if err != nil {
			t.Fatal(err)
		}
		pulse := &Pulse{Round: round, Signature: signature}
		if err, reference := pulse.Verify(), referenceVerify(t, key, pulse); err != nil || reference != nil {
			t.Errorf("round %d: %v, reference %v", round, err, reference)
		}
		other := &Pulse{Round: round + 1, Signature: signature}
		if err, reference := other.Verify(), referenceVerify(t, key, other); !errors.Is(err, ErrPulse) || reference == nil {
			t.Errorf("round %d's signature for round %d: %v, reference %v", round, round+1, err, reference)
		}
	}
}

// parityCurvePoint returns a point of G1's curve at random, which is outside
// the subgroup but for one chance in 2^125. y is found with math/big alone.
func parityCurvePoint(t *testing.T, random *rand.Rand) *kilic.PointG1 {
	t.Helper()
	p := fp.Modulus()
	for {
		x := new(big.Int).SetBytes(parityBytes(random, 48))
		x.Mod(x, p)
		y := new(big.Int).Exp(x, big.NewInt(3), p)
		y.Add(y, big.NewInt(4)).Mod(y, p)
		if y.ModSqrt(y, p) == nil {
			continue
		}
		point, err := kilic.NewG1().FromBytes(append(x.FillBytes(make([]byte, 48)), y.FillBytes(make([]byte, 48))...))
		if err != nil {
			t.Fatal(err)
		}
		return point
	}
}

// For a generated key both sides take every round's signature and refuse the
// same others: changed, cut, extended and uncompressed signatures, every set
// of flags, infinity, the negated signature, other rounds' and other keys',
// and the signature plus a point outside the subgroup, whose pairing is the
// signature's own, so that only the subgroup check refuses it.
func TestPulseMatchesReference(t *testing.T) {
	random := parityRand(t)
	key, sign := withParityKey(t, random)
	g1 := kilic.NewG1()
	check := func(name string, round uint64, signature []byte, accept bool) {
		t.Helper()
		pulse := &Pulse{Round: round, Signature: signature}
		err, reference := pulse.Verify(), referenceVerify(t, key, pulse)
		if (err == nil) != accept || (reference == nil) != accept || err != nil && !errors.Is(err, ErrPulse) {
			t.Fatalf("%s: round %d, signature %x: %v, reference %v", name, round, signature, err, reference)
		}
		if accept && pulse.Randomness() != sha256.Sum256(signature) {
			t.Fatalf("round %d: randomness %x", round, pulse.Randomness())
		}
	}
	rounds := []uint64{0, 1, 255, 256, math.MaxUint32, math.MaxUint32 + 1, math.MaxUint64}
	for range 20 {
		rounds = append(rounds, random.Uint64()>>random.IntN(64))
	}
	for _, round := range rounds {
		point := sign(round)
		signature := g1.ToCompressed(point)
		check("signature", round, signature, true)
		check("next round", round+1, signature, false)
		check("negated", round, g1.ToCompressed(g1.Neg(g1.New(), point)), false)
		check("doubled", round, g1.ToCompressed(g1.Double(g1.New(), point)), false)
		check("message itself", round, g1.ToCompressed(referenceMessage(t, round)), false)
	}
	const round = 4_242
	point := sign(round)
	signature := g1.ToCompressed(point)
	for i := range signature {
		check("changed", round, flip(signature, i, 1<<random.IntN(8)), false)
		check("cut", round, signature[:i], false)
	}
	for flags := range 8 {
		encoded := bytes.Clone(signature)
		encoded[0] = encoded[0]&0x1f | byte(flags)<<5
		check("flags", round, encoded, bytes.Equal(encoded, signature))
		empty := make([]byte, PulseSignatureBytes)
		empty[0] = byte(flags) << 5
		check("flags without a point", round, empty, false)
	}
	check("extended", round, append(bytes.Clone(signature), 0), false)
	check("uncompressed", round, g1.ToUncompressed(point), false)
	for range 6 {
		outside := parityCurvePoint(t, random)
		check("outside the subgroup", round, g1.ToCompressed(outside), false)
		// Torsion is the part of a point that the group order does not kill;
		// plain additions, as kilic's scalar multiplication is for the subgroup.
		torsion := g1.Zero()
		for i := g1.Q().BitLen() - 1; i >= 0; i-- {
			g1.Double(torsion, torsion)
			if g1.Q().Bit(i) == 1 {
				g1.Add(torsion, torsion, outside)
			}
		}
		if g1.IsZero(torsion) {
			t.Fatal("the point outside the subgroup has no torsion")
		}
		moved := g1.Add(g1.New(), point, torsion)
		engine := kilic.NewEngine()
		engine.AddPairInv(moved, kilic.NewG2().One()).AddPair(referenceMessage(t, round), key)
		if !engine.Check() {
			t.Fatal("torsion changes the pairing")
		}
		check("signature plus torsion", round, g1.ToCompressed(moved), false)
	}
}

// parityField is an integer's big-endian field of width bytes.
func parityField(value uint64, width int) []byte {
	return new(big.Int).SetUint64(value).FillBytes(make([]byte, width))
}

// The package's keccak gives the known keccak-256 digests, which SHA3-256 does
// not, and equals go-ethereum's around the sponge's block of 136 bytes. The
// digests are go-ethereum v1.17.0's: of nothing, core/types.EmptyCodeHash, and
// of "abc", crypto/crypto_test.go.
func TestKeccakMatchesKnownDigestsAndGoEthereum(t *testing.T) {
	for message, known := range map[string]string{
		"":    "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470",
		"abc": "4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45",
	} {
		if digest := keccak([]byte(message)); hex.EncodeToString(digest[:]) != known {
			t.Errorf("keccak256(%q) = %x, known %s", message, digest, known)
		}
	}
	random := parityRand(t)
	for length := range 420 {
		message := parityBytes(random, length)
		if digest := keccak(message); digest != [32]byte(crypto.Keccak256(message)) {
			t.Fatalf("keccak256(%x) = %x", message, digest)
		}
	}
}

// σ_k, the tickets and the member tickets are go-ethereum's keccak of the
// spec's fields, for the smallest, the largest and random values of each.
func TestSeedsAndTicketsMatchGoEthereum(t *testing.T) {
	random := parityRand(t)
	number := func() uint64 {
		return []uint64{0, 1, math.MaxUint64, random.Uint64(), random.Uint64() >> random.IntN(64)}[random.IntN(5)]
	}
	hash := func() [32]byte {
		switch random.IntN(6) {
		case 0:
			return [32]byte{}
		case 1:
			return [32]byte(bytes.Repeat([]byte{0xff}, 32))
		}
		return parityHash(random)
	}
	countries := []string{"ad", "is", "us", "zw"}
	for range 3000 {
		chainId, netuid, poolId, epoch := number(), uint16(number()), number(), number()
		census, randomness, secret := hash(), hash(), hash()
		fields := slices.Concat(parityField(chainId, 8), parityField(uint64(netuid), 2), parityField(poolId, 8), parityField(epoch, 8), census[:], randomness[:])
		seed := Seed(chainId, netuid, poolId, epoch, census, randomness)
		if reference := crypto.Keccak256([]byte("urnetwork/ctf-draw/v1"), fields); seed != [32]byte(reference) {
			t.Fatalf("seed of %x: %x, reference %x", fields, seed, reference)
		}
		mixed := SeedMixed(chainId, netuid, poolId, epoch, census, randomness, secret)
		if reference := crypto.Keccak256([]byte("urnetwork/ctf-draw/v2"), fields, secret[:]); mixed != [32]byte(reference) {
			t.Fatalf("mixed seed of %x and %x: %x, reference %x", fields, secret, mixed, reference)
		}
		if drawSeed(chainId, netuid, poolId, epoch, census, randomness, &Census{Secret: secret[:]}, true) != mixed || drawSeed(chainId, netuid, poolId, epoch, census, randomness, &Census{Secret: secret[:]}, false) != seed {
			t.Fatalf("draw seed of %x and %x", fields, secret)
		}
		role, code, unit := Role(1+random.IntN(2)), countries[random.IntN(len(countries))], hash()
		clientId := [16]byte(parityBytes(random, 16))
		if ticket, reference := Ticket(seed, role, cc(code), unit), crypto.Keccak256(seed[:], parityField(uint64(role), 1), []byte(code), unit[:]); ticket != [32]byte(reference) {
			t.Fatalf("ticket of seed %x, role %d, country %s, unit %x: %x, reference %x", seed, role, code, unit, ticket, reference)
		}
		if ticket, reference := MemberTicket(seed, role, unit, clientId), crypto.Keccak256(seed[:], parityField(uint64(role), 1), unit[:], clientId[:]); ticket != [32]byte(reference) {
			t.Fatalf("member ticket of seed %x, role %d, unit %x, client %x: %x, reference %x", seed, role, unit, clientId, ticket, reference)
		}
	}
}

// ρ_k equals the first round of quicknet's schedule at or after the delay,
// counted with math/big, from before genesis to the last time a u64 holds.
func TestDrawRoundMatchesSchedule(t *testing.T) {
	random := parityRand(t)
	const genesis = 1_692_803_367
	times := []uint64{0, 1, math.MaxUint64 - 60, math.MaxUint64 - 61, math.MaxUint64 - 62}
	for offset := range uint64(200) {
		times = append(times, genesis-160+offset)
	}
	for range 5000 {
		times = append(times, min(random.Uint64()>>random.IntN(64), math.MaxUint64-60))
	}
	for _, commitTime := range times {
		// Rounds count up from 1 at genesis, every 3 s: the least r with
		// genesis + 3·(r − 1) >= commitTime + 60.
		wait := new(big.Int).SetUint64(commitTime)
		wait.Add(wait, big.NewInt(60-genesis))
		reference := uint64(1)
		if wait.Sign() > 0 {
			quotient, remainder := new(big.Int).QuoRem(wait, big.NewInt(3), new(big.Int))
			reference += quotient.Uint64()
			if remainder.Sign() > 0 {
				reference++
			}
		}
		if round := DrawRound(commitTime); round != reference {
			t.Fatalf("commit at %d: round %d, reference %d", commitTime, round, reference)
		}
		at := new(big.Int).Add(big.NewInt(genesis), new(big.Int).Mul(big.NewInt(3), new(big.Int).SetUint64(reference-1)))
		if at.IsUint64() && RoundTime(reference) != at.Uint64() {
			t.Fatalf("round %d at %d, reference %s", reference, RoundTime(reference), at)
		}
	}
	if saturated := DrawRound(math.MaxUint64 - 60); DrawRound(math.MaxUint64-59) != saturated || DrawRound(math.MaxUint64) != saturated {
		t.Fatal("a time past u64 does not draw the last time's round")
	}
}

// referenceDraw draws by the text of §4.4: leave out the bound and the rows
// outside the census's domain, group by unit and role, put each group in its
// lowest client's country, sort every pot by ticket and pay its first five.
func referenceDraw(candidates []Candidate, seed [32]byte, bound map[[16]byte]bool) *Draw {
	draw, countries := &Draw{Seed: seed}, Countries()
	groupKVs := map[string][]Candidate{}
	for _, candidate := range candidates {
		if candidate.Role != RoleProvider && candidate.Role != RoleExtender || !slices.Contains(countries, candidate.Country) {
			continue
		}
		if bound[candidate.ClientID] {
			draw.Bound = append(draw.Bound, candidate)
			continue
		}
		group := string([]byte{byte(candidate.Role)}) + string(candidate.Unit[:])
		groupKVs[group] = append(groupKVs[group], candidate)
	}
	for _, group := range groupKVs {
		first := group[0]
		byClient := func(a, b Candidate) int { return bytes.Compare(a.ClientID[:], b.ClientID[:]) }
		country := slices.MinFunc(group, byClient).Country
		winner := Winner{Role: first.Role, Country: country, Unit: first.Unit, Family: first.Family}
		winner.Ticket = [32]byte(crypto.Keccak256(seed[:], []byte{byte(first.Role)}, []byte(country[:]), first.Unit[:]))
		tickets := make([]string, 0, len(group))
		for _, candidate := range group {
			ticket := crypto.Keccak256(seed[:], []byte{byte(candidate.Role)}, candidate.Unit[:], candidate.ClientID[:])
			tickets = append(tickets, string(ticket)+string(candidate.ClientID[:]))
		}
		lowest := slices.Min(tickets)
		winner.MemberTicket, winner.ClientID = [32]byte([]byte(lowest[:32])), [16]byte([]byte(lowest[32:]))
		pot := 2*slices.Index(countries, country) + int(first.Role) - 1
		draw.Units[pot]++
		draw.Winners[pot] = append(draw.Winners[pot], winner)
	}
	for pot := range draw.Winners {
		winners := draw.Winners[pot]
		slices.SortFunc(winners, func(a, b Winner) int { return bytes.Compare(a.Ticket[:], b.Ticket[:]) })
		draw.Winners[pot] = winners[:min(5, len(winners))]
		for i := range draw.Winners[pot] {
			draw.Winners[pot][i].Rank = i + 1
		}
	}
	return draw
}

// The draw equals the sorting reference's, winner by winner, for no candidate,
// one, pots of every size around five, units of many members and countries,
// clients in both roles, bound clients, and rows no census holds.
func TestDrawCensusMatchesReference(t *testing.T) {
	random := parityRand(t)
	countries := Countries()
	check := func(candidates []Candidate, bound map[[16]byte]bool) {
		t.Helper()
		seed := parityHash(random)
		draw, reference := DrawCensus(candidates, seed, bound), referenceDraw(candidates, seed, bound)
		for pot := range draw.Winners {
			if draw.Units[pot] != reference.Units[pot] || len(draw.Winners[pot])+len(reference.Winners[pot]) > 0 && !reflect.DeepEqual(draw.Winners[pot], reference.Winners[pot]) {
				t.Fatalf("seed %x, pot %d of %d candidates:\n got  %d units %+v\n want %d units %+v", seed, pot, len(candidates), draw.Units[pot], draw.Winners[pot], reference.Units[pot], reference.Winners[pot])
			}
		}
		if draw.Seed != seed || !slices.EqualFunc(draw.Bound, reference.Bound, func(a, b Candidate) bool { return reflect.DeepEqual(a, b) }) {
			t.Fatalf("seed %x: bound %v, reference %v", seed, draw.Bound, reference.Bound)
		}
	}
	check(nil, nil)
	for units := 1; units <= 12; units++ {
		var candidates []Candidate
		for unit := 1; unit <= units; unit++ {
			candidates = append(candidates, provider(unit, "de", unit))
		}
		check(candidates, nil)
	}
	for range 400 {
		// Few units and countries, so that pots fill and units share members.
		unitCount, countryCount := 1+random.IntN(40), 1+random.IntN(4)
		bound := map[[16]byte]bool{}
		var candidates []Candidate
		for client := range random.IntN(200) {
			unit := unitHash(random.IntN(unitCount))
			for _, role := range []Role{RoleProvider, RoleExtender} {
				if random.IntN(3) == 0 {
					continue
				}
				family := uint8(FamilyIPv4)
				if unit[31]%2 == 1 {
					family = FamilyIPv6
				}
				candidates = append(candidates, Candidate{Role: role, Country: countries[random.IntN(countryCount)*(len(countries)-1)/4], Unit: unit, Family: family, ClientID: id(client)})
			}
			switch random.IntN(10) {
			case 0:
				bound[id(client)] = true
			case 1:
				bound[id(client)] = false
			case 2:
				candidates = append(candidates, Candidate{Role: Role(3 * random.IntN(2)), Country: countries[0], Unit: unit, ClientID: id(client)}, Candidate{Role: RoleProvider, Country: CountryUnknown, Unit: unit, ClientID: id(client)})
			}
		}
		check(candidates, bound)
		random.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
		check(candidates, bound)
	}
}
