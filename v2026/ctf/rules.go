package ctf

import (
	"github.com/holiman/uint256"
)

// raoPerAlpha is the rao in one α.
const raoPerAlpha = 1_000_000_000

// Rules are the draw and award rules of one epoch: the terms of the capture
// the flag amendment entry in force for it (sn/amendment). The zero value is
// a version 2 entry's, and an epoch's with no entry in force: drand alone,
// no award cap. A version 3 entry mixes the draw and states the award cap
// (CAPTURETHEFLAG-DRAW-MIX.md). Build and Verify take each covered epoch's
// rules from its own entry, so a root may cover epochs under different
// entries.
type Rules struct {
	// Mixed requires the census to commit the operator's draw secret
	// (CensusSchemaMixed) and seeds the draw with SeedMixed, from drand's
	// randomness and the secret together. A committed census of the other
	// schema gives no draw.
	Mixed bool
	// AwardCap, when not zero, is the most one winner takes from one draw,
	// its slot amount and its pot share together, in rao: the slot amount
	// first, then the pot share up to what is left. What the cap holds back
	// stays in the winner's pot and carries.
	AwardCap uint256.Int
}

// NewRules returns the rules an amendment entry's capture the flag terms state:
// its mixed draw and its award cap in rao, zero for none (sn/amendment
// CtfTerms.MixedDraw and AwardCapRao).
func NewRules(mixed bool, awardCapRao uint64) Rules {
	return Rules{Mixed: mixed, AwardCap: *uint256.NewInt(awardCapRao)}
}

// AlphaRao returns n α in rao.
func AlphaRao(n uint64) uint256.Int {
	var out uint256.Int
	out.Mul(uint256.NewInt(n), uint256.NewInt(raoPerAlpha))
	return out
}
