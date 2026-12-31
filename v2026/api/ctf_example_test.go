package api

// ctf_example_test.go recomputes the drawn examples of operator.yml. Both
// tests read the example from the document itself, so neither the document nor
// ctf-example.json, which holds the recomputable example's inputs, can drift
// from the rules (CAPTURETHEFLAG.md §4.3 to §5).

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/urfoundation/sn/v2026/ctf"
	"github.com/urfoundation/sn/v2026/ledger"
	"github.com/urfoundation/sn/v2026/merkle"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/ss58"
)

const (
	exampleChainID = 964
	exampleNetuid  = 25
	// The award cap of the version 3 entry, 5 alpha.
	exampleAwardCapRao = 5_000_000_000
	// The epoch answer whose whole input is in ctf-example.json.
	recomputableExample = "CtfEpochResultRecomputable"
)

// ctfExampleInput is ctf-example.json.
type ctfExampleInput struct {
	About            string `json:"about"`
	ChainID          uint64 `json:"chain_id"`
	Netuid           uint16 `json:"netuid"`
	NoID             uint64 `json:"no_id"`
	AmendmentVersion int    `json:"amendment_version"`
	AwardCapRao      uint64 `json:"award_cap_rao"`
	FirstEpoch       uint64 `json:"first_epoch"`
	CarryColdkey     string `json:"carry_coldkey"`
	PreviousEpoch    struct {
		Epoch   uint64 `json:"epoch"`
		Funding uint64 `json:"funding"`
		Winners []struct {
			Role    string `json:"role"`
			Country string `json:"country"`
			Rank    int    `json:"rank"`
			Coldkey string `json:"coldkey"`
		} `json:"winners"`
	} `json:"previous_epoch"`
	Epoch struct {
		Epoch                uint64            `json:"epoch"`
		Funding              uint64            `json:"funding"`
		Returned             uint64            `json:"returned"`
		CensusBlockTimestamp uint64            `json:"census_block_timestamp"`
		CensusObjects        map[string]string `json:"census_objects"`
		Coldkeys             map[string]string `json:"coldkeys"`
	} `json:"epoch"`
}

// exampleBytes decodes n bytes of hex, with or without 0x and a UUID's dashes.
func exampleBytes(t *testing.T, v any, n int) []byte {
	t.Helper()
	s, _ := v.(string)
	b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimPrefix(s, "0x"), "-", ""))
	if err != nil || len(b) != n {
		t.Fatalf("%v is not %d bytes of hex", v, n)
	}
	return b
}

func exampleRef(t *testing.T, v any) ledger.Ref {
	t.Helper()
	s, _ := v.(string)
	ref, err := ledger.ParseRef(s)
	if err != nil {
		t.Fatalf("%v: %v", v, err)
	}
	return ref
}

// drawnExamples returns the document's epoch answers that have a draw, by
// component name.
func drawnExamples(t *testing.T, doc *operatorDoc) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for name, example := range asMap(asMap(doc.root["components"])["examples"]) {
		if value := asMap(asMap(example)["value"]); value != nil && value["draw"] != nil {
			out[name] = value
		}
	}
	if out[recomputableExample] == nil || len(out) < 2 {
		t.Fatalf("drawn examples: %d, and %s must be one", len(out), recomputableExample)
	}
	return out
}

// Every example names the real country list. Every drawn example's pulse is a
// published drand round, its randomness is that signature's hash, and its seed
// follows from its own values, by the formula without a secret unless the
// example is the recomputable one, whose seed the next test holds.
func TestOperatorExampleDraws(t *testing.T) {
	doc := loadOperatorDoc(t)
	versions := 0
	var walk func(path string, node any)
	walk = func(path string, node any) {
		switch node := node.(type) {
		case map[string]any:
			if version, ok := node["countries_version"]; ok {
				versions++
				if version != ctf.CountriesRef.String() {
					t.Errorf("%s.countries_version is %v, not the list's %v", path, version, ctf.CountriesRef)
				}
			}
			for key, value := range node {
				walk(path+"."+key, value)
			}
		case []any:
			for i, value := range node {
				walk(fmt.Sprintf("%s[%d]", path, i), value)
			}
		}
	}
	walk("examples", asMap(doc.root["components"])["examples"])
	if versions == 0 {
		t.Fatal("no example names the country list")
	}

	for name, answer := range drawnExamples(t, doc) {
		draw, objects := asMap(answer["draw"]), asMap(answer["objects"])
		pulse := &ctf.Pulse{Round: uint64(intOf(t, draw["round"])), Signature: exampleBytes(t, draw["signature"], 48)}
		if err := pulse.Verify(); err != nil {
			t.Errorf("%s: round %d: %v", name, pulse.Round, err)
		}
		randomness := pulse.Randomness()
		if got := exampleBytes(t, draw["randomness"], 32); !bytes.Equal(got, randomness[:]) {
			t.Errorf("%s: randomness %x, want the signature's sha256 %x", name, got, randomness)
		}
		if objects["countries"] != ctf.CountriesRef.String() {
			t.Errorf("%s: objects.countries is %v, not the list's %v", name, objects["countries"], ctf.CountriesRef)
		}
		if len(asSlice(answer["pending_awards"])) == 0 && objects["pending"] != ledger.RefOf(nil).String() {
			t.Errorf("%s: objects.pending is %v, and no award is pending: want the empty object's %v", name, objects["pending"], ledger.RefOf(nil))
		}
		if name == recomputableExample {
			continue
		}
		seed := ctf.Seed(exampleChainID, exampleNetuid, uint64(intOf(t, asMap(answer["pool"])["pool_id"])), uint64(intOf(t, answer["epoch"])), exampleRef(t, asMap(answer["census"])["hash"]), randomness)
		if got := exampleBytes(t, draw["seed"], 32); !bytes.Equal(got, seed[:]) {
			t.Errorf("%s: seed %x, want %x", name, got, seed)
		}
	}
}

