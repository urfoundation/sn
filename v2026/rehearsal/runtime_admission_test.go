//go:build runtime_rehearsal

package rehearsal

import (
	"testing"

	"github.com/urfoundation/sn/v2026/crv4"
)

// R-9 runs on the runtime mainnet runs (CAPTURETHEFLAG.md §4.6). Mainnet
// enacted spec version 600 at block 9,751,811 on 2026-12-18, from upstream
// commit e51a5410, the revision of upstream's localnet image v600. Without it
// in rehearsalSources, startNode refused a v600 node ("node runs
// node-subtensor/600, which has no reviewed source"), so neither R-9 nor any
// R case could qualify the carry on mainnet's runtime.
func TestRehearsalAdmitsMainnetsRuntime600(t *testing.T) {
	source, kind, admitted := admittedRuntime("node-subtensor", 600)
	if !admitted {
		t.Fatal("the harness refuses node-subtensor/600, the runtime mainnet runs")
	}
	if source != "e51a5410a594c9e9db91ea3cac66c093e0c832ce" {
		t.Fatalf("node-subtensor/600 admitted under source %s, not upstream's v600 commit", source)
	}
	if kind != "rehearsal-only source, no owner-source review" {
		t.Fatalf("node-subtensor/600 admitted as %q", kind)
	}
}

// The rehearsal admission is the harness's alone: crv4 grants neither 490 nor
// 600 an owner source, and a neighbouring spec version or another spec name is
// refused.
func TestRehearsalAdmissionGrantsNothingElse(t *testing.T) {
	for _, spec := range []uint32{490, 600} {
		if _, reviewed := crv4.ReviewedNativeOwnerSpecSource(spec); reviewed {
			t.Fatalf("crv4 grants node-subtensor/%d an owner source", spec)
		}
	}
	for _, spec := range []uint32{489, 491, 509, 599, 601} {
		if _, _, admitted := admittedRuntime("node-subtensor", spec); admitted {
			t.Fatalf("the harness admits node-subtensor/%d", spec)
		}
	}
	if _, _, admitted := admittedRuntime("node-template", 600); admitted {
		t.Fatal("the harness admits another spec name at version 600")
	}
	if source, kind, admitted := admittedRuntime("node-subtensor", 486); !admitted || source != crv4.NativeOwnerSource486 || kind != "reviewed source" {
		t.Fatalf("node-subtensor/486 admitted %v under %s as %q", admitted, source, kind)
	}
}
