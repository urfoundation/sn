// Command operatorlist is the owner's tool for the signed operator list at
// https://ur.xyz/operators.yml, as cli/pricesheet is for the price sheet. It
// holds no key and signs nothing: message prints the exact line to approve and
// the command that signs it on the Ledger, attach adds the signature once its
// signer checks out, and verify reads a file or the published list as miners
// and validators do.
//
//	operatorlist message --in=operators.yml [--serial=N] [--ledger-path=PATH]
//	operatorlist attach --in=operators.yml --serial=N --signature=0x...
//	operatorlist verify --in=FILE | --url=URL
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/operatorlist"
)

const commandUsage = `operatorlist publishes the signed operator list. It holds no key and signs nothing.

  operatorlist message --in=operators.yml [--serial=N] [--ledger-path=PATH]
      Reads the operators from the file and prints the exact line to sign and the
      cast command that signs it on the Ledger. N is the list's serial: one more than
      the serial the file is signed at, or 1, unless given. It refuses an N at or
      below the file's serial, as attach would, so nobody signs it. PATH is the owner
      key's derivation path, which this tool does not hold; without it the printed
      command has a blank to fill in.

  operatorlist attach --in=operators.yml --serial=N --signature=0x...
      Writes the signature as the file's last two lines, in place of any earlier
      signature, leaving every other byte as it is. It refuses an N at or below the
      file's serial and a signature from anyone but the pinned signer, and writes
      only after verifying the whole result.

  operatorlist verify --in=FILE | --url=URL
      Parses strictly and verifies the signature as miners and validators do, and
      prints the signed line.

The list names where each operator serves. Every endpoint must be the operator's
domain or a name under it. Readers take a list only when it is signed, and refuse
one whose serial is lower than the list they hold, so a new list needs a higher
serial than every list published before it.
`

const (
	// ledgerPathBlank stands in for the owner key's derivation path, which stays out of
	// this code. cast cannot read it as a path, so the command fails until it is filled.
	ledgerPathBlank = "<ledger-path>"
	readTimeout     = 30 * time.Second
)

var (
	wholeText      = regexp.MustCompile(`^[1-9][0-9]*$`)
	ledgerPathText = regexp.MustCompile(`^m(/[0-9]+'?)+$`)
	// a signature exactly as cast prints it
	signatureText = regexp.MustCompile(`^0x[0-9a-fA-F]{130}$`)
)

// dependencies are what a test replaces: the signer here is always the pinned one.
type dependencies struct {
	signer common.Address
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, dependencies{signer: operatorlist.MainnetSigner()}); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "operatorlist:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, deps dependencies) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(stdout, commandUsage)
		return err
	}
	command := args[0]
	if command != "message" && command != "attach" && command != "verify" {
		return fmt.Errorf("unknown command %q; use --help", command)
	}
	opts, err := parseOptions(command, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		_, err := io.WriteString(stdout, commandUsage)
		return err
	}
	if err != nil {
		return err
	}
	switch command {
	case "message":
		return runMessage(opts, stdout, deps)
	case "attach":
		return runAttach(opts, stdout, deps)
	default:
		return runVerify(ctx, opts, stdout, deps)
	}
}

type options struct {
	in, url, serial, signature, ledgerPath string
}

// parseOptions takes every number as text. The flag package's own integers read
// 010 as 8 and 0x10 as 16, which is no way to name a serial.
func parseOptions(command string, args []string) (*options, error) {
	opts := &options{}
	flags := flag.NewFlagSet("operatorlist "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.in, "in", "", "the operator list file")
	if command == "message" || command == "attach" {
		flags.StringVar(&opts.serial, "serial", "", "the list's serial")
	}
	if command == "message" {
		flags.StringVar(&opts.ledgerPath, "ledger-path", "", "the owner key's derivation path, for the printed cast command")
	}
	if command == "attach" {
		flags.StringVar(&opts.signature, "signature", "", "the signature cast printed")
	}
	if command == "verify" {
		flags.StringVar(&opts.url, "url", "", "fetch the list from this address instead of --in")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, err
		}
		return nil, fmt.Errorf("%s: %w; use --help", command, err)
	}
	if flags.NArg() != 0 {
		return nil, fmt.Errorf("%s takes no positional arguments, got %q; use --help", command, flags.Arg(0))
	}
	return opts, nil
}

// draft is a list on its way to a signature.
type draft struct {
	raw  []byte
	list operatorlist.List
	// the serial the file is signed at now, 0 when it is unsigned; its
	// signature may no longer match the operators, which may have been edited
	// since
	signedSerial uint64
	serial       uint64
	line         string
}

func loadDraft(opts *options, serialRequired bool) (*draft, error) {
	if opts.in == "" {
		return nil, errors.New("--in is required")
	}
	raw, err := os.ReadFile(opts.in)
	if err != nil {
		return nil, err
	}
	list, signature, err := operatorlist.ParseSigned(raw)
	if err != nil {
		return nil, err
	}
	d := &draft{raw: raw, list: list}
	if signature != nil {
		d.signedSerial = signature.Serial
	}
	switch {
	case opts.serial == "" && serialRequired:
		return nil, errors.New("--serial is required: the serial message printed the line for")
	case opts.serial == "":
		d.serial = d.signedSerial + 1
	default:
		if !wholeText.MatchString(opts.serial) {
			return nil, fmt.Errorf("--serial must be a whole number from 1, got %q", opts.serial)
		}
		if d.serial, err = strconv.ParseUint(opts.serial, 10, 64); err != nil {
			return nil, fmt.Errorf("--serial is out of range: %q", opts.serial)
		}
	}
	if d.serial <= d.signedSerial {
		return nil, fmt.Errorf("serial %d is not after the file's serial %d: readers refuse a list whose serial is not higher than the list they hold, so a new list needs a higher serial", d.serial, d.signedSerial)
	}
	d.line = list.Message(operatorlist.MainnetChainID, operatorlist.MainnetNetuid, d.serial)
	return d, nil
}

