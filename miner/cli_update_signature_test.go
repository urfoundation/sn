package miner

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect/releasesig"
)

// The keys the update tests' fixture releases are signed with: throwaway
// keys from fixed seeds, trusted in place of the release keys while a test
// runs (signFixtureRelease). Every release a miner installs is signed, so
// the fixtures are too, and the tests run this build's own policy.
var (
	fixtureEd25519Key    = ed25519.NewKeyFromSeed(bytes.Repeat([]byte("e"), ed25519.SeedSize))
	fixtureMlDsa87Key, _ = mldsa.NewPrivateKey(mldsa.MLDSA87(), bytes.Repeat([]byte("m"), 32))
)

// signFixtureRelease trusts the fixture keys for the rest of the test and
// returns the files that sign a release of files (name to contents), as the
// release program makes them: SHA256SUMS with a line for each file,
// SHA256SUMS.sig (Ed25519) and SHA256SUMS.sigs (Ed25519 and ML-DSA-87).
func signFixtureRelease(t *testing.T, files map[string][]byte) map[string][]byte {
	t.Helper()
	edPublic := fixtureEd25519Key.Public().(ed25519.PublicKey)
	previous := minerUpdateKeys
	minerUpdateKeys = releasesig.Keys{Ed25519: []ed25519.PublicKey{edPublic}, MlDsa87: []*mldsa.PublicKey{fixtureMlDsa87Key.PublicKey()}}
	t.Cleanup(func() { minerUpdateKeys = previous })

	var sums bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(files[name]), name)
	}
	edSig := ed25519.Sign(fixtureEd25519Key, sums.Bytes())
	mlSig, err := fixtureMlDsa87Key.SignDeterministic(sums.Bytes(), &mldsa.Options{Context: releasesig.ReleaseContext})
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		releasesig.Sha256SumsName: sums.Bytes(),
		releasesig.SigName:        []byte(base64.StdEncoding.EncodeToString(edSig) + "\n"),
		releasesig.SigsName: releasesig.RenderSigs([]releasesig.SigLine{
			{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, edPublic), Signature: edSig},
			{Name: releasesig.MlDsa87Name, KeyId: releasesig.KeyId(releasesig.MlDsa87Name, fixtureMlDsa87Key.PublicKey().Bytes()), Signature: mlSig},
		}),
	}
}

// signedReleaseCase serves a release over httptest: the archive, and
// optionally SHA256SUMS, SHA256SUMS.sig and SHA256SUMS.sigs, signed by keys
// made here.
type signedReleaseCase struct {
	sums   func(name string, archive []byte) string // nil: no SHA256SUMS
	sign   bool                                     // false: no SHA256SUMS.sig
	badSig bool
	// sigs: "" no SHA256SUMS.sigs; "both"; "ed25519" (ML-DSA-87 stripped);
	// "ml-dsa-87" (no Ed25519 line); "other-ml-dsa" (an ML-DSA-87 signature
	// from another key under ours)
	sigs   string
	policy *releasesig.Policy // nil: this build's
	tag    string             // "": updaterTestNewerTag
}

// signedReleaseResult is what a case printed.
type signedReleaseResult struct {
	err  error
	warn string
	log  string
}

func runSignedReleaseCase(t *testing.T, c signedReleaseCase) (error, string) {
	r := runSignedReleaseCase2(t, c)
	return r.err, r.warn
}

