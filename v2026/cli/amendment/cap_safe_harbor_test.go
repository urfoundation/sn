package main

import (
	"fmt"
	"strings"
	"testing"
)

// capSafeHarborLine is written out here, not built by the package, so the tool is
// held to the line mainnet/CAP-SAFE-HARBOR.md gives.
func capSafeHarborLine(noID, epoch uint64) string {
	return fmt.Sprintf("UR settlement amendment v5: chain 964, sn 25, no %d, from epoch %d, cap safe harbor, deposit exactly the epoch cap, compliant while the source root is not committed or once its statement verifies, pool weight from last verified usage within 8 epochs", noID, epoch)
}

// The owner's path for the cap safe harbor's line: message prints it, attach adds
// its signature after the entries already signed, and verify says when it applies,
// beside the other kinds, as validators and the server read it.
func TestTheCapSafeHarborLineIsSignedAttachedAndVerified(t *testing.T) {
	h := newHarness(t)
	path := writeAmendments(t, launchFile)
	extenders := h.attach(t, path, extendersLine(1, 9), 8)
	line := capSafeHarborLine(1, 12)
	harbor := h.attach(t, path, line, 10)
	if got := readAmendments(t, path); got != launchFile+"signed_amendments:\n"+entryText(extendersLine(1, 9), extenders)+entryText(line, harbor) {
		t.Fatalf("got:\n%s", got)
	}
	for current, want := range map[uint64]string{
		11: "Current epoch 11:\n  no 1, the extender pool: the entry from epoch 9 applies.\n  no 1, the cap safe harbor: none applies yet. The entry from epoch 12 is next.\n",
		12: "Current epoch 12:\n  no 1, the extender pool: the entry from epoch 9 applies.\n  no 1, the cap safe harbor: the entry from epoch 12 applies.\n",
	} {
		out, err := h.run("verify", "--in="+path, fmt.Sprintf("--current-epoch=%d", current))
		if err != nil || !strings.HasSuffix(out, want) || !strings.Contains(out, line) {
			t.Fatalf("epoch %d: %v\n%s", current, err, out)
		}
	}
	// Signed before its first epoch only, and after every entry of its kind.
	if out, err := h.run("message", "--in="+path, "--line="+capSafeHarborLine(1, 11), "--current-epoch=11"); err == nil {
		t.Fatalf("a started epoch: %s", out)
	}
	if out, err := h.run("message", "--in="+path, "--line="+capSafeHarborLine(1, 12), "--current-epoch=10"); err == nil {
		t.Fatalf("a second entry at one epoch: %s", out)
	}
	if out, err := h.run("message", "--in="+path, "--line="+strings.Replace(line, "within 8 epochs", "within 9 epochs", 1), "--current-epoch=10"); err == nil {
		t.Fatalf("another lookback: %s", out)
	}
}
