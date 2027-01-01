// A runtime's transaction version is signed data (CheckTxVersion's additional
// field). The producer encoding family began at transaction version 1; a
// raised version joins it only as an exact reviewed identity.
package crv4

import "slices"

// Runtime494 (subtensor v494, a68c6e8c; Finney from block 9570596,
// 2026-11-23) is the first node-subtensor runtime to raise its transaction
// version, from 1 to 2, because it appends calls: the delegated-weight
// SubtensorModule calls at 170-174 and Commitments.set_commitment_to at 3.
// Every call, event and storage item the producer consumes keeps its index and
// encoding, and the signed-extension set is unchanged (CheckMetadataHash
// included), so its transaction version 2 changes only the signed value that
// the signer already takes from the authenticated runtime. Pinned in
// runtime494_metadata_test.go.
// Runtime495 (subtensor v495, e536e6bf; Finney from block 9578500,
// 2026-11-24) keeps transaction version 2: it appends no call, every call,
// event and storage item the producer consumes keeps its index and encoding,
// and the signed-extension set is unchanged. Pinned in
// runtime495_metadata_test.go.
// Runtime497 (subtensor v497, 24e1fc7b; Finney from block 9587045,
// 2026-11-25) keeps transaction version 2 and changes only its spec version
// from 495's: no call, event or storage item moves, and the signed-extension
// set is unchanged. Pinned in runtime497_metadata_test.go.
// Runtime498 (subtensor v498, 24df82f1; proposed on Finney at block 9636379,
// 2026-12-02) keeps transaction version 2: it appends three gamma calls at
// 7/175-177, every call, event and storage item the producer consumes keeps its
// index and encoding, and the signed-extension set is unchanged. Pinned in
// runtime498_metadata_test.go.
// Runtime499 (subtensor v499, 3efc1d78; Finney from block 9679903,
// 2026-12-08) keeps transaction version 2: it appends the disassociate_hotkey
// call at 7/178, every call, event and storage item the producer consumes keeps
// its index and encoding, and the signed-extension set is unchanged. Pinned in
// runtime499_metadata_test.go.
// Runtime500 (subtensor v500, 305feb21; proposed on Finney at block 9687346,
// 2026-12-09) raises the transaction version from 2 to 3 because swap_coldkey
// moves from 7/71 to 7/200 with a new argument list, which nothing here signs.
// Every call, event and storage item the producer consumes keeps its index and
// encoding, the extrinsic stays version 4 with the Sr25519 signature at index
// 1, and the only signed-extension change is the zero-size CheckPqBinding
// before CheckMetadataHash, so a producer payload differs from runtime499's
// only in the signed spec and transaction version u32s. Pinned in
// runtime500_metadata_test.go.
// Finney skipped 500 and enacted runtime501 (subtensor v501, 5e9fae3a; from
// block 9693957, 2026-12-10), whose metadata is runtime500's apart from the
// spec version in the System Version constant, and then runtime502 (subtensor
// tag v502, 5bc718c4; from block 9695241, 2026-12-10), which only adds an
// error and a storage item nothing here reads. Both keep transaction version 3,
// runtime500's calls, events, storage and signed extensions, so a producer
// payload differs from runtime500's only in the signed spec version. Pinned in
// runtime502_metadata_test.go.
// Runtime504 (subtensor PR 3434, head f951bb0b; not yet proposed) and the
// skipped 503 are pre-admitted at transaction version 3 from 504's CI
// try-runtime build, whose consumed calls, events, storage and signed
// extensions are runtime502's. The successor path still checks the enacted
// block's own metadata. Pinned in runtime504_metadata_test.go.
// Runtime503 (subtensor hotfix/v502) and runtime505 (subtensor PR 3443,
// release-505) keep transaction version 3 and runtime502's consumed calls,
// events, storage and signed extensions in their CI try-runtime builds; 505 is
// pre-admitted from that build. Pinned in runtime505_metadata_test.go.
// Runtime506 (subtensor tag v506, enacted on Finney from block 9729425,
// 2026-12-15) keeps transaction version 3 and runtime502's consumed calls,
// events, storage and signed extensions, so a producer payload differs from
// runtime502's only in the signed spec version. Pinned in
// runtime506_metadata_test.go.
// Runtime507 (subtensor tag v507, from block 9730747, 2026-12-15) keeps
// runtime506's metadata apart from the spec version: transaction version 3 and
// every consumed call, event, storage item and signed extension unchanged. Its
// only runtime change besides the spec version is in set_children, which
// nothing here signs. Pinned in
// runtime507_metadata_test.go.
// Runtime508 (subtensor tag v508, from block 9737440, 2026-12-16) keeps
// transaction version 3, the 14 signed extensions in order and every consumed
// call, event and storage item of runtime507; its metadata adds items and changes
// only unconsumed Proxy and Lending types.
// Pinned in runtime508_metadata_test.go.
// Runtime509 (subtensor tag v509, from block 9750433, 2026-12-18) keeps
// transaction version 3, the 14 signed extensions in order and every consumed
// call, event and storage item of runtime508; its metadata adds items and
// changes only the unconsumed PoolLiquidityTaxed event.
// Pinned in runtime509_metadata_test.go.
// Runtime600 (subtensor tag v600, proposed 2026-12-18) is runtime509 with only
// the spec version raised: transaction version 3 and every consumed call,
// event, storage item and signed extension unchanged.
// Pinned in runtime600_metadata_test.go.
// Runtime601 (subtensor tag v601, from block 9773892, 2026-12-21) keeps
// transaction version 3, the 14 signed extensions in order and every consumed
// call, event and storage item of runtime600; its metadata only adds items and
// appends an unconsumed rate-limit key.
// Pinned in runtime601_metadata_test.go.
// Runtime602 (subtensor tag v602, proposed on 2026-12-22, reviewed from its
// release Wasm) keeps transaction version 3, the 14 signed extensions in order
// and every consumed call, event and storage item of runtime601; its metadata
// only adds an unconsumed call and event.
// Pinned in runtime602_metadata_test.go.
// Runtime603 (subtensor tag v603, from block 9816432, 2026-12-27) keeps
// transaction version 3, the 14 signed extensions in order and every consumed
// call, event and storage item of runtime602; its metadata only adds an
// unconsumed call, event and storage item.
// Pinned in runtime603_metadata_test.go.
// Runtime604 (subtensor tag v604, from block 9830527, 2026-12-29) keeps
// transaction version 3, the 14 signed extensions in order and every consumed
// call, event and storage item of runtime603; its metadata only adds an
// unconsumed call, event and error and two unconsumed storage items.
// Pinned in runtime604_metadata_test.go.
// Runtime605 (subtensor PR 3605) keeps transaction version 3, the 14 signed
// extensions in order and every consumed call, event and storage item of
// runtime604 on upstream's development network; its metadata only adds an
// unconsumed call, event and storage item. It is pre-admitted from there.
// Pinned in runtime605_metadata_test.go.
// Runtime606 and runtime607 (subtensor PR 3606) keep transaction version 3 and
// runtime604's metadata apart from the spec version, so every consumed call,
// event, storage item and signed extension is unchanged; 605 was taken back.
// Pinned in runtime606_metadata_test.go and runtime607_metadata_test.go.
// Runtime608 (subtensor PR 3612) keeps transaction version 3 and runtime607's
// metadata apart from the spec version, so every consumed call, event, storage
// item and signed extension is unchanged.
// Pinned in runtime608_metadata_test.go.
// Any other identity, including a later spec at transaction version 2 or 3 or
// the proposed 496 that was never enacted, stays outside the family until its
// own review.
var reviewedRaisedTransactionVersions = []RuntimeVersionIdentity{
	{SpecName: "node-subtensor", SpecVersion: 494, TransactionVersion: 2, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 495, TransactionVersion: 2, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 497, TransactionVersion: 2, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 498, TransactionVersion: 2, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 499, TransactionVersion: 2, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 500, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 501, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 502, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 503, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 504, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 505, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 506, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 507, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 508, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 509, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 600, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 601, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 602, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 603, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 604, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 605, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 606, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 607, TransactionVersion: 3, StateVersion: 1},
	{SpecName: "node-subtensor", SpecVersion: 608, TransactionVersion: 3, StateVersion: 1},
}

// Reports whether this exact identity raised its transaction version above the
// family's original 1 and was reviewed as encoding-identical for the producer.
// It grants no artifact authority: callers still authenticate the block's
// exact artifact and check its consumed interfaces.
func reviewedRaisedTransactionVersion(version RuntimeVersionIdentity) bool {
	return version.TransactionVersion != 1 && slices.Contains(reviewedRaisedTransactionVersions, version)
}
