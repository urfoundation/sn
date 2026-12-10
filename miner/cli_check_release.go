package miner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/docopt/docopt-go"

	"github.com/urnetwork/connect/releasesig"
)

// provider check-release checks a file from a release against the release's
// signed SHA256SUMS, with the same rule provider update uses on itself. The
// install scripts call it on the provider that is already installed: a shell
// script can't check ML-DSA-87, and many machines have no OpenSSL 3 to check
// Ed25519. The installed provider was itself checked when it was installed.
//
// Exit codes: 0 the file is the one the signed list names; 3 the release is
// not signed, and the policy lets that through on the digest alone (the
// script warns), which only a state 0 policy does: this build's demands
// Ed25519, so it answers 10 for an unsigned release; 10 refused, don't use
// the file. A script first runs `provider check-release --probe`: a provider
// older than this command fails it, and the script falls back to its own
// Ed25519 check.
const (
	checkReleaseOk       = 0
	checkReleaseUnsigned = 3
	checkReleaseRefused  = 10
	// the largest SHA256SUMS or signature file read
	checkReleaseMaxList = 1 << 20
)

func checkReleaseCmd(opts docopt.Opts, stdout io.Writer, stderr io.Writer) int {
	if cliOptBool(opts, "--probe") {
		fmt.Fprintln(stdout, "check-release 1")
		return checkReleaseOk
	}
	str := func(name string) string {
		value, _ := opts.String(name)
		return value
	}
	version, name, filePath := str("--release"), str("--name"), str("--file")
	var files [3][]byte
	for i, flag := range []string{"--sums", "--sig", "--sigs"} {
		// an empty path: the release has no such file
		path := str(flag)
		if path == "" {
			continue
		}
		body, err := readCheckReleaseList(path)
		if err != nil {
			fmt.Fprintf(stderr, "check-release: %s: %v\n", flag, err)
			return checkReleaseRefused
		}
		files[i] = body
	}
	want, err := minerCheckRelease(version, releasesig.Release{Version: version, Sha256Sums: files[0], Sig: files[1], Sigs: files[2]}, name, stderr, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "check-release: %v\n", err)
		return checkReleaseRefused
	}
	if want == "" {
		return checkReleaseUnsigned
	}
	file, err := os.Open(filePath)
	if err != nil {
		fmt.Fprintf(stderr, "check-release: %v\n", err)
		return checkReleaseRefused
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		fmt.Fprintf(stderr, "check-release: %v\n", err)
		return checkReleaseRefused
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		fmt.Fprintf(stderr, "check-release: %s has sha256 %s, but the signed SHA256SUMS says %s; don't use it\n", name, got, want)
		return checkReleaseRefused
	}
	fmt.Fprintf(stdout, "%s matches the signed SHA256SUMS of release %s\n", name, version)
	return checkReleaseOk
}

func readCheckReleaseList(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, checkReleaseMaxList+1))
	if err != nil {
		return nil, err
	}
	if checkReleaseMaxList < len(body) {
		return nil, fmt.Errorf("over %d bytes", checkReleaseMaxList)
	}
	return body, nil
}