func runSignedReleaseCase2(t *testing.T, c signedReleaseCase) signedReleaseResult {
	t.Helper()
	phase2State(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mlKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	previousKeys, previousWarn, previousLog, previousPolicy := minerUpdateKeys, minerUpdateWarn, minerUpdateLog, minerUpdatePolicy
	warn, log := &bytes.Buffer{}, &bytes.Buffer{}
	minerUpdateKeys = releasesig.Keys{Ed25519: []ed25519.PublicKey{public}, MlDsa87: []*mldsa.PublicKey{mlKey.PublicKey()}}
	minerUpdateWarn, minerUpdateLog = warn, log
	if c.policy != nil {
		minerUpdatePolicy = *c.policy
	}
	t.Cleanup(func() {
		minerUpdateKeys, minerUpdateWarn, minerUpdateLog, minerUpdatePolicy = previousKeys, previousWarn, previousLog, previousPolicy
	})

	tag := c.tag
	if tag == "" {
		tag = updaterTestNewerTag
	}
	// the binary is stamped "<base>+<code>" for the tag v<base>-<code>
	stamp := strings.Replace(strings.TrimPrefix(tag, "v"), "-", "+", 1)
	name := "urnetwork-provider-" + strings.TrimPrefix(tag, "v") + ".tar.gz"
	archive := updaterTestArchive(t, stamp)
	files := map[string][]byte{"/" + name: archive}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(server.Close)

	digest := sha256.Sum256(archive)
	assets := []any{map[string]any{
		"name":                 name,
		"digest":               "sha256:" + hex.EncodeToString(digest[:]),
		"size":                 len(archive),
		"browser_download_url": server.URL + "/" + name,
	}}
	add := func(asset string, body []byte) {
		files["/"+asset] = body
		assets = append(assets, map[string]any{"name": asset, "browser_download_url": server.URL + "/" + asset})
	}
	if c.sums != nil {
		sums := []byte(c.sums(name, archive))
		add("SHA256SUMS", sums)
		if c.sign {
			signed := sums
			if c.badSig {
				signed = append([]byte("x"), sums...)
			}
			add("SHA256SUMS.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, signed))+"\n"))
		}
		if c.sigs != "" {
			var lines []releasesig.SigLine
			if c.sigs != "ml-dsa-87" {
				lines = append(lines, releasesig.SigLine{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, public), Signature: ed25519.Sign(private, sums)})
			}
			signer := mlKey
			if c.sigs == "other-ml-dsa" {
				signer, _ = mldsa.GenerateKey(mldsa.MLDSA87())
			}
			if c.sigs != "ed25519" {
				mlSig, err := signer.Sign(nil, sums, &mldsa.Options{Context: releasesig.ReleaseContext})
				if err != nil {
					t.Fatal(err)
				}
				lines = append(lines, releasesig.SigLine{Name: releasesig.MlDsa87Name, KeyId: releasesig.KeyId(releasesig.MlDsa87Name, mlKey.PublicKey().Bytes()), Signature: mlSig})
			}
			add("SHA256SUMS.sigs", releasesig.RenderSigs(lines))
		}
	}
	feed, _ := json.Marshal(map[string]any{
		"tag_name":     tag,
		"published_at": time.Now().UTC().Format(time.RFC3339),
		"assets":       assets,
	})
	files["/release.json"] = feed
	t.Setenv("URNETWORK_UPDATE_URL", server.URL+"/release.json")

	release, err := fetchMinerRelease(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	executable := fakeExecutable(t)
	err = installMinerRelease(t.Context(), release, executable)
	raw, _ := os.ReadFile(executable)
	if installed := strings.Contains(string(raw), stamp); installed != (err == nil) {
		t.Fatalf("installed=%v but err=%v", installed, err)
	}
	return signedReleaseResult{err: err, warn: warn.String(), log: log.String()}
}

func goodSums(name string, archive []byte) string {
	sum := sha256.Sum256(archive)
	return hex.EncodeToString(sum[:]) + "  other.tar.gz\n" + hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
}

func TestUpdateSignedReleaseInstalls(t *testing.T) {
	skipOnWindows(t)
	err, warn := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, sign: true})
	if err != nil || warn != "" {
		t.Fatalf("a signed release: err=%v warn=%q", err, warn)
	}
}

func TestUpdateBadSignatureRefused(t *testing.T) {
	skipOnWindows(t)
	err, _ := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, sign: true, badSig: true})
	if err == nil || !strings.Contains(err.Error(), "Ed25519 signature of SHA256SUMS is bad") {
		t.Fatalf("a bad signature: err=%v", err)
	}
	// state 0 refused it too, in its own words
	err, _ = runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, sign: true, badSig: true, policy: &releasesig.Policy{State: releasesig.State0}})
	if err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a bad signature, state 0: err=%v", err)
	}
}

func TestUpdateSignedHashMismatchRefused(t *testing.T) {
	skipOnWindows(t)
	err, _ := runSignedReleaseCase(t, signedReleaseCase{sign: true, sums: func(name string, archive []byte) string {
		return strings.Repeat("ab", 32) + "  " + name + "\n"
	}})
	if err == nil || !strings.Contains(err.Error(), "signed SHA256SUMS line") {
		t.Fatalf("a signed hash that doesn't match: err=%v", err)
	}
}

func TestUpdateSignedMissingLineRefused(t *testing.T) {
	skipOnWindows(t)
	err, _ := runSignedReleaseCase(t, signedReleaseCase{sign: true, sums: func(name string, archive []byte) string {
		sum := sha256.Sum256(archive)
		return hex.EncodeToString(sum[:]) + "  other.tar.gz\n"
	}})
	if err == nil || !strings.Contains(err.Error(), "no line for") {
		t.Fatalf("no SHA256SUMS line: err=%v", err)
	}
}

