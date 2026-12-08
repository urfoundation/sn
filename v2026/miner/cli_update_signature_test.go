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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect/v2026/releasesig"
)

// signedReleaseCase serves a release over httptest: the archive, and
// optionally SHA256SUMS, SHA256SUMS.sig and SHA256SUMS.sigs, signed by keys
// made here.
type signedReleaseCase struct {
	sums     func(name string, archive []byte) string // nil: no SHA256SUMS
	sign     bool                                     // false: no SHA256SUMS.sig
	badSig   bool
	required bool
	// sigs: "" no SHA256SUMS.sigs; "both"; "ed25519" (ML-DSA-87 stripped);
	// "other-ml-dsa" (an ML-DSA-87 signature from another key under ours)
	sigs   string
	policy *releasesig.Policy // nil: this build's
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
	previousKeys, previousRequired, previousWarn, previousLog, previousPolicy := minerUpdateKeys, requireUpdateSignature, minerUpdateWarn, minerUpdateLog, minerUpdateBasePolicy
	warn, log := &bytes.Buffer{}, &bytes.Buffer{}
	minerUpdateKeys = releasesig.Keys{Ed25519: []ed25519.PublicKey{public}, MlDsa87: []*mldsa.PublicKey{mlKey.PublicKey()}}
	requireUpdateSignature, minerUpdateWarn, minerUpdateLog = c.required, warn, log
	if c.policy != nil {
		minerUpdateBasePolicy = *c.policy
	}
	t.Cleanup(func() {
		minerUpdateKeys, requireUpdateSignature, minerUpdateWarn, minerUpdateLog, minerUpdateBasePolicy = previousKeys, previousRequired, previousWarn, previousLog, previousPolicy
	})

	name := "urnetwork-provider-" + strings.TrimPrefix(updaterTestNewerTag, "v") + ".tar.gz"
	archive := updaterTestArchive(t, updaterTestNewerStamp)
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
			lines := []releasesig.SigLine{{Name: releasesig.Ed25519Name, KeyId: releasesig.KeyId(releasesig.Ed25519Name, public), Signature: ed25519.Sign(private, sums)}}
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
		"tag_name":     updaterTestNewerTag,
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
	if installed := strings.Contains(string(raw), updaterTestNewerStamp); installed != (err == nil) {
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
	err, warn := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, sign: true, required: true})
	if err != nil || warn != "" {
		t.Fatalf("a signed release: err=%v warn=%q", err, warn)
	}
}

func TestUpdateBadSignatureRefused(t *testing.T) {
	skipOnWindows(t)
	err, _ := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums, sign: true, badSig: true})
	if err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a bad signature: err=%v", err)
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

func TestUpdateUnsignedWarnsWhenNotRequired(t *testing.T) {
	skipOnWindows(t)
	err, warn := runSignedReleaseCase(t, signedReleaseCase{sums: goodSums})
	if err != nil || !strings.Contains(warn, "isn't signed") {
		t.Fatalf("an unsigned release, not required: err=%v warn=%q", err, warn)
	}
}

func TestUpdateUnsignedRefusedWhenRequired(t *testing.T) {
	skipOnWindows(t)
	err, _ := runSignedReleaseCase(t, signedReleaseCase{required: true})
	if err == nil || !strings.Contains(err.Error(), "Ed25519 signature of SHA256SUMS is missing") {
		t.Fatalf("an unsigned release, required: err=%v", err)
	}
}

func TestUpdateSignatureDefaultIsNotRequired(t *testing.T) {
	if requireUpdateSignature {
		t.Fatal("requireUpdateSignature should start false (staged rollout)")
	}
	if minerUpdateBasePolicy != releasesig.DefaultPolicy || len(minerUpdateKeys.Ed25519) == 0 ||
		base64.StdEncoding.EncodeToString(minerUpdateKeys.Ed25519[0]) != "Qm4V/UTZcuIRMFJuAzDhxf2CK6ycwxF0HFOcFhXBIYQ=" ||
		len(minerUpdateKeys.MlDsa87) != len(releasesig.ReleaseKeys.MlDsa87) {
		t.Fatal("the provider must use connect/releasesig's built-in policy and keys, with today's Ed25519 key first")
	}
}

func TestUpdateBothSignaturesInstall(t *testing.T) {
	skipOnWindows(t)
	r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "both", policy: &releasesig.Policy{State: releasesig.State2}})
	if r.err != nil || r.warn != "" || !strings.Contains(r.log, "ed25519 good, ml-dsa-87 good (state 2)") {
		t.Fatalf("both signatures: %+v", r)
	}
}

// Now (state 0): a stripped ML-DSA-87 signature is logged, and installs.
func TestUpdateMlDsaStrippedIsLoggedNow(t *testing.T) {
	skipOnWindows(t)
	r := runSignedReleaseCase2(t, signedReleaseCase{sums: goodSums, sign: true, sigs: "ed25519"})
	if r.err != nil || r.warn != "" || !strings.Contains(r.log, "ml-dsa-87 missing (state 0)") {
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

// provider check-release, as the install scripts run it.
func TestCheckReleaseCommand(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	previousKeys, previousPolicy := minerUpdateKeys, minerUpdateBasePolicy
	minerUpdateKeys, minerUpdateBasePolicy = releasesig.Keys{Ed25519: []ed25519.PublicKey{public}}, releasesig.Policy{State: releasesig.State0}
	t.Cleanup(func() { minerUpdateKeys, minerUpdateBasePolicy = previousKeys, previousPolicy })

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
