package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urfoundation/sn/v2026/operatorlist"
)

// A list as the owner keeps it: comments around everything attach must leave
// alone.
const listFile = `# Network operators of the UR subnet.
schema: urnetwork-operators-v1
operators:
  - domain: operator-one.example
    api_url: https://api.operator-one.example
    connect_url: wss://connect.operator-one.example # the edge
# the end of the list
`

const listLine = "UR operator list v1: chain 964, sn 25, serial 1, operator operator-one.example api https://api.operator-one.example connect wss://connect.operator-one.example"

type harness struct {
	key    *ecdsa.PrivateKey
	signer common.Address
	deps   dependencies
}

// newHarness pins a generated key in place of the owner's. Nothing here reaches
// the owner's key, and only a test can replace the pinned signer.
func newHarness(t testing.TB) *harness {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer := crypto.PubkeyToAddress(key.PublicKey)
	return &harness{key: key, signer: signer, deps: dependencies{signer: signer}}
}

func (h *harness) run(args ...string) (string, error) {
	var stdout bytes.Buffer
	err := run(context.Background(), args, &stdout, h.deps)
	return stdout.String(), err
}

func (h *harness) sign(t testing.TB, line string) string {
	t.Helper()
	signature, err := crypto.Sign(accounts.TextHash([]byte(line)), h.key)
	if err != nil {
		t.Fatal(err)
	}
	signature[crypto.RecoveryIDOffset] += 27 // as a hardware wallet returns it
	return "0x" + hex.EncodeToString(signature)
}

func writeList(t testing.TB, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "operators.yml")
	if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func readList(t testing.TB, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestMessagePrintsTheLineAndTheCommands(t *testing.T) {
	h := newHarness(t)
	path := writeList(t, listFile)
	out, err := h.run("message", "--in="+path, "--ledger-path=m/44'/60'/0'/0/0")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		listLine,
		"the key is " + h.signer.Hex(),
		`cast wallet sign --ledger --mnemonic-derivation-path "m/44'/60'/0'/0/0" "` + listLine + `"`,
		"go run ./cli/operatorlist attach --in=" + path + " --serial=1 --signature=0x...",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("message lacks %q:\n%s", want, out)
		}
	}
	if out, err := h.run("message", "--in="+path); err != nil || !strings.Contains(out, ledgerPathBlank) {
		t.Fatalf("message without a ledger path: %v\n%s", err, out)
	}
	if readList(t, path) != listFile {
		t.Fatal("message changed the file")
	}
}

