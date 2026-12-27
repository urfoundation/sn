package ledger

// Ledger v4 row ids (LEDGER-V4.md): from the first epoch of its amendment a
// published row names a pseudonym of its client or extender id, one per
// epoch, in place of the id, so no published file puts a device id beside a
// wallet. Nothing reads them yet; this is the format every reader and the
// server implement.

import (
	"crypto/sha256"
	"encoding/binary"
)

// The domains of v4 row ids, one per list an id is joined in. No domain is a
// prefix of another and every other input has a fixed length, so one input
// never reads as another domain's.
const (
	// RowIDDomainProvider names a provider row's client, in an epoch's
	// provider chunks and in a recovery component's.
	RowIDDomainProvider = "urnetwork/ledger-v4/provider"
	// RowIDDomainCensusClient names an extender census row's provider client,
	// and the relay and share rows of the same component, which the checks
	// join to the census by it (CheckRelayRows, SplitExtenderPool).
	RowIDDomainCensusClient = "urnetwork/ledger-v4/census-client"
	// RowIDDomainCensusExtender names an extender census row's extender.
	RowIDDomainCensusExtender = "urnetwork/ledger-v4/census-extender"
	// RowIDDomainCtfMember names a capture the flag census row's client and
	// its award, which the award check joins to the draw's winner by it.
	RowIDDomainCtfMember = "urnetwork/ctf-v4/member"
)

// RowIDDomains are the v4 domains, in the order above.
var RowIDDomains = []string{RowIDDomainProvider, RowIDDomainCensusClient, RowIDDomainCensusExtender, RowIDDomainCtfMember}

// RowID is the pseudonym a v4 row of epoch is derived from:
// SHA-256(domain ‖ u64be(epoch) ‖ salt ‖ id), salt being the epoch's 32
// random bytes that its header lists. The holder of id finds its row from the
// published salt; without id, a row id names no one.
func RowID(domain string, epoch uint64, salt [32]byte, id [16]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(domain))
	var epochBytes [8]byte
	binary.BigEndian.PutUint64(epochBytes[:], epoch)
	h.Write(epochBytes[:])
	h.Write(salt[:])
	h.Write(id[:])
	return [32]byte(h.Sum(nil))
}

// ShortRowID is what a v4 row carries in its 16-byte id field: RowID's first
// 16 bytes, so every row format keeps its width and codec (LEDGER-V4.md §2).
// Two ids of one list collide with probability about n²/2^129, which a list's
// duplicate check would refuse rather than misallocate.
func ShortRowID(domain string, epoch uint64, salt [32]byte, id [16]byte) [16]byte {
	full := RowID(domain, epoch, salt, id)
	return [16]byte(full[:16])
}