// examplePrevious is the root of the pool's first epoch: nothing was carried
// into it, its winners take their slots, and every other slot joins its pot.
func examplePrevious(t *testing.T, in *ctfExampleInput, carry [32]byte) *ctf.Previous {
	t.Helper()
	type slot struct{ pot, rank int }
	winners := map[slot][32]byte{}
	for _, winner := range in.PreviousEpoch.Winners {
		country, ok := ctf.ParseCountry(winner.Country)
		role := map[string]ctf.Role{"provider": ctf.RoleProvider, "extender": ctf.RoleExtender}[winner.Role]
		if !ok || !role.Valid() || winner.Rank < 1 || winner.Rank > ctf.Ranks {
			t.Fatalf("winner %+v", winner)
		}
		winners[slot{ctf.PotIndex(country.Index(), role), winner.Rank}] = [32]byte(exampleBytes(t, winner.Coldkey, 32))
	}
	if len(winners) != len(in.PreviousEpoch.Winners) {
		t.Fatal("two winners of one slot")
	}
	var state ctf.State
	sums := map[[32]byte]uint64{}
	for pot := range ctf.NumPots {
		country, role := ctf.PotAt(pot)
		for rank := 1; rank <= ctf.Ranks; rank++ {
			amount := in.PreviousEpoch.Funding / ctf.NumSlots
			if uint64(ctf.SlotIndex(country, role, rank)) < in.PreviousEpoch.Funding%ctf.NumSlots {
				amount++
			}
			to := carry
			if coldkey, won := winners[slot{pot, rank}]; won {
				to = coldkey
			} else {
				state.Pots[pot].AddUint64(&state.Pots[pot], amount)
			}
			sums[to] += amount
		}
	}
	var deltas []protocol.LedgerDelta
	for coldkey, sum := range sums {
		deltas = append(deltas, protocol.LedgerDelta{Coldkey: coldkey, Delta: *uint256.NewInt(sum)})
	}
	slices.SortFunc(deltas, func(a, b protocol.LedgerDelta) int { return bytes.Compare(a.Coldkey[:], b.Coldkey[:]) })
	accounts, err := ledger.ApplyDeltas(nil, deltas)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := merkle.BuildLedgerSumTree(context.Background(), accounts)
	if err != nil {
		t.Fatal(err)
	}
	root, total := tree.Root()
	return &ctf.Previous{Root: ledger.Root{Epoch: in.PreviousEpoch.Epoch, Root: root, Total: total, LeafCount: tree.LeafCount()}, Accounts: accounts, State: state}
}