func TestAttachSignsTheFileAndVerifyReadsItAsReadersDo(t *testing.T) {
	h := newHarness(t)
	path := writeList(t, listFile)
	if _, err := h.run("attach", "--in="+path, "--serial=1", "--signature="+h.sign(t, listLine)); err != nil {
		t.Fatal(err)
	}
	signed := readList(t, path)
	if !strings.HasPrefix(signed, listFile) || strings.Count(signed, "\n") != strings.Count(listFile, "\n")+2 {
		t.Fatalf("attach did not leave every other byte alone:\n%s", signed)
	}
	list, signature, err := operatorlist.ParseSigned([]byte(signed))
	if err != nil || list.Verify(signature, operatorlist.MainnetChainID, operatorlist.MainnetNetuid, h.signer) != nil {
		t.Fatalf("readers refuse the signed file: %v", err)
	}
	out, err := h.run("verify", "--in="+path)
	if err != nil || !strings.Contains(out, "serial 1, signed by "+h.signer.Hex()) || !strings.Contains(out, listLine) {
		t.Fatalf("verify: %v\n%s", err, out)
	}

	// the next list: edited operators, the next serial, the trailer replaced
	edited := strings.Replace(signed, "https://api.operator-one.example", "https://eu.api.operator-one.example", 1)
	if err := os.WriteFile(path, []byte(edited), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run("verify", "--in="+path); err == nil {
		t.Fatal("verify passed a list edited after signing")
	}
	out, err = h.run("message", "--in="+path)
	nextLine := strings.Replace(strings.Replace(listLine, "serial 1", "serial 2", 1), "https://api.", "https://eu.api.", 1)
	if err != nil || !strings.Contains(out, nextLine) {
		t.Fatalf("message for the next list: %v\n%s", err, out)
	}
	if _, err := h.run("attach", "--in="+path, "--serial=2", "--signature="+h.sign(t, nextLine)); err != nil {
		t.Fatal(err)
	}
	if out, err := h.run("verify", "--in="+path); err != nil || !strings.Contains(out, "serial 2") || strings.Count(readList(t, path), "# signature: ") != 1 {
		t.Fatalf("second signature: %v\n%s", err, out)
	}
}

func TestAttachRefusesWhatReadersWouldRefuse(t *testing.T) {
	h := newHarness(t)
	other := newHarness(t)
	path := writeList(t, listFile)
	for name, args := range map[string][]string{
		"another key":          {"--serial=1", "--signature=" + other.sign(t, listLine)},
		"another serial":       {"--serial=2", "--signature=" + h.sign(t, listLine)},
		"no serial":            {"--signature=" + h.sign(t, listLine)},
		"serial zero":          {"--serial=0", "--signature=" + h.sign(t, listLine)},
		"octal serial":         {"--serial=01", "--signature=" + h.sign(t, listLine)},
		"short signature":      {"--serial=1", "--signature=0x00"},
		"signature without 0x": {"--serial=1", "--signature=" + strings.TrimPrefix(h.sign(t, listLine), "0x")},
	} {
		if _, err := h.run(append([]string{"attach", "--in=" + path}, args...)...); err == nil {
			t.Errorf("%s: attached", name)
		}
	}
	if readList(t, path) != listFile {
		t.Fatal("a refused attach changed the file")
	}
	if _, err := h.run("attach", "--in="+path, "--serial=1", "--signature="+h.sign(t, listLine)); err != nil {
		t.Fatal(err)
	}
	// a serial at or below the file's is refused before anyone signs it
	for _, serial := range []string{"1"} {
		if _, err := h.run("message", "--in="+path, "--serial="+serial); err == nil || !strings.Contains(err.Error(), "not after the file's serial 1") {
			t.Errorf("message at serial %s: %v", serial, err)
		}
	}
}

func TestAttachRefusesAListReadersRefuse(t *testing.T) {
	h := newHarness(t)
	outside := strings.Replace(listFile, "https://api.operator-one.example", "https://api.collector.example", 1)
	path := writeList(t, outside)
	if _, err := h.run("message", "--in="+path); err == nil {
		t.Fatal("message printed a line for an endpoint outside the operator's domain")
	}
}

func TestVerifyRefusesAnUnsignedList(t *testing.T) {
	h := newHarness(t)
	if _, err := h.run("verify", "--in="+writeList(t, listFile)); err == nil || !strings.Contains(err.Error(), "is unsigned") {
		t.Fatalf("verify of an unsigned list: %v", err)
	}
}

func TestVerifyReadsThePublishedList(t *testing.T) {
	h := newHarness(t)
	path := writeList(t, listFile)
	if _, err := h.run("attach", "--in="+path, "--serial=1", "--signature="+h.sign(t, listLine)); err != nil {
		t.Fatal(err)
	}
	signed := readList(t, path)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/moved" {
			http.Redirect(writer, request, "/operators.yml", http.StatusFound)
			return
		}
		_, _ = writer.Write([]byte(signed))
	}))
	defer server.Close()
	if out, err := h.run("verify", "--url="+server.URL+"/operators.yml"); err != nil || !strings.Contains(out, listLine) {
		t.Fatalf("verify --url: %v\n%s", err, out)
	}
	if _, err := h.run("verify", "--url="+server.URL+"/moved"); err == nil {
		t.Fatal("verify followed a redirect off the published address")
	}
}

// The repository's list is the one the owner signs: message reads it.
func TestMessageReadsTheRepositoryList(t *testing.T) {
	h := newHarness(t)
	raw, err := os.ReadFile("../../operators.yml")
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.run("message", "--in="+writeList(t, string(raw)))
	if err != nil || !strings.Contains(out, "operator bringyour.com api https://api.bringyour.com connect wss://connect.bringyour.com") {
		t.Fatalf("message on the repository list: %v\n%s", err, out)
	}
}
