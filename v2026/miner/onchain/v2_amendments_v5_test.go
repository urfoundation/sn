package onchain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urfoundation/sn/v2026/amendment"
)

// The miner's reader of the signed amendments (readV2Amendments, which snclaim's v2
// check and the capture the flag audit use) reads the file once the owner signs the
// cap safe harbor (version 5) and the egress hash scheme (version 4) beside the
// entries in force today. A reader built without a version refuses a file that lists
// it (sn mainnet/CAP-SAFE-HARBOR.md §8), so the miner release must carry this before
// the owner signs: until then every miner's claim check would stop on the file.
// Capture the flag reads its own entry exactly as before.
func TestV2AmendmentsReadTheCapSafeHarborAndEgressLines(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer := crypto.PubkeyToAddress(key.PublicKey)
	saved := v2AmendmentSigner
	v2AmendmentSigner = func(chainID uint64, netuid uint16) (common.Address, bool) {
		return signer, chainID == v2TestChainID && netuid == v2CtfTestNetuid
	}
	t.Cleanup(func() { v2AmendmentSigner = saved })

	ctfEntry := v2CtfTestEntry(8, v2CtfTestCarry)
	raw := v2CtfTestAmendments(t, key,
		ctfEntry,
		amendment.NewExtenders(v2TestChainID, v2CtfTestNetuid, v2CtfTestNoID, 9),
		amendment.NewEgressHashScheme(v2TestChainID, v2CtfTestNetuid, v2CtfTestNoID, 12),
		amendment.NewCapSafeHarbor(v2TestChainID, v2CtfTestNetuid, v2CtfTestNoID, 12),
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
	t.Cleanup(server.Close)

	file, err := readV2Amendments(context.Background(), server.URL, v2TestChainID, v2CtfTestNetuid)
	if err != nil {
		t.Fatalf("the miner refused a file with the version 4 and 5 lines: %v", err)
	}
	if got := len(file.Entries()); got != 4 {
		t.Fatalf("%d entries, want 4", got)
	}
	for _, epoch := range []uint64{11, 12, 20} {
		inForce, err := file.At(v2CtfTestNoID, epoch, nil)
		if err != nil {
			t.Fatal(err)
		}
		if inForce.CaptureTheFlag == nil || inForce.CaptureTheFlag.FromEpoch != 8 {
			t.Fatalf("epoch %d: capture the flag in force %v, want the entry from 8", epoch, inForce.CaptureTheFlag)
		}
		harbor, err := file.CapSafeHarborAt(v2CtfTestNoID, epoch)
		if err != nil {
			t.Fatal(err)
		}
		if (harbor != nil) != (epoch >= 12) {
			t.Fatalf("epoch %d: cap safe harbor in force %v", epoch, harbor)
		}
	}
}