// The recomputable example is what its inputs give: the census's hash and
// counts, the seed with the secret, the draw, the amounts, the pots, the
// awards and every object's reference.
func TestOperatorRecomputableExample(t *testing.T) {
	answer := drawnExamples(t, loadOperatorDoc(t))[recomputableExample]
	data, err := os.ReadFile("ctf-example.json")
	if err != nil {
		t.Fatal(err)
	}
	var in ctfExampleInput
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		t.Fatal(err)
	}
	if in.ChainID != exampleChainID || in.Netuid != exampleNetuid || in.AmendmentVersion != 3 || in.AwardCapRao != exampleAwardCapRao || in.PreviousEpoch.Epoch != in.FirstEpoch || in.Epoch.Epoch != in.FirstEpoch+1 {
		t.Fatalf("chain %d, sn %d, version %d, award cap %d rao, epochs %d, %d and %d", in.ChainID, in.Netuid, in.AmendmentVersion, in.AwardCapRao, in.FirstEpoch, in.PreviousEpoch.Epoch, in.Epoch.Epoch)
	}

	carry := [32]byte(exampleBytes(t, in.CarryColdkey, 32))
	previous := examplePrevious(t, &in, carry)
	census, draw := asMap(answer["census"]), asMap(answer["draw"])
	objects := ledger.Objects{}
	for name, value := range in.Epoch.CensusObjects {
		object, err := hex.DecodeString(value)
		if err != nil || ledger.RefOf(object) != exampleRef(t, name) {
			t.Fatalf("census object %s: %v", name, err)
		}
		objects[ledger.RefOf(object)] = object
	}
	coldkeys := map[[16]byte][32]byte{}
	for client, coldkey := range in.Epoch.Coldkeys {
		coldkeys[[16]byte(exampleBytes(t, client, 16))] = [32]byte(exampleBytes(t, coldkey, 32))
	}
	var funded uint256.Int
	funded.AddUint64(&previous.Root.Total, in.Epoch.Funding)
	built, err := ctf.Build(context.Background(), ctf.BuildInput{
		NoID: in.NoID, ChainID: in.ChainID, Netuid: in.Netuid, Epoch: in.Epoch.Epoch, FirstEpoch: in.FirstEpoch, CarryColdkey: carry, Previous: previous,
		Epochs: []ctf.EpochInput{{
			Epoch: in.Epoch.Epoch, Rules: ctf.NewRules(true, in.AwardCapRao),
			Census:   &ctf.CensusInput{Hash: exampleRef(t, census["hash"]), Block: uint64(intOf(t, census["block"])), Time: in.Epoch.CensusBlockTimestamp, Objects: objects},
			Pulse:    &ctf.Pulse{Round: ctf.DrawRound(in.Epoch.CensusBlockTimestamp), Signature: exampleBytes(t, draw["signature"], 48)},
			Recycled: *uint256.NewInt(in.Epoch.Returned), Coldkeys: coldkeys,
		}},
		FundedThrough: map[uint64]uint256.Int{in.Epoch.Epoch: funded},
	})
	if err != nil {
		t.Fatal(err)
	}
	e := built.Epochs[0]
	if e.CensusErr != nil || !e.Drawn || !e.Mixed || !e.Held.IsZero() {
		t.Fatalf("census %v, drawn %v, with a secret %v, held by the cap %s", e.CensusErr, e.Drawn, e.Mixed, e.Held.Dec())
	}

	same := func(where string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", where, got, want)
		}
	}
	amount := func(v *uint256.Int) map[string]any {
		return map[string]any{"alpha": alphaString(int64(v.Uint64())), "rao": int(v.Uint64())}
	}
	add := func(a, b *uint256.Int) *uint256.Int { return new(uint256.Int).Add(a, b) }
	slots := func(total, won int) map[string]any {
		return map[string]any{"total": total, "won": won, "open": total - won}
	}
	hex32 := func(b [32]byte) string { return fmt.Sprintf("0x%x", b) }
	roles := []ctf.Role{ctf.RoleProvider, ctf.RoleExtender}

	pool := asMap(answer["pool"])
	same("pool.no_id", pool["no_id"], int(in.NoID))
	same("pool.first_epoch", pool["first_epoch"], int(in.FirstEpoch))
	same("pool.carry_coldkey", pool["carry_coldkey"], in.CarryColdkey)
	same("epoch", answer["epoch"], int(in.Epoch.Epoch))

	// the census
	reasons := map[string]ctf.Reason{
		"offline_at_end": ctf.ReasonOffline, "not_public": ctf.ReasonNotPublic, "no_location": ctf.ReasonNoLocation, "inactive": ctf.ReasonRevoked, "presence": ctf.ReasonPresence,
		"country_changed": ctf.ReasonCountryChanged, "duplicate_address": ctf.ReasonDuplicate, "no_wallet": ctf.ReasonNoWallet, "head_bound": ctf.ReasonHeadBound, "own_network": ctf.ReasonOwnNetwork,
	}
	excluded, units, nearMisses := map[string]any{}, map[string]any{}, map[string]int{}
	for _, role := range roles {
		counts, total := map[string]any{}, 0
		for name, reason := range reasons {
			n := 0
			for _, row := range e.Excluded {
				if row.Role == role && row.Reason == reason {
					n += int(row.Count)
				}
			}
			counts[name] = n
		}
		for _, pot := range e.Pots {
			if pot.Role == role {
				total += int(pot.Units)
			}
		}
		excluded[role.String()+"s"], units[role.String()+"s"] = counts, total
	}
	for _, row := range e.Excluded {
		if row.Reason == ctf.ReasonPresence || row.Reason == ctf.ReasonCountryChanged {
			nearMisses[row.Country.String()+row.Role.String()] += int(row.Count)
		}
	}
	same("census", census, map[string]any{
		"hash": e.Census.String(), "block": int(e.CensusBlock), "candidates": e.Candidates, "units": units, "excused_samples": len(e.ExcusedSamples), "excluded": excluded,
	})
	same("draw", draw, map[string]any{"round": int(e.Round), "signature": draw["signature"], "randomness": hex32(e.Randomness), "seed": hex32(e.Seed)})

	// the amounts: nothing was pending before the epoch, and it matured
	paid, awarded, carriedIn := e.Paid(), add(&e.PaidSlots, &e.PaidPots), new(uint256.Int)
	for i := range e.Pots {
		carriedIn.Add(carriedIn, &e.Pots[i].In)
	}
	none := new(uint256.Int)
	same("amounts", answer["amounts"], map[string]any{
		"funding": amount(&e.Funding), "returned": amount(&e.Returned), "owed": amount(&e.Owed), "matured": e.Matured, "fresh": amount(&e.Fresh), "slot": amount(&e.SlotBase),
		"awarded": amount(awarded), "paid": amount(&paid), "pending_paid": amount(&e.PaidPending), "pending_in": amount(none), "pending": amount(&e.PendingTotal),
		"carried_in": amount(carriedIn), "carried": amount(&e.Carried),
	})
	if !e.Matured || !e.Returned.Lt(&e.Owed) {
		t.Errorf("returned %s of %s: the example is matured with a few rao short", e.Returned.Dec(), e.Owed.Dec())
	}
	same("slots", answer["slots"], slots(ctf.NumSlots, len(e.Awards)))

	// the objects and the root
	header := ledger.Ref(built.Commit.LedgerHash).String()
	same("root.ledger_hash", asMap(answer["root"])["ledger_hash"], header)
	same("objects", answer["objects"], map[string]any{
		"header": header, "countries": ctf.CountriesRef.String(), "census": e.Census.String(), "awards": e.AwardsRef.String(), "pots": e.PotsRef.String(), "pending": e.PendingRef.String(),
	})

	// the shown countries: every country with a winner
	var countries, awards []any
	winners := map[string]bool{}
	for i := range e.Awards {
		a := &e.Awards[i]
		winners[a.Country.String()] = true
		address, err := ss58.Encode(a.Coldkey, 42)
		if err != nil {
			t.Fatal(err)
		}
		awards = append(awards, map[string]any{
			"role": a.Role.String(), "country": a.Country.String(), "rank": a.Rank, "unit_hash": hex32(a.Unit), "unit_family": exampleFamily(t, objects, a.Unit),
			"client_id": fmt.Sprintf("%x-%x-%x-%x-%x", a.ClientID[:4], a.ClientID[4:6], a.ClientID[6:8], a.ClientID[8:10], a.ClientID[10:]),
			"coldkey":   hex32(a.Coldkey), "coldkey_ss58": address, "slot": amount(&a.Slot), "pot_share": amount(&a.Pot), "pending": a.Deferred,
		})
	}
	for _, country := range ctf.Countries() {
		if !winners[country.String()] {
			continue
		}
		row := map[string]any{"code": country.String(), "name": country.Name()}
		for _, role := range roles {
			pot := e.Pots[ctf.PotIndex(country.Index(), role)]
			won := new(uint256.Int)
			for i := range e.Awards {
				if a := &e.Awards[i]; a.Country == country && a.Role == role {
					won.Add(won, add(&a.Slot, &a.Pot))
				}
			}
			row[role.String()+"s"] = map[string]any{
				"units": int(pot.Units), "slots": slots(ctf.Ranks, pot.Winners), "near_misses": nearMisses[country.String()+role.String()],
				"pot_in": amount(&pot.In), "pot_out": amount(&pot.Out), "awarded": amount(won), "pending": amount(none),
			}
		}
		countries = append(countries, row)
	}
	same("countries", answer["countries"], countries)
	same("awards", answer["awards"], awards)
	same("pending_awards", answer["pending_awards"], []any{})
}

// exampleFamily returns the family of a unit in the census's rows.
func exampleFamily(t *testing.T, objects ledger.Objects, unit [32]byte) int {
	t.Helper()
	for _, data := range objects {
		rows, err := ctf.DecodeCensusRows([][]byte{data})
		if err != nil {
			continue
		}
		for _, row := range rows {
			if row.Unit == unit {
				return int(row.Family)
			}
		}
	}
	t.Fatalf("unit %x is not in the census", unit)
	return 0
}