// State0, which builds before release A+1 run: an unsigned release warns and
// installs on its digest.
func TestUpdateUnsignedWarnsInState0(t *testing.T) {
	skipOnWindows(t)
	err, warn := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, policy: &releasesig.Policy{State: releasesig.State0}})
	if err != nil || !strings.Contains(warn, "isn't signed") {
		t.Fatalf("an unsigned release, state 0: err=%v warn=%q", err, warn)
	}
}

// This build's policy demands Ed25519 (state 1, since release A+1): a release
// without the signature is refused, SHA256SUMS or not, and nothing changes.
func TestUpdateUnsignedRefusedByBuiltInPolicy(t *testing.T) {
	skipOnWindows(t)
	for _, c := range []signedReleaseCase{{}, {sums: goodSums}, {sums: goodSums, sigs: "ml-dsa-87"}} {
		err, _ := runSignedReleaseCase(t, c)
		if err == nil || !strings.Contains(err.Error(), "Ed25519 signature of SHA256SUMS is missing") {
			t.Fatalf("an unsigned release (SHA256SUMS %v, sigs %q): err=%v", c.sums != nil, c.sigs, err)
		}
	}
}

func TestUpdateUsesBuiltInPolicy(t *testing.T) {
	releaseA := releaseADay(t)
	if minerUpdatePolicy != releasesig.DefaultPolicy || minerUpdatePolicy.State < releasesig.State1 ||
		minerUpdatePolicy.RequireBothFrom != dayVersion(releaseA.AddDate(0, 0, 28)) {
		t.Fatalf("the provider must demand connect/releasesig's built-in policy, Ed25519 and a date for both: %+v", minerUpdatePolicy)
	}
	if len(minerUpdateKeys.Ed25519) == 0 ||
		base64.StdEncoding.EncodeToString(minerUpdateKeys.Ed25519[0]) != "Qm4V/UTZcuIRMFJuAzDhxf2CK6ycwxF0HFOcFhXBIYQ=" ||
		len(minerUpdateKeys.MlDsa87) != len(releasesig.ReleaseKeys.MlDsa87) {
		t.Fatal("the provider must use connect/releasesig's built-in keys, with today's Ed25519 key first")
	}
}

func TestUpdateBothSignaturesInstall(t *testing.T) {
	skipOnWindows(t)
	r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "both", policy: &releasesig.Policy{State: releasesig.State2}})
	if r.err != nil || r.warn != "" || !strings.Contains(r.log, "ed25519 good, ml-dsa-87 good (state 2)") {
		t.Fatalf("both signatures: %+v", r)
	}
}

// Now (state 1, a release before RequireBothFrom): a stripped ML-DSA-87
// signature is logged, and installs.
func TestUpdateMlDsaStrippedIsLoggedNow(t *testing.T) {
	skipOnWindows(t)
	r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "ed25519"})
	if r.err != nil || r.warn != "" || !strings.Contains(r.log, "ml-dsa-87 missing (state 1)") {
		t.Fatalf("stripped, now: %+v", r)
	}
}

func TestUpdateMlDsaBadIsWarnedNow(t *testing.T) {
	skipOnWindows(t)
	r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "other-ml-dsa"})
	if r.err != nil || !strings.Contains(r.warn, "ML-DSA-87 signature that doesn't verify") {
		t.Fatalf("bad ML-DSA-87, now: %+v", r)
	}
}

// Later (state 2), or from the pinned version on: stripped is refused.
func TestUpdateMlDsaStrippedIsRefusedLater(t *testing.T) {
	skipOnWindows(t)
	for _, policy := range []releasesig.Policy{
		{State: releasesig.State2},
		{State: releasesig.State0, RequireBothFrom: "2026.11.11"},
	} {
		r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "ed25519", policy: &policy})
		if r.err == nil || !strings.Contains(r.err.Error(), "both signatures are demanded") {
			t.Fatalf("stripped, %+v: %+v", policy, r)
		}
	}
	pinnedLater := releasesig.Policy{State: releasesig.State0, RequireBothFrom: "2026.11.12"}
	if r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "ed25519", policy: &pinnedLater}); r.err != nil {
		t.Fatalf("a release below RequireBothFrom: %+v", r)
	}
}