func runMessage(opts *options, stdout io.Writer, deps dependencies) error {
	ledgerPath, ledgerNote := opts.ledgerPath, ""
	if ledgerPath == "" {
		ledgerPath = ledgerPathBlank
		ledgerNote = "\nPut the owner key's derivation path in place of " + ledgerPathBlank + ", or pass --ledger-path.\n"
	} else if !ledgerPathText.MatchString(ledgerPath) {
		return fmt.Errorf("--ledger-path must look like m/44'/60'/0'/0/0, got %q", ledgerPath)
	}
	d, err := loadDraft(opts, false)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, `The line to sign:

%[1]s

Sign it with the Ledger's Ethereum app open. The device must show exactly this line,
and the key is %[2]s:

cast wallet sign --ledger --mnemonic-derivation-path "%[3]s" "%[1]s"
%[6]s
Then attach the signature it prints:

go run ./cli/operatorlist attach --in=%[4]s --serial=%[5]d --signature=0x...
`, d.line, deps.signer, ledgerPath, opts.in, d.serial, ledgerNote)
	return err
}

func runAttach(opts *options, stdout io.Writer, deps dependencies) error {
	d, err := loadDraft(opts, true)
	if err != nil {
		return err
	}
	if !signatureText.MatchString(opts.signature) {
		return errors.New("--signature must be 0x and 65 bytes of hex, as cast prints it")
	}
	signatureBytes, err := hex.DecodeString(opts.signature[2:])
	if err != nil {
		return fmt.Errorf("--signature: %w", err)
	}
	signature := &operatorlist.Signature{Serial: d.serial, Bytes: signatureBytes}
	if err := d.list.Verify(signature, operatorlist.MainnetChainID, operatorlist.MainnetNetuid, deps.signer); err != nil {
		return fmt.Errorf("%w\nThe signature must be over exactly this line, built from the file's operators and --serial:\n%s", err, d.line)
	}
	next, err := operatorlist.WithSignature(d.raw, *signature)
	if err != nil {
		return err
	}
	// read the bytes about to be written as any reader would
	list, written, err := operatorlist.ParseSigned(next)
	if err == nil {
		err = list.Verify(written, operatorlist.MainnetChainID, operatorlist.MainnetNetuid, deps.signer)
	}
	if err == nil && (!list.Equal(d.list) || written.Serial != d.serial) {
		err = errors.New("the result does not name the same operators at this serial")
	}
	if err != nil {
		return fmt.Errorf("nothing written: %w", err)
	}
	if err := writeFileAtomic(opts.in, next); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Signed %s at serial %d, by %s:\n\n%s\n\nCheck the whole file before publishing it:\n\ngo run ./cli/operatorlist verify --in=%s\n", opts.in, d.serial, deps.signer, d.line, opts.in)
	return err
}

func runVerify(ctx context.Context, opts *options, stdout io.Writer, deps dependencies) error {
	if (opts.in == "") == (opts.url == "") {
		return errors.New("verify takes exactly one of --in and --url")
	}
	source := opts.in
	var raw []byte
	var err error
	if opts.url != "" {
		source = opts.url
		raw, err = fetchList(ctx, opts.url)
	} else {
		raw, err = os.ReadFile(opts.in)
	}
	if err != nil {
		return err
	}
	list, signature, err := operatorlist.ParseSigned(raw)
	if err != nil {
		return err
	}
	if err := list.Verify(signature, operatorlist.MainnetChainID, operatorlist.MainnetNetuid, deps.signer); err != nil {
		if errors.Is(err, operatorlist.ErrUnsigned) {
			return fmt.Errorf("%s is unsigned: readers from the signed-list release on refuse it; sign it with message and attach", source)
		}
		return err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s: serial %d, signed by %s, %d operators:\n", source, signature.Serial, deps.signer, len(list.Operators))
	for _, operator := range list.Operators {
		fmt.Fprintf(&out, "  %s  api %s  connect %s\n", operator.Domain, operator.ApiUrl, operator.ConnectUrl)
	}
	fmt.Fprintf(&out, "Signed line:\n%s\n", list.Message(operatorlist.MainnetChainID, operatorlist.MainnetNetuid, signature.Serial))
	_, err = io.WriteString(stdout, out.String())
	return err
}

func fetchList(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/yaml, text/plain")
	request.Header.Set("Cache-Control", "no-cache")
	// readers take the list from the published address; a redirect would leave it
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered HTTP %d", url, response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, operatorlist.MaximumBytes+1))
}

// writeFileAtomic replaces the file whole, so a failure leaves the old one intact.
func writeFileAtomic(path string, data []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), target)
}