// This build's policy demands both signatures from its RequireBothFrom on
// (release A's date plus 28 days): a miner refuses a release of that date or
// later without ML-DSA-87 and keeps its binary, and takes one from before it.
// connect/releasesig holds the exact day.
func TestUpdateMlDsaStrippedIsRefusedFromTheBuiltInDate(t *testing.T) {
	skipOnWindows(t)
	afterA := dayVersion(releaseADay(t).AddDate(0, 0, 1)) + "-1121000000"
	from := "v" + releasesig.DefaultPolicy.RequireBothFrom + "-1130100000"
	for _, c := range []struct {
		tag     string
		sigs    string
		refused bool
		state   string
	}{
		{tag: "v" + afterA, sigs: "ed25519", refused: false, state: "(state 1)"},
		{tag: from, sigs: "ed25519", refused: true},
		{tag: from, sigs: "both", refused: false, state: "(state 2)"},
	} {
		r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: c.sigs, tag: c.tag})
		if c.refused {
			if r.err == nil || !strings.Contains(r.err.Error(), "both signatures are demanded") {
				t.Fatalf("%s with %s: %+v", c.tag, c.sigs, r)
			}
			continue
		}
		if r.err != nil || !strings.Contains(r.log, c.state) {
			t.Fatalf("%s with %s: %+v", c.tag, c.sigs, r)
		}
	}
}

// provider check-release, as the install scripts run it.
func TestCheckReleaseCommand(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	previousKeys, previousPolicy := minerUpdateKeys, minerUpdatePolicy
	minerUpdateKeys, minerUpdatePolicy = releasesig.Keys{Ed25519: []ed25519.PublicKey{public}}, releasesig.Policy{State: releasesig.State0}
	t.Cleanup(func() { minerUpdateKeys, minerUpdatePolicy = previousKeys, previousPolicy })

	dir := t.TempDir()
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const version = "2026.12.4-1112000000"
	const name = "Provider_Install_Linux-2026.12.4-1112000000.sh"
	script := []byte("#!/bin/sh\necho hello\n")
	sum := sha256.Sum256(script)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	sig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, sums)) + "\n")
	run := func(argv ...string) (int, string) {
		opts, err := docopt.ParseArgs(mainUsage(), append([]string{"check-release"}, argv...), "test")
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		out := &bytes.Buffer{}
		return checkReleaseCmd(opts, out, out), out.String()
	}
	common := []string{"--release=" + version, "--name=" + name, "--sums=" + write("SHA256SUMS", sums)}
	if code, out := run("--probe"); code != 0 || !strings.Contains(out, "check-release 1") {
		t.Fatalf("probe: %d %s", code, out)
	}
	if code, out := run(append(common, "--file="+write("good.sh", script), "--sig="+write("SHA256SUMS.sig", sig))...); code != checkReleaseOk {
		t.Fatalf("good: %d %s", code, out)
	}
	if code, out := run(append(common, "--file="+write("changed.sh", append(script, '#')), "--sig="+write("SHA256SUMS.sig", sig))...); code != checkReleaseRefused || !strings.Contains(out, "don't use it") {
		t.Fatalf("changed file: %d %s", code, out)
	}
	if code, _ := run(append(common, "--file="+write("good.sh", script), "--sig="+write("bad.sig", []byte(base64.StdEncoding.EncodeToString(make([]byte, 64)))))...); code != checkReleaseRefused {
		t.Fatalf("bad signature: %d", code)
	}
	if code, out := run(append(common, "--file="+write("good.sh", script))...); code != checkReleaseUnsigned || !strings.Contains(out, "isn't signed") {
		t.Fatalf("unsigned: %d %s", code, out)
	}
	if code, _ := run("--release=2026.11.28-1111314070", "--name="+name, "--sums="+write("SHA256SUMS", sums), "--file="+write("good.sh", script), "--sig="+write("SHA256SUMS.sig", sig)); code != checkReleaseRefused {
		t.Fatalf("a name without the release version: %d", code)
	}
}

// provider check-release under this build's policy, which the install scripts
// defer to (they are not flipped themselves): an unsigned release is refused
// (exit 10, where state 0 answered 3 and the scripts went on with a warning),
// and from RequireBothFrom on a release without ML-DSA-87 is refused too.
func TestCheckReleaseCommandBuiltInPolicy(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	mlKey, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	previousKeys := minerUpdateKeys
	minerUpdateKeys = releasesig.Keys{Ed25519: []ed25519.PublicKey{public}, MlDsa87: []*mldsa.PublicKey{mlKey.PublicKey()}}
	t.Cleanup(func() { minerUpdateKeys = previousKeys })

	dir := t.TempDir()
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	script := []byte("#!/bin/sh\necho hello\n")
	sum := sha256.Sum256(script)
	afterA := dayVersion(releaseADay(t).AddDate(0, 0, 1)) + "-1121000000"
	from := releasesig.DefaultPolicy.RequireBothFrom + "-1130100000"
	for _, c := range []struct {
		version string
		ed      bool
		ml      bool
		want    int
	}{
		{version: afterA, ed: false, ml: false, want: checkReleaseRefused},
		{version: afterA, ed: false, ml: true, want: checkReleaseRefused},
		{version: afterA, ed: true, ml: false, want: checkReleaseOk},
		{version: from, ed: true, ml: false, want: checkReleaseRefused},
		{version: from, ed: true, ml: true, want: checkReleaseOk},
	} {
		name := "Provider_Install_Linux-" + c.version + ".sh"
		sums := []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
		argv := []string{"check-release", "--release=" + c.version, "--name=" + name, "--file=" + write("script.sh", script), "--sums=" + write("SHA256SUMS", sums)}
		var lines []releasesig.SigLine
		if c.ed {
			edSig := ed25519.Sign(private, sums)
			argv = append(argv, "--sig="+write("SHA256SUMS.sig", []byte(base64.StdEncoding.EncodeToString(edSig)+"\n")))
			lines = append(lines, releasesig.SigLine{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, public), Signature: edSig})
		}
		if c.ml {
			mlSig, err := mlKey.Sign(nil, sums, &mldsa.Options{Context: releasesig.ReleaseContext})
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, releasesig.SigLine{Name: releasesig.MlDsa87Name, KeyId: releasesig.KeyId(releasesig.MlDsa87Name, mlKey.PublicKey().Bytes()), Signature: mlSig})
		}
		if lines != nil {
			argv = append(argv, "--sigs="+write("SHA256SUMS.sigs", releasesig.RenderSigs(lines)))
		}
		opts, err := docopt.ParseArgs(mainUsage(), argv, "test")
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		out := &bytes.Buffer{}
		if code := checkReleaseCmd(opts, out, out); code != c.want {
			t.Errorf("%s, ed25519 %v, ml-dsa-87 %v: exit %d, want %d\n%s", c.version, c.ed, c.ml, code, c.want, out)
		}
	}
}

// releaseADay is the day of connect/releasesig's ReleaseA, or the test stops:
// release A+1 merges only once release A has landed and its day is filled in.
func releaseADay(t *testing.T) time.Time {
	t.Helper()
	if releasesig.ReleaseA == "" {
		t.Fatal("connect/releasesig ReleaseA is empty: fill in the day release A landed before release A+1 merges")
	}
	var year, month, day int
	if n, err := fmt.Sscanf(releasesig.ReleaseA, "%d.%d.%d", &year, &month, &day); n != 3 || err != nil {
		t.Fatalf("ReleaseA %q is not a release day: %v", releasesig.ReleaseA, err)
	}
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// dayVersion is the release version of a day, unpadded as warpctl writes it.
func dayVersion(day time.Time) string {
	return fmt.Sprintf("%d.%d.%d", day.Year(), int(day.Month()), day.Day())
}

// The provider takes the date from which both signatures are demanded from
// connect/releasesig alone (ReleaseA plus 28 days). No Go file in SN sets a
// Policy's RequireBothFrom to a literal outside its tests, or names the
// both-signatures day the 12-10 plan assumed, ReleaseA's day or the day it
// gives.
func TestNoHardCodedReleaseSignatureDate(t *testing.T) {
	literal := regexp.MustCompile(`RequireBothFrom:\s*"`)
	stale := []string{"2027.1.7"}
	if releasesig.ReleaseA != "" {
		stale = append(stale, `"`+releasesig.ReleaseA+`"`, `"`+releasesig.DefaultPolicy.RequireBothFrom+`"`)
	}
	var checked int
	err := filepath.WalkDir("..", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != ".." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata" || name == "third_party") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		for i, line := range strings.Split(string(data), "\n") {
			if !strings.HasSuffix(path, "_test.go") && literal.MatchString(line) {
				t.Errorf("%s:%d: RequireBothFrom set by hand; use releasesig.DefaultPolicy: %s", path, i+1, strings.TrimSpace(line))
			}
			for _, date := range stale {
				if strings.Contains(line, date) && !strings.Contains(line, "stale := ") {
					t.Errorf("%s:%d: names %s; derive it from releasesig.ReleaseA", path, i+1, date)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Fatalf("checked %d Go files; the walk did not reach the module", checked)
	}
}
