//go:build linux || darwin

// A provider binds with no command at its host, over the real sdk HTTP path and with
// real files in its state directory. The consent, keys and manifest come from this
// repository's own protocol and crv4 packages, so these also hold the sdk's copies
// of them to the originals. The refusals themselves are the sdk's tests.
package miner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	gojwt "github.com/golang-jwt/jwt/v5"
	"golang.org/x/net/proxy"

	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/miner/onchain"
	"github.com/urfoundation/sn/v2026/operatorlist"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
	sdkprotocol "github.com/urnetwork/sdk/v2026/sn/protocol"
)

const (
	fleetAutoNetworkId = "00000000-0000-0000-0000-000000000301"
	fleetAutoClientA   = "00000000-0000-0000-0000-0000000000a1"
	fleetAutoClientB   = "00000000-0000-0000-0000-0000000000a2"
)

func fleetAutoSeed(start byte) (out [32]byte) {
	for i := range out {
		out[i] = start + byte(i)
	}
	return out
}

// A wallet's signature: <Bytes> wrapped, sr25519, the way the real signer does it.
func fleetAutoWalletSign(t *testing.T, seed [32]byte, message string) string {
	t.Helper()
	keypair, err := crv4.KeypairFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := keypair.Sign([]byte("<Bytes>" + message + "</Bytes>"))
	if err != nil {
		t.Fatal(err)
	}
	return "0x" + hex.EncodeToString(signature)
}

// A consent exactly as the server issues one, signed by the coldkey.
func fleetAutoConsent(t *testing.T, coldkeySeed [32]byte) string {
	t.Helper()
	keypair, err := crv4.KeypairFromSeed(coldkeySeed)
	if err != nil {
		t.Fatal(err)
	}
	operatorSeed := fleetAutoSeed(0x11)
	operator, err := crypto.ToECDSA(operatorSeed[:])
	if err != nil {
		t.Fatal(err)
	}
	networkId, err := connect.ParseId(fleetAutoNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	statement := protocol.NetworkWalletMappingStatement{
		Domain: protocol.ClientKeyHistoryDomain{
			ChainID:          964,
			GenesisHash:      fleetAutoSeed(0xa0),
			Netuid:           25,
			Coordinator:      common.HexToAddress("0x0000000000000000000000000000000000000007"),
			SettlementVault:  common.HexToAddress("0x0000000000000000000000000000000000000008"),
			DeploymentIDHash: fleetAutoSeed(0xb0),
			PolicyHash:       fleetAutoSeed(0xc0),
			NoID:             7,
		},
		UserId:       [16]byte{7},
		NetworkId:    [16]byte(networkId),
		Coldkey:      keypair.PublicKey(),
		Generation:   1,
		Nonce:        fleetAutoSeed(0xd0),
		IssuedAt:     1791244800,
		ExpiresAt:    1791244800 + 300,
		FromEpoch:    43,
		ThroughEpoch: 43 + 65535,
	}
	boundary := protocol.ClientKeyEffectiveBoundary{Epoch: 42, Block: 2116800, Hash: fleetAutoSeed(0xe0)}
	if err := protocol.SignProspectiveNetworkWalletMapping(&statement, boundary, operator); err != nil {
		t.Fatal(err)
	}
	message, err := statement.Message()
	if err != nil {
		t.Fatal(err)
	}
	return message
}

// The server's side of the device routes, as the sdk sees it over HTTP.
type fleetAutoServer struct {
	stateLock sync.Mutex
	// by client id
	work       map[string]map[string]any
	signatures map[string][]map[string]string
	leaves     map[string][]map[string]any
	binding    map[string]map[string]any
	// what a client gets in place of an answer: a status, or a body that isn't one
	statuses map[string]int
	bodies   map[string]string
	asked    []string
	// every request, before it's answered, with no lock held: a test does here what
	// happens at the host while the server takes its time. Set before the first one
	beforeAnswer func(client string, path string)
	server       *httptest.Server
}

func newFleetAutoServer(t *testing.T) *fleetAutoServer {
	t.Helper()
	self := &fleetAutoServer{
		work:       map[string]map[string]any{},
		signatures: map[string][]map[string]string{},
		leaves:     map[string][]map[string]any{},
		binding:    map[string]map[string]any{},
		statuses:   map[string]int{},
		bodies:     map[string]string{},
	}
	self.server = httptest.NewServer(http.HandlerFunc(self.serve))
	t.Cleanup(self.server.Close)
	return self
}

// The queries of a client's checks.
func (self *fleetAutoServer) askedBy(client string) []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	queries := []string{}
	for _, asked := range self.asked {
		if query, ok := strings.CutPrefix(asked, client+"?"); ok {
			queries = append(queries, query)
		}
	}
	return queries
}

func (self *fleetAutoServer) signaturesOf(client string) []map[string]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]map[string]string{}, self.signatures[client]...)
}

func (self *fleetAutoServer) leavesOf(client string) []map[string]any {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]map[string]any{}, self.leaves[client]...)
}

func (self *fleetAutoServer) offer(client string, work map[string]any) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work[client] = work
}

// Answers a client with a status, or with a body that isn't an answer, until both are
// empty again.
func (self *fleetAutoServer) fail(client string, status int, body string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.statuses[client], self.bodies[client] = status, body
}

func (self *fleetAutoServer) serve(w http.ResponseWriter, request *http.Request) {
	token := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
	clientId, err := clientauth.ClientIdFromJwt(token)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	client := clientId.String()
	if self.beforeAnswer != nil {
		self.beforeAnswer(client, request.URL.Path)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if status := self.statuses[client]; status != 0 {
		http.Error(w, "synthetic refusal", status)
		return
	}
	if body := self.bodies[client]; body != "" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
		return
	}
	answer := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	switch request.URL.Path {
	case "/sn/fleet/device":
		self.asked = append(self.asked, client+"?"+request.URL.RawQuery)
		work := self.work[client]
		if work == nil {
			work = map[string]any{"next_check_seconds": 86400}
		}
		answer(work)
	case "/sn/fleet/device/signature":
		var args map[string]string
		_ = json.NewDecoder(request.Body).Decode(&args)
		self.signatures[client] = append(self.signatures[client], args)
		answer(map[string]any{"accepted": true})
	case "/sn/fleet/device/binding":
		binding := self.binding[client]
		if binding == nil {
			binding = map[string]any{"bound": false}
		}
		answer(binding)
	case "/sn/fleet/device/leave":
		var args map[string]any
		_ = json.NewDecoder(request.Body).Decode(&args)
		self.leaves[client] = append(self.leaves[client], args)
		answer(map[string]any{"left": true, "effective_epoch": args["effective_epoch"]})
	default:
		http.NotFound(w, request)
	}
}

func fleetAutoToken(t *testing.T, clientId string) string {
	t.Helper()
	token, err := gojwt.NewWithClaims(gojwt.SigningMethodNone, gojwt.MapClaims{"network_id": fleetAutoNetworkId, "client_id": clientId, "device_id": "00000000-0000-0000-0000-000000000202"}).SignedString(gojwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func fleetAutoId(t *testing.T, value string) connect.Id {
	t.Helper()
	id, err := connect.ParseId(value)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A fresh sdk device over real HTTP and this host's state directory: what a provider
// process has after it starts.
func fleetAutoDevice(t *testing.T, server *fleetAutoServer, clientId string, seed []byte) *sdk.SnFleetDevice {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	strategy := connect.NewClientStrategy(ctx, connect.DefaultClientStrategySettings())
	t.Cleanup(strategy.Close)
	api := sdk.NewApi(ctx, strategy, server.server.URL)
	t.Cleanup(func() { _ = api.CloseAndWait(context.Background()) })
	api.SetByJwt(fleetAutoToken(t, clientId))
	return sdk.NewSnFleetDeviceWithClientKey(ctx, api, fleetAutoId(t, clientId), seed, fleetAutoStore(t, clientId))
}

// The state file of a client of this host, as another process opens it.
func fleetAutoStore(t *testing.T, clientId string) *providerFleetStore {
	t.Helper()
	stateDir, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	return newProviderFleetStore(stateDir, fleetAutoId(t, clientId))
}

func fleetAutoCheck(t *testing.T, device *sdk.SnFleetDevice) *sdk.SnFleetDeviceCheckResult {
	t.Helper()
	result, err := device.CheckSync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// What a slot's log says about results, in order.
func fleetAutoLog(results ...*sdk.SnFleetDeviceCheckResult) string {
	var logged bytes.Buffer
	log := &providerFleetLog{provider: 4, out: &logged}
	for _, result := range results {
		log.SnFleetDeviceChecked(result)
	}
	return logged.String()
}

// The server's offer of a generation to one client: the manifest, binding and hotkey
// signature from this repository's protocol, in the wire form the sdk parses.
func fleetAutoWork(t *testing.T, coldkeySeed [32]byte, hotkeySeed [32]byte, clientId string, clientKey [32]byte, generation uint64, withConsent bool) map[string]any {
	t.Helper()
	coldkey, err := crv4.KeypairFromSeed(coldkeySeed)
	if err != nil {
		t.Fatal(err)
	}
	hotkey, err := crv4.KeypairFromSeed(hotkeySeed)
	if err != nil {
		t.Fatal(err)
	}
	member := protocol.FleetMember{ClientID: [16]byte(fleetAutoId(t, clientId)), ClientKey: clientKey}
	manifest := protocol.FleetManifest{Schema: protocol.FleetManifestSchema, ChainID: 964, Netuid: 25, FleetID: fleetAutoSeed(0xf0), Hotkey: hotkey.PublicKey(), Generation: generation, Members: []protocol.FleetMember{member}}
	copy(manifest.Coordinator[:], common.HexToAddress("0xc18925925e2b7bb9059b7d696b8c92762ae86406").Bytes())
	binding, err := manifest.Binding(member, 5*generation, 5*generation+11)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := binding.Digest()
	if err != nil {
		t.Fatal(err)
	}
	hotkeySignature, err := hotkey.Sign(digest[:])
	if err != nil {
		t.Fatal(err)
	}
	bindingJson, err := json.Marshal(newFleetSignBinding(binding))
	if err != nil {
		t.Fatal(err)
	}
	authorization, err := sdkprotocol.FleetHotkeyAuthorization{ChainID: 964, Netuid: 25, Coordinator: binding.Coordinator, NetworkID: [16]byte(fleetAutoId(t, fleetAutoNetworkId)), Coldkey: coldkey.PublicKey(), Hotkey: hotkey.PublicKey()}.Message()
	if err != nil {
		t.Fatal(err)
	}
	work := map[string]any{
		"binding_open":       true,
		"next_check_seconds": 3600,
		"binding_json":       string(bindingJson),
		"hotkey_signature":   "0x" + hex.EncodeToString(hotkeySignature),
		"authorization":      map[string]string{"message": authorization, "signature": fleetAutoWalletSign(t, coldkeySeed, authorization)},
	}
	if withConsent {
		consent := fleetAutoConsent(t, coldkeySeed)
		work["consent"] = map[string]string{"message": consent, "signature": fleetAutoWalletSign(t, coldkeySeed, consent)}
	}
	return work
}

func fleetAutoKey(t *testing.T) ([]byte, [32]byte) {
	t.Helper()
	dir := providerRegistrationPrivateDir(t)
	t.Setenv("URNETWORK_STATE_DIR", dir)
	seed := fleetAutoSeed(0x31)
	return seed[:], [32]byte(ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey))
}

// Full circle: the provider asks, checks, signs and sends with no command at the
// host, and the coordinator's calldata builds from what it sent. Each step uses this
// repository's verifier, not the sdk's.
func TestProviderBindsWithNoCommand(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	coldkeySeed, hotkeySeed := fleetAutoSeed(0x51), fleetAutoSeed(0x71)
	server.work[fleetAutoClientA] = fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 2, true)

	device := fleetAutoDevice(t, server, fleetAutoClientA, seed)
	result, err := device.CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != sdk.SnFleetDeviceActionSigned || result.Generation != 2 || result.SendFailed {
		t.Fatalf("result %+v", result)
	}
	// the sdk's http strategy may race a fresh process's first read over its routes
	if len(server.asked) == 0 || !strings.Contains(server.asked[0], "need_consent=1") {
		t.Fatalf("asked %v", server.asked)
	}
	sent := server.signatures[fleetAutoClientA]
	if len(sent) != 1 || sent[0]["refusal"] != "" {
		t.Fatalf("sent %+v", sent)
	}

	var binding fleetSignBinding
	if err := json.Unmarshal([]byte(server.work[fleetAutoClientA]["binding_json"].(string)), &binding); err != nil {
		t.Fatal(err)
	}
	parsed := fleetAutoParseBinding(t, binding)
	clientSignature, err := hex.DecodeString(strings.TrimPrefix(sent[0]["client_signature"], "0x"))
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.VerifyClient(clientSignature) {
		t.Fatal("this repository's verifier refuses the client signature")
	}
	hotkeySignature, err := hex.DecodeString(strings.TrimPrefix(server.work[fleetAutoClientA]["hotkey_signature"].(string), "0x"))
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.VerifyHotkey(hotkeySignature) {
		t.Fatal("hotkey signature")
	}
	if _, err := onchain.BuildFleetBindingCalldata(parsed, clientSignature, hotkeySignature); err != nil {
		t.Fatal(err)
	}
	digest, err := parsed.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if sent[0]["digest"] != fleetSignHex(digest[:]) {
		t.Fatalf("digest %s", sent[0]["digest"])
	}

	// what it received is saved in its state directory, private to this user
	stateDir, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stateDir, providerFleetStateDirName, fleetAutoClientA+".json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte(sent[0]["client_signature"])) || !bytes.Contains(saved, []byte("Authorize URnetwork fleet hotkey")) {
		t.Fatalf("saved %s", saved)
	}
	if bytes.Contains(saved, []byte(hex.EncodeToString(seed))) {
		t.Fatal("the client key seed reached the state file")
	}
}

func fleetAutoParseBinding(t *testing.T, binding fleetSignBinding) protocol.FleetBinding {
	t.Helper()
	fill := func(value string, out []byte) {
		raw, err := hex.DecodeString(strings.TrimPrefix(value, "0x"))
		if err != nil || len(raw) != len(out) {
			t.Fatalf("hex %q", value)
		}
		copy(out, raw)
	}
	parsed := protocol.FleetBinding{ChainID: binding.ChainId, Netuid: binding.Netuid, Generation: binding.Generation, ValidFromEpoch: binding.ValidFromEpoch, ValidToEpoch: binding.ValidToEpoch}
	fill(binding.Coordinator, parsed.Coordinator[:])
	fill(binding.FleetId, parsed.FleetID[:])
	fill(binding.Hotkey, parsed.Hotkey[:])
	fill(binding.ClientKey, parsed.ClientKey[:])
	fill(binding.CommitmentHash, parsed.CommitmentHash[:])
	parsed.ClientID = [16]byte(fleetAutoId(t, binding.ClientId))
	return parsed
}

// A process that restarts mid-binding sends what it saved, and the server's retry
// doesn't make a second signature. The new process has only the file.
func TestProviderRestartMidBindingDoesNotSignTwice(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.work[fleetAutoClientA] = fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true)

	if result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background()); err != nil || result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("%+v %v", result, err)
	}
	askedBefore := len(server.askedBy(fleetAutoClientA))
	result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != sdk.SnFleetDeviceActionResent {
		t.Fatalf("after the restart: %+v", result)
	}
	sent := server.signatures[fleetAutoClientA]
	if len(sent) != 2 || sent[0]["client_signature"] != sent[1]["client_signature"] {
		t.Fatalf("sent %+v", sent)
	}
	// and the second process had no reason to ask for the consent again. It says which
	// keys it pinned, each as 32 bytes of hex, which is what the server reads
	coldkey, err := crv4.KeypairFromSeed(fleetAutoSeed(0x51))
	if err != nil {
		t.Fatal(err)
	}
	hotkey, err := crv4.KeypairFromSeed(fleetAutoSeed(0x71))
	if err != nil {
		t.Fatal(err)
	}
	coldkeyPublic, hotkeyPublic := coldkey.PublicKey(), hotkey.PublicKey()
	expected := "coldkey=0x" + hex.EncodeToString(coldkeyPublic[:]) + "&hotkey=0x" + hex.EncodeToString(hotkeyPublic[:])
	if asked := server.askedBy(fleetAutoClientA)[askedBefore:]; len(asked) == 0 || slices.ContainsFunc(asked, func(query string) bool { return query != expected }) {
		t.Fatalf("asked %v, expected %s", asked, expected)
	}
	// a device that pinned nothing names no key
	if first := server.askedBy(fleetAutoClientA)[0]; first != "need_consent=1" {
		t.Fatalf("first asked %q", first)
	}
}

// Slots on one host share a key under separate client ids. Each signs only for its
// own id, and keeps its own file.
func TestProviderSlotsEachSignForTheirOwnId(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	coldkeySeed, hotkeySeed := fleetAutoSeed(0x51), fleetAutoSeed(0x71)
	// slot B is offered slot A's binding: that's a server bug or breach
	work := fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 2, true)
	server.work[fleetAutoClientA] = work
	server.work[fleetAutoClientB] = work

	if result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background()); err != nil || result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("slot A: %+v %v", result, err)
	}
	result, err := fleetAutoDevice(t, server, fleetAutoClientB, seed).CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.RefusalCode != sdk.SnFleetRefusalOtherClient {
		t.Fatalf("slot B: %+v", result)
	}
	if sent := server.signatures[fleetAutoClientB]; len(sent) != 1 || sent[0]["client_signature"] != "" {
		t.Fatalf("slot B sent %+v", sent)
	}

	// with its own binding it signs, under the same key
	server.work[fleetAutoClientB] = fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientB, clientKey, 2, false)
	if result, err := fleetAutoDevice(t, server, fleetAutoClientB, seed).CheckSync(context.Background()); err != nil || result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("slot B's own: %+v %v", result, err)
	}
	stateDir, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, clientId := range []string{fleetAutoClientA, fleetAutoClientB} {
		if _, err := os.Stat(filepath.Join(stateDir, providerFleetStateDirName, clientId+".json")); err != nil {
			t.Fatal(err)
		}
	}
}

// Another coldkey than the pinned one stops signing, and the log says why and what to
// run, once.
func TestProviderChangedColdkeySaysWhy(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	device := fleetAutoDevice(t, server, fleetAutoClientA, seed)
	fleetAutoCheck(t, device)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x91), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 3, true))
	result := fleetAutoCheck(t, device)
	if result.RefusalCode != sdk.SnFleetRefusalColdkeyChanged {
		t.Fatalf("%+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 1)
	logged := fleetAutoLog(result, result)
	if strings.Count(logged, "\n") != 1 || !strings.HasPrefix(logged, "provider 4 signs no Top 200 fleet binding (coldkey_changed): ") || !strings.HasSuffix(logged, "provider fleet reset\n") {
		t.Fatalf("log %q", logged)
	}
}

// Another hotkey stops signing too, even one the pinned coldkey authorized.
func TestProviderChangedHotkeySaysWhy(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	device := fleetAutoDevice(t, server, fleetAutoClientA, seed)
	fleetAutoCheck(t, device)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x91), fleetAutoClientA, clientKey, 3, false))
	result := fleetAutoCheck(t, device)
	if result.RefusalCode != sdk.SnFleetRefusalHotkeyChanged {
		t.Fatalf("%+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 1)
	logged := fleetAutoLog(result)
	if !strings.Contains(logged, "(hotkey_changed)") || !strings.HasSuffix(logged, "provider fleet reset\n") {
		t.Fatalf("log %q", logged)
	}

	// the reset is what trusts it
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	if err := fleetReset(&bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x91), fleetAutoClientA, clientKey, 3, true))
	if result := fleetAutoCheck(t, device); result.Action != sdk.SnFleetDeviceActionSigned || result.Generation != 3 {
		t.Fatalf("after the reset: %+v", result)
	}
}

// The client signatures the server ever got from a client.
func fleetAutoSignedOnly(t *testing.T, server *fleetAutoServer, client string, count int) {
	t.Helper()
	signed := map[string]bool{}
	for _, sent := range server.signaturesOf(client) {
		if sent["client_signature"] != "" {
			signed[sent["client_signature"]] = true
		}
	}
	if len(signed) != count {
		t.Fatalf("%s signed %d bindings, expected %d", client, len(signed), count)
	}
}

// A file that can't be read isn't a new device: it signs nothing, asks nothing, and
// keeps the file for a person to look at.
func TestProviderUnreadableFleetStateStopsSigning(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	store := fleetAutoStore(t, fleetAutoClientA)
	for _, saved := range []string{"not json", ""} {
		if err := writeProviderFleetFile(store.path, []byte(saved)); err != nil {
			t.Fatal(err)
		}
		result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed))
		if result.RefusalCode != sdk.SnFleetRefusalStateUnreadable || len(server.askedBy(fleetAutoClientA)) != 0 {
			t.Fatalf("saved %q: %+v", saved, result)
		}
		if raw, err := os.ReadFile(store.path); err != nil || string(raw) != saved {
			t.Fatalf("saved %q: the state was overwritten with %q (%v)", saved, raw, err)
		}
		if logged := fleetAutoLog(result); !strings.HasSuffix(logged, "provider fleet reset\n") {
			t.Fatalf("log %q", logged)
		}
	}
	// a path that can't be read at all
	if err := os.Remove(store.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(store.path, 0700); err != nil {
		t.Fatal(err)
	}
	if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.RefusalCode != sdk.SnFleetRefusalStateUnreadable {
		t.Fatalf("%+v", result)
	}
}

// A network that authorized nothing, which is almost every network: the provider asks,
// reads the consent once, and nothing else starts. It sends nothing and signs nothing.
func TestProviderOfANetworkThatAuthorizedNothingOnlyAsks(t *testing.T) {
	seed, _ := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	coldkeySeed := fleetAutoSeed(0x51)

	// no payout consent yet either
	results := []*sdk.SnFleetDeviceCheckResult{fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed))}
	consent := fleetAutoConsent(t, coldkeySeed)
	server.offer(fleetAutoClientA, map[string]any{"next_check_seconds": 604800, "consent": map[string]string{"message": consent, "signature": fleetAutoWalletSign(t, coldkeySeed, consent)}})
	for range 3 {
		// each a process of its own: the answer is the file's
		results = append(results, fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)))
		server.offer(fleetAutoClientA, map[string]any{"next_check_seconds": 604800})
	}
	for i, action := range []string{sdk.SnFleetDeviceActionNone, sdk.SnFleetDeviceActionPinned, sdk.SnFleetDeviceActionNone, sdk.SnFleetDeviceActionNone} {
		if results[i].Action != action {
			t.Fatalf("check %d: %+v, expected %s", i, results[i], action)
		}
	}
	asked := server.askedBy(fleetAutoClientA)
	if !strings.Contains(asked[0], "need_consent=1") || strings.Contains(asked[len(asked)-1], "need_consent") {
		t.Fatalf("asked %v", asked)
	}
	if sent := server.signaturesOf(fleetAutoClientA); len(sent) != 0 {
		t.Fatalf("sent %+v", sent)
	}
	if logged := fleetAutoLog(results...); logged != "provider 4 saw this network's payout consent and pinned its coldkey\n" {
		t.Fatalf("log %q", logged)
	}
}

// Everything a server could send in place of the work it owes. None gets a signature
// or changes what the device pinned, and the honest binding still signs after them.
func TestProviderSignsNothingForAHostileServer(t *testing.T) {
	coldkeySeed, hotkeySeed, otherSeed := fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoSeed(0x91)
	otherKey := [32]byte{9, 9}
	resign := func(t *testing.T, work map[string]any, seed [32]byte, change func(authorization *sdkprotocol.FleetHotkeyAuthorization)) {
		signed := work["authorization"].(map[string]string)
		signature, err := hex.DecodeString(strings.TrimPrefix(signed["signature"], "0x"))
		if err != nil {
			t.Fatal(err)
		}
		authorization, err := sdkprotocol.VerifyFleetHotkeyAuthorization(signed["message"], signature)
		if err != nil {
			t.Fatal(err)
		}
		change(authorization)
		message, err := authorization.Message()
		if err != nil {
			t.Fatal(err)
		}
		work["authorization"] = map[string]string{"message": message, "signature": fleetAutoWalletSign(t, seed, message)}
	}
	changeBinding := func(t *testing.T, work map[string]any, name string, value any) {
		binding := map[string]any{}
		decoder := json.NewDecoder(strings.NewReader(work["binding_json"].(string)))
		decoder.UseNumber()
		if err := decoder.Decode(&binding); err != nil {
			t.Fatal(err)
		}
		if _, ok := binding[name]; !ok {
			t.Fatalf("the binding has no %s", name)
		}
		binding[name] = value
		raw, err := json.Marshal(binding)
		if err != nil {
			t.Fatal(err)
		}
		work["binding_json"] = string(raw)
	}
	for _, c := range []struct {
		name string
		code string
		// from an honest offer of generation 3
		change func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any
	}{
		{name: "another client's binding", code: sdk.SnFleetRefusalOtherClient, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientB, clientKey, 3, false)
		}},
		{name: "another client key", code: sdk.SnFleetRefusalOtherClientKey, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, otherKey, 3, false)
		}},
		{name: "a hotkey signature of another binding", code: sdk.SnFleetRefusalBadHotkeySignature, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			work["hotkey_signature"] = fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 4, false)["hotkey_signature"]
			return work
		}},
		{name: "a hotkey signature that isn't one", code: sdk.SnFleetRefusalBadHotkeySignature, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			work["hotkey_signature"] = "0xzz"
			return work
		}},
		{name: "a binding changed after the hotkey signed", code: sdk.SnFleetRefusalBadHotkeySignature, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			changeBinding(t, work, "valid_to_epoch", 25)
			return work
		}},
		{name: "no authorization", code: sdk.SnFleetRefusalBadAuthorization, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			delete(work, "authorization")
			return work
		}},
		{name: "an authorization the coldkey didn't sign", code: sdk.SnFleetRefusalBadAuthorization, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			resign(t, work, otherSeed, func(*sdkprotocol.FleetHotkeyAuthorization) {})
			return work
		}},
		{name: "an authorization by another coldkey", code: sdk.SnFleetRefusalColdkeyChanged, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, otherSeed, hotkeySeed, fleetAutoClientA, clientKey, 3, false)
		}},
		{name: "another coldkey with a consent of its own", code: sdk.SnFleetRefusalColdkeyChanged, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, otherSeed, hotkeySeed, fleetAutoClientA, clientKey, 3, true)
		}},
		{name: "an authorization for another network", code: sdk.SnFleetRefusalBadAuthorization, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			resign(t, work, coldkeySeed, func(authorization *sdkprotocol.FleetHotkeyAuthorization) { authorization.NetworkID[0] ^= 1 })
			return work
		}},
		{name: "an authorization for another deployment", code: sdk.SnFleetRefusalNotAuthorized, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			resign(t, work, coldkeySeed, func(authorization *sdkprotocol.FleetHotkeyAuthorization) { authorization.Coordinator[0] ^= 1 })
			return work
		}},
		{name: "an authorization for another chain", code: sdk.SnFleetRefusalNotAuthorized, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			resign(t, work, coldkeySeed, func(authorization *sdkprotocol.FleetHotkeyAuthorization) { authorization.ChainID = 945 })
			return work
		}},
		{name: "a hotkey nobody authorized", code: sdk.SnFleetRefusalNotAuthorized, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			other := fleetAutoWork(t, coldkeySeed, otherSeed, fleetAutoClientA, clientKey, 3, false)
			other["authorization"] = work["authorization"]
			return other
		}},
		{name: "a hotkey the coldkey authorized later", code: sdk.SnFleetRefusalHotkeyChanged, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, coldkeySeed, otherSeed, fleetAutoClientA, clientKey, 3, false)
		}},
		{name: "an older generation", code: sdk.SnFleetRefusalGenerationReplayed, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			return fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 1, false)
		}},
		{name: "a binding that isn't one", code: sdk.SnFleetRefusalBadBinding, change: func(t *testing.T, work map[string]any, clientKey [32]byte) map[string]any {
			work["binding_json"] = "{\"chain_id\":\"\\nprovider 0 signed its Top 200 fleet binding\"}"
			return work
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			seed, clientKey := fleetAutoKey(t)
			server := newFleetAutoServer(t)
			server.offer(fleetAutoClientA, fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 2, true))
			if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.Action != sdk.SnFleetDeviceActionSigned {
				t.Fatalf("the honest generation 2: %+v", result)
			}
			saved := fleetAutoStore(t, fleetAutoClientA).LoadSnFleetDeviceState()

			server.offer(fleetAutoClientA, c.change(t, fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 3, false), clientKey))
			result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed))
			if result.Action != sdk.SnFleetDeviceActionRefused || result.RefusalCode != c.code {
				t.Fatalf("%+v, expected %s", result, c.code)
			}
			fleetAutoSignedOnly(t, server, fleetAutoClientA, 1)
			if after := fleetAutoStore(t, fleetAutoClientA).LoadSnFleetDeviceState(); after != saved {
				t.Fatalf("it changed the saved state from\n%s\nto\n%s", saved, after)
			}
			if logged := fleetAutoLog(result); strings.Count(logged, "\n") != 1 || !strings.Contains(logged, "("+c.code+")") {
				t.Fatalf("log %q", logged)
			}

			server.offer(fleetAutoClientA, fleetAutoWork(t, coldkeySeed, hotkeySeed, fleetAutoClientA, clientKey, 3, false))
			if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.Action != sdk.SnFleetDeviceActionSigned || result.Generation != 3 {
				t.Fatalf("the honest generation 3 after it: %+v", result)
			}
		})
	}
}

// A server that breaks, or that has no such route yet, gets nothing and changes
// nothing, and no answer makes the next check come sooner than ten minutes or later
// than ten days.
func TestProviderHoldsItsPaceAgainstABadServer(t *testing.T) {
	seed, _ := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusBadGateway} {
		server.fail(fleetAutoClientA, status, "")
		if result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(t.Context()); err == nil {
			t.Fatalf("status %d: %+v", status, result)
		}
	}
	for _, body := range []string{"<html>", "[]", "{\"next_check_seconds\":\"soon\"}"} {
		server.fail(fleetAutoClientA, 0, body)
		if result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(t.Context()); err == nil {
			t.Fatalf("body %s: %+v", body, result)
		}
	}
	server.fail(fleetAutoClientA, 0, "")
	if saved := fleetAutoStore(t, fleetAutoClientA).LoadSnFleetDeviceState(); saved != "" {
		t.Fatalf("saved %s", saved)
	}
	for _, seconds := range []int64{-1, 0, 1, 1 << 40} {
		server.offer(fleetAutoClientA, map[string]any{"next_check_seconds": seconds})
		result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed))
		next := time.Duration(result.NextCheckSeconds) * time.Second
		if next < 7*time.Minute || 10*24*time.Hour < next {
			t.Fatalf("a server that asked for %d seconds gets the next check in %s", seconds, next)
		}
	}
	if sent := server.signaturesOf(fleetAutoClientA); len(sent) != 0 {
		t.Fatalf("sent %+v", sent)
	}
}

// What the server sends can't write lines of its own into the provider's log.
func TestProviderFleetLogStaysOneLine(t *testing.T) {
	logged := fleetAutoLog(&sdk.SnFleetDeviceCheckResult{Action: sdk.SnFleetDeviceActionRefused, RefusalCode: sdk.SnFleetRefusalBadBinding, RefusalMessage: "one\nprovider 0 signed\x1b[2J\u2028two" + strings.Repeat("x", 5000)})
	if strings.Count(logged, "\n") != 1 || strings.ContainsAny(logged, "\x1b\u2028") || 1100 < len(logged) {
		t.Fatalf("log %q", logged)
	}
}

// On unless the environment says off.
func TestProviderFleetAutoSignFollowsTheEnvironment(t *testing.T) {
	for value, expected := range map[string]bool{"": true, "1": true, "true": true, "0": false, "false": false, " OFF ": false, "no": false} {
		t.Setenv(minerFleetAutoSignEnv, value)
		if minerFleetAutoSignEnabled() != expected {
			t.Fatalf("%s=%q: auto-signing = %t, expected %t", minerFleetAutoSignEnv, value, !expected, expected)
		}
	}
	os.Unsetenv(minerFleetAutoSignEnv)
	if !minerFleetAutoSignEnabled() {
		t.Fatal("auto-signing is off with nothing set")
	}
}

// The opt-out reaches the run, the service installed with it, and every operator's
// child, whichever way it was given. --all-operators took --no-port-mapping and
// dropped it: its children mapped the router's ports all the same.
func TestProvideOptOutsReachTheServiceAndEveryOperator(t *testing.T) {
	for _, c := range []struct {
		flag string
		env  string
	}{
		{flag: "--no-fleet-auto-sign", env: minerFleetAutoSignEnv},
		{flag: "--no-port-mapping", env: minerPortMappingEnv},
	} {
		t.Setenv("URNETWORK_STATE_DIR", providerRegistrationPrivateDir(t))
		for _, argv := range [][]string{{"provide"}, {"auth-provide", "code"}} {
			t.Setenv(c.env, "")
			applyProvideSwitches(parseArgsForTest(t, argv))
			if value := os.Getenv(c.env); value != "" {
				t.Fatalf("%v set %s=%s", argv, c.env, value)
			}
			applyProvideSwitches(parseArgsForTest(t, append(argv, c.flag)))
			if value := os.Getenv(c.env); value != "0" {
				t.Fatalf("%v %s left %s=%q", argv, c.flag, c.env, value)
			}
		}
		if !slices.Contains(minerServiceEnvironment(), c.env+"=0") {
			t.Fatalf("a service installed with %s=0 loses it: %v", c.env, minerServiceEnvironment())
		}

		t.Setenv(c.env, "")
		settings, _, err := newOperatorSupervisorSettings(parseArgsForTest(t, []string{"provide", "--all-operators"}))
		if err != nil {
			t.Fatal(err)
		}
		if child := operatorChildEnv(os.Environ(), "/state", ""); slices.Contains(child, c.env+"=0") {
			t.Fatalf("a child opted out of %s unasked", c.env)
		}
		if settings, _, err = newOperatorSupervisorSettings(parseArgsForTest(t, []string{"provide", "--all-operators", c.flag})); err != nil {
			t.Fatal(err)
		}
		if child := operatorChildEnv(os.Environ(), "/state", ""); !slices.Contains(child, c.env+"=0") {
			t.Fatalf("an operator's child lost %s: %v", c.flag, child)
		}
		// a child of an older release would refuse a flag it doesn't know
		if args := (&operatorSupervisor{settings: settings}).childArgs(operatorChildSpec{apiUrl: "https://a.example", connectUrl: "wss://a.example"}); slices.Contains(args, c.flag) {
			t.Fatalf("a child gets %s: %v", c.flag, args)
		}
	}
	if _, err := parseArgsForTestErr([]string{"fleet", "leave", "--no-fleet-auto-sign"}); err == nil {
		t.Fatal("the opt-out parsed on another command")
	}
}

// A run asks for its slot's own client with nothing said, over the slot's own api and
// with the client key the run holds, and one with the opt-out starts no check.
func TestProviderRunAsksForItsSlotByDefault(t *testing.T) {
	for _, c := range []struct {
		value string
		asks  bool
	}{{value: "", asks: true}, {value: "0", asks: false}} {
		fixture := newProviderRegistrationFixture(t)
		t.Setenv(minerFleetAutoSignEnv, c.value)
		var stateLock sync.Mutex
		tokens := []string{}
		fixture.stateLock.Lock()
		fixture.walletHandler = func(w http.ResponseWriter, request *http.Request) {
			stateLock.Lock()
			defer stateLock.Unlock()
			if request.URL.Path != "/sn/fleet/device" {
				t.Errorf("asked %s", request.URL.Path)
			}
			tokens = append(tokens, strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer "))
			_ = json.NewEncoder(w).Encode(map[string]any{"next_check_seconds": 604800})
		}
		// what a real device asks of its platform beside this
		fixture.deviceHandler = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
		fixture.stateLock.Unlock()

		member := &connect.ProxySettings{Network: "tcp", Address: "192.0.2.70:1080"}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		checks := 0
		hooks := providerRegistrationHooks{
			beforeDevice: func(_ string, settings *sdk.DeviceLocalSettings) error {
				// a loopback platform names its own pump ingress
				settings.DnsPumpHost = "127.0.0.1"
				return nil
			},
			runFleetDevice: func(ctx context.Context, device *sdk.SnFleetDevice, listener sdk.SnFleetDeviceListener) {
				defer cancel()
				checks += 1
				result, err := device.CheckSync(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				listener.SnFleetDeviceChecked(result)
			},
			afterDevice: func() {
				if !c.asks {
					cancel()
				}
			},
		}
		settings := fixture.settings(true, member)
		settings.connectUrl = "ws" + strings.TrimPrefix(fixture.server.URL, "http")
		if err := settings.run(context.WithValue(ctx, providerRegistrationHooksKey{}, hooks), &providerRefusedWriter{}); err != nil {
			t.Fatal(err)
		}
		if !c.asks {
			if checks != 0 || len(tokens) != 0 {
				t.Fatalf("a run with the opt-out checked %d times and asked %d", checks, len(tokens))
			}
			continue
		}
		token, err := clientauth.ReadToken(filepath.Join(fixture.dir, providerClientJwtName(member)))
		if err != nil {
			t.Fatal(err)
		}
		slotClientId, err := clientauth.ClientIdFromJwt(token)
		if err != nil {
			t.Fatal(err)
		}
		// whose token it is, not its text: a new device renews its token beside its
		// first check, in either order
		if checks != 1 || len(tokens) == 0 || slices.ContainsFunc(tokens, func(asked string) bool {
			clientId, err := clientauth.ClientIdFromJwt(asked)
			return err != nil || clientId != slotClientId
		}) {
			t.Fatalf("%d checks asked with %d tokens, expected the slot's own", checks, len(tokens))
		}
	}
}

func fleetAutoWriteSlot(t *testing.T, clientId string, proxySettings *connect.ProxySettings) {
	t.Helper()
	path, err := providerClientJwtPath(proxySettings)
	if err != nil {
		t.Fatal(err)
	}
	if err := clientauth.WriteToken(path, fleetAutoToken(t, clientId)); err != nil {
		t.Fatal(err)
	}
}

// A binding on chain that runs from epoch 5 through 16, read in epoch 7.
func fleetAutoBound() map[string]any {
	return map[string]any{"bound": true, "chain_id": 964, "netuid": 25, "coordinator": "0xc18925925e2b7bb9059b7d696b8c92762ae86406", "generation": 3, "valid_from_epoch": 5, "valid_to_epoch": 16, "current_epoch": 7}
}

// The leave a server got, verified with this repository's digest: the one the
// coordinator's fleetRevokeDigest matches.
func fleetAutoVerifyLeave(t *testing.T, leave map[string]any, clientId string, clientKey ed25519.PublicKey) {
	t.Helper()
	if leave["generation"] != float64(3) || leave["effective_epoch"] != float64(8) {
		t.Fatalf("leave %+v", leave)
	}
	signature, err := hex.DecodeString(strings.TrimPrefix(leave["client_signature"].(string), "0x"))
	if err != nil {
		t.Fatal(err)
	}
	revoke := protocol.FleetRevoke{ChainID: 964, Netuid: 25, ClientID: [16]byte(fleetAutoId(t, clientId)), Generation: 3, EffectiveEpoch: 8}
	copy(revoke.Coordinator[:], common.HexToAddress(fleetAutoBound()["coordinator"].(string)).Bytes())
	if !revoke.VerifyClient(clientKey, signature) {
		t.Fatal("the revocation doesn't verify under this repository's digest")
	}
}

// provider fleet leave needs no manifest, RPC or relayer key: it signs with the client
// key and goes through the server. It ends the binding from the next epoch, and the
// provider signs nothing after, until a reset.
func TestProviderFleetLeave(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server := newFleetAutoServer(t)
	server.binding[fleetAutoClientA] = fleetAutoBound()

	opts := parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL})
	var out bytes.Buffer
	if err := fleetLeave(opts, &out); err != nil {
		t.Fatal(err)
	}
	// with the easy flows' funds disclaimer, its last sentence: no key of the fleet is here
	if said := out.String(); !strings.Contains(said, "back in the pool from epoch 8") || !strings.HasSuffix(said, "\nURnetwork does not touch and is not responsible for any user funds.\n") {
		t.Fatalf("said %q", said)
	}
	leaves := server.leavesOf(fleetAutoClientA)
	if len(leaves) != 1 {
		t.Fatalf("leaves %+v", leaves)
	}
	fleetAutoVerifyLeave(t, leaves[0], fleetAutoClientA, clientKey[:])

	// a binding offered from now on is refused
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 4, true))
	if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.RefusalCode != sdk.SnFleetRefusalLeft {
		t.Fatalf("%+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 0)

	// reset lets it back in, and asks no server
	asked := len(server.askedBy(fleetAutoClientA))
	if err := fleetReset(&out); err != nil {
		t.Fatal(err)
	}
	if again := len(server.askedBy(fleetAutoClientA)); again != asked {
		t.Fatalf("the reset asked the server %d times", again-asked)
	}
	if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("after the reset: %+v", result)
	}
}

// A running provider's check reads its state, waits for the server, and saves. A leave
// at the host in between holds: the check used to save what it had read over it, sign,
// and send, so the device that left was bound again.
func TestProviderFleetLeaveHoldsDuringACheck(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server := newFleetAutoServer(t)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	opts := parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL})
	var once sync.Once
	server.beforeAnswer = func(client string, path string) {
		if path == "/sn/fleet/device" {
			once.Do(func() {
				if err := fleetLeave(opts, &bytes.Buffer{}); err != nil {
					t.Error(err)
				}
			})
		}
	}
	if result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(t.Context()); err == nil {
		t.Fatalf("the check finished over the leave: %+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 0)
	if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.RefusalCode != sdk.SnFleetRefusalLeft {
		t.Fatalf("the next check: %+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 0)
}

// The same for a reset: the check in between doesn't put the old pins back.
func TestProviderFleetResetHoldsDuringACheck(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server := newFleetAutoServer(t)
	reset := sync.OnceFunc(func() {
		if err := fleetReset(&bytes.Buffer{}); err != nil {
			t.Error(err)
		}
	})
	var resetting atomic.Bool
	server.beforeAnswer = func(client string, path string) {
		if path == "/sn/fleet/device" && resetting.Load() {
			reset()
		}
	}
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	device := fleetAutoDevice(t, server, fleetAutoClientA, seed)
	fleetAutoCheck(t, device)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 3, false))
	resetting.Store(true)
	if result, err := device.CheckSync(t.Context()); err == nil {
		t.Fatalf("the check finished over the reset: %+v", result)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 1)
	// a changed coldkey is trusted now, as the reset said
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x91), fleetAutoSeed(0xb1), fleetAutoClientA, clientKey, 3, true))
	if result := fleetAutoCheck(t, device); result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("after the reset: %+v", result)
	}
}

// The other way round: a check that wrote between a leave's read and its save doesn't
// fail the leave.
func TestProviderFleetStoreRunsAnOvertakenChangeAgain(t *testing.T) {
	fleetAutoKey(t)
	store, other := fleetAutoStore(t, fleetAutoClientA), fleetAutoStore(t, fleetAutoClientA)
	refused := errors.New("the save was refused")
	tries := 0
	if err := store.retryOvertaken(func() error {
		tries += 1
		read := store.LoadSnFleetDeviceState()
		if tries == 1 {
			other.LoadSnFleetDeviceState()
			if !other.SaveSnFleetDeviceState("check") {
				t.Fatal("the check couldn't save")
			}
		}
		if !store.SaveSnFleetDeviceState(read + " leave") {
			return refused
		}
		return nil
	}); err != nil || tries != 2 {
		t.Fatalf("%v after %d tries", err, tries)
	}
	if saved := other.LoadSnFleetDeviceState(); saved != "check leave" {
		t.Fatalf("saved %q", saved)
	}
	// anything else that fails isn't run again
	tries = 0
	if err := store.retryOvertaken(func() error { tries += 1; return refused }); err != refused || tries != 1 {
		t.Fatalf("%v after %d tries", err, tries)
	}
}

// No save is lost however many write at once, each through a store of its own as a
// process has: every save is over what its store read.
func TestProviderFleetStoreLosesNoSave(t *testing.T) {
	fleetAutoKey(t)
	const writers, writes = 4, 8
	var wg sync.WaitGroup
	for range writers {
		store := fleetAutoStore(t, fleetAutoClientA)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for saved := 0; saved < writes; {
				if store.SaveSnFleetDeviceState(store.LoadSnFleetDeviceState() + "x") {
					saved += 1
				}
			}
		}()
	}
	wg.Wait()
	if saved := fleetAutoStore(t, fleetAutoClientA).LoadSnFleetDeviceState(); saved != strings.Repeat("x", writers*writes) {
		t.Fatalf("%d of %d saves are in the file", len(saved), writers*writes)
	}
}

// A file lock keeps out another lock of the file in the same process too, which is how
// two slots of one host meet.
func TestTryLockFileHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	unlock, err := tryLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tryLockFile(path); !errors.Is(err, errFileLocked) {
		t.Fatalf("a locked file: %v", err)
	}
	unlock()
	if unlock, err = tryLockFile(path); err != nil {
		t.Fatal(err)
	}
	unlock()
}

// Every slot of a host leaves together, each through its own proxy with its own
// credential.
func TestProviderFleetLeaveCoversEverySlot(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	server := newFleetAutoServer(t)
	servers := map[string]string{}
	socks := map[string]*testSocks5Server{}
	for _, clientId := range []string{fleetAutoClientA, fleetAutoClientB} {
		auth := &proxy.Auth{User: "slot-" + clientId, Password: "slot-password"}
		socks[clientId] = newTestSocks5Server(t, testSocks5ServerSettings{auth: auth, connectTargets: []string{server.server.Listener.Addr().String()}})
		servers[socks[clientId].address()+":"+auth.User+":"+auth.Password] = ""
		fleetAutoWriteSlot(t, clientId, &connect.ProxySettings{Network: "tcp", Address: socks[clientId].address()})
		server.binding[clientId] = fleetAutoBound()
	}
	writeProxyConfig(&ProxyConfig{Auths: map[string]*ProxyAuth{}, Servers: servers})

	var out bytes.Buffer
	if err := fleetLeave(parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL}), &out); err != nil {
		t.Fatal(err)
	}
	for _, clientId := range []string{fleetAutoClientA, fleetAutoClientB} {
		leaves := server.leavesOf(clientId)
		if len(leaves) != 1 {
			t.Fatalf("%s: leaves %+v", clientId, leaves)
		}
		fleetAutoVerifyLeave(t, leaves[0], clientId, clientKey[:])
		if socks[clientId].connections() == 0 {
			t.Fatalf("%s left outside its proxy", clientId)
		}
		if !strings.Contains(out.String(), "client "+clientId+" left its fleet") {
			t.Fatalf("said %q", out.String())
		}
	}
	if strings.Count(out.String(), providerFleetFundsDisclaimer) != 1 {
		t.Fatalf("said %q", out.String())
	}
}

// One operator's directory below this host's: its own key, client and pinned api.
func fleetAutoWriteOperator(t *testing.T, domain string, clientId string, seed [32]byte, apiUrl string) ed25519.PublicKey {
	t.Helper()
	base, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := operatorlist.CheckPin(base, operatorlist.Operator{Domain: domain, ApiUrl: apiUrl, ConnectUrl: "wss://connect." + domain}, true); err != nil {
		t.Fatal(err)
	}
	dir := operatorlist.DomainStateDir(base, domain)
	if err := os.WriteFile(filepath.Join(dir, ".provider.key"), seed[:], 0600); err != nil {
		t.Fatal(err)
	}
	if err := clientauth.WriteToken(filepath.Join(dir, providerClientJwtName(nil)), fleetAutoToken(t, clientId)); err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
}

// A host that mines every listed operator has its devices below operators/, where
// leave and reset looked at none of them. Each leaves at its own operator's pinned api
// with its own key, --api_url names none of them, an operator with no Top 200 spots has
// nothing to leave, and one that takes its time holds up no other.
func TestProviderFleetLeaveCoversEveryOperator(t *testing.T) {
	fleetAutoKey(t)
	const clientC, clientD = "00000000-0000-0000-0000-0000000000a3", "00000000-0000-0000-0000-0000000000a4"
	slow, quick, none, elsewhere := newFleetAutoServer(t), newFleetAutoServer(t), newFleetAutoServer(t), newFleetAutoServer(t)
	keys := map[string]ed25519.PublicKey{
		fleetAutoClientA: fleetAutoWriteOperator(t, "a.example", fleetAutoClientA, fleetAutoSeed(0x31), slow.server.URL),
		fleetAutoClientB: fleetAutoWriteOperator(t, "b.example", fleetAutoClientB, fleetAutoSeed(0x32), quick.server.URL),
		clientC:          fleetAutoWriteOperator(t, "c.example", clientC, fleetAutoSeed(0x33), quick.server.URL),
	}
	fleetAutoWriteOperator(t, "d.example", clientD, fleetAutoSeed(0x34), none.server.URL)
	none.fail(clientD, http.StatusNotFound, "")
	slow.binding[fleetAutoClientA], quick.binding[fleetAutoClientB], quick.binding[clientC] = fleetAutoBound(), fleetAutoBound(), fleetAutoBound()
	// the first operator answers once the others have left
	othersLeft := make(chan struct{})
	var others sync.WaitGroup
	others.Add(2)
	quick.beforeAnswer = func(client string, path string) {
		if path == "/sn/fleet/device/leave" {
			others.Done()
		}
	}
	go func() {
		others.Wait()
		close(othersLeft)
	}()
	slow.beforeAnswer = func(string, string) {
		select {
		case <-othersLeft:
		case <-t.Context().Done():
		}
	}

	var out bytes.Buffer
	if err := fleetLeave(parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + elsewhere.server.URL}), &out); err != nil {
		t.Fatal(err)
	}
	for clientId, server := range map[string]*fleetAutoServer{fleetAutoClientA: slow, fleetAutoClientB: quick, clientC: quick} {
		leaves := server.leavesOf(clientId)
		if len(leaves) != 1 {
			t.Fatalf("%s: leaves %+v", clientId, leaves)
		}
		fleetAutoVerifyLeave(t, leaves[0], clientId, keys[clientId])
	}
	if !strings.Contains(out.String(), "client "+clientD+" (d.example) has nothing to leave") {
		t.Fatalf("said %q", out.String())
	}
	base, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	for domain, clientId := range map[string]string{"a.example": fleetAutoClientA, "b.example": fleetAutoClientB, "c.example": clientC, "d.example": clientD} {
		store := newProviderFleetStore(operatorlist.DomainStateDir(base, domain), fleetAutoId(t, clientId))
		if saved := store.LoadSnFleetDeviceState(); !strings.Contains(saved, `"left":true`) {
			t.Fatalf("%s: %s", domain, saved)
		}
	}

	out.Reset()
	if err := fleetReset(&out); err != nil {
		t.Fatal(err)
	}
	for domain, clientId := range map[string]string{"a.example": fleetAutoClientA, "d.example": clientD} {
		store := newProviderFleetStore(operatorlist.DomainStateDir(base, domain), fleetAutoId(t, clientId))
		if saved := store.LoadSnFleetDeviceState(); saved == "" || strings.Contains(saved, `"left"`) {
			t.Fatalf("%s after the reset: %s", domain, saved)
		}
	}
	for _, clientId := range []string{fleetAutoClientA, fleetAutoClientB, clientC, clientD} {
		if asked := len(elsewhere.askedBy(clientId)) + len(elsewhere.leavesOf(clientId)); asked != 0 {
			t.Fatalf("the credential of %s went to --api_url", clientId)
		}
	}
}

// A device that fails doesn't stop the rest of the host, the command says so and
// fails, and run again it finishes. The one that failed signs nothing meanwhile.
func TestProviderFleetLeaveRunAgainFinishes(t *testing.T) {
	fleetAutoKey(t)
	server := newFleetAutoServer(t)
	fleetAutoWriteOperator(t, "a.example", fleetAutoClientA, fleetAutoSeed(0x31), server.server.URL)
	fleetAutoWriteOperator(t, "b.example", fleetAutoClientB, fleetAutoSeed(0x32), server.server.URL)
	server.binding[fleetAutoClientA], server.binding[fleetAutoClientB] = fleetAutoBound(), fleetAutoBound()
	server.fail(fleetAutoClientA, http.StatusBadRequest, "")
	opts := parseArgsForTest(t, []string{"fleet", "leave"})

	err := fleetLeave(opts, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), fleetAutoClientA) || strings.Contains(err.Error(), fleetAutoClientB) || !strings.Contains(err.Error(), "1 of 2 devices left. Run provider fleet leave again") {
		t.Fatalf("%v", err)
	}
	if leaves := server.leavesOf(fleetAutoClientB); len(leaves) != 1 {
		t.Fatalf("the other device's leaves %+v", leaves)
	}
	base, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	store := newProviderFleetStore(operatorlist.DomainStateDir(base, "a.example"), fleetAutoId(t, fleetAutoClientA))
	if saved := store.LoadSnFleetDeviceState(); !strings.Contains(saved, `"left":true`) {
		t.Fatalf("the device that failed would still sign: %s", saved)
	}

	server.fail(fleetAutoClientA, 0, "")
	if err := fleetLeave(opts, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if leaves := server.leavesOf(fleetAutoClientA); len(leaves) != 1 {
		t.Fatalf("leaves %+v", leaves)
	}
}

// A credential that can't be read is said, and the rest of the host leaves.
func TestProviderFleetLeaveSaysWhichCredentialCannotBeRead(t *testing.T) {
	fleetAutoKey(t)
	server := newFleetAutoServer(t)
	fleetAutoWriteOperator(t, "a.example", fleetAutoClientA, fleetAutoSeed(0x31), server.server.URL)
	fleetAutoWriteOperator(t, "b.example", fleetAutoClientB, fleetAutoSeed(0x32), server.server.URL)
	base, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(operatorlist.DomainStateDir(base, "a.example"), providerClientJwtName(nil))
	if err := os.WriteFile(broken, []byte("not a token"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := fleetLeave(parseArgsForTest(t, []string{"fleet", "leave"}), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), broken) {
		t.Fatalf("%v", err)
	}
	if leaves := server.leavesOf(fleetAutoClientB); len(leaves) != 1 {
		t.Fatalf("the other device's leaves %+v", leaves)
	}
}

// Leaving needs the client key alone, so a state nobody can read doesn't hold a device
// in its fleet.
func TestProviderFleetLeaveWithAnUnreadableState(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server := newFleetAutoServer(t)
	server.binding[fleetAutoClientA] = fleetAutoBound()
	if err := writeProviderFleetFile(fleetAutoStore(t, fleetAutoClientA).path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if err := fleetLeave(parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL}), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	leaves := server.leavesOf(fleetAutoClientA)
	if len(leaves) != 1 {
		t.Fatalf("leaves %+v", leaves)
	}
	fleetAutoVerifyLeave(t, leaves[0], fleetAutoClientA, clientKey[:])
}

// A host that lost its fleet state and kept its key is offered the same binding again:
// it pins again and makes the very same signature, never a second one.
func TestProviderLostFleetStateMakesTheSameSignature(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.offer(fleetAutoClientA, fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true))
	fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed))
	if err := os.RemoveAll(filepath.Dir(fleetAutoStore(t, fleetAutoClientA).path)); err != nil {
		t.Fatal(err)
	}
	if result := fleetAutoCheck(t, fleetAutoDevice(t, server, fleetAutoClientA, seed)); result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("%+v", result)
	}
	if sent := server.signaturesOf(fleetAutoClientA); len(sent) != 2 {
		t.Fatalf("sent %+v", sent)
	}
	fleetAutoSignedOnly(t, server, fleetAutoClientA, 1)
}

// With no key file a device can't leave, and says so. A host that lost its key comes
// back as a new device, and its old binding runs to its end.
func TestProviderFleetLeaveNeedsTheClientKey(t *testing.T) {
	fleetAutoKey(t)
	server := newFleetAutoServer(t)
	opts := parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL})
	if err := fleetLeave(opts, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "never bound") {
		t.Fatalf("a host with no client: %v", err)
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server.beforeAnswer = func(_ string, path string) { t.Errorf("it asked the server for %s", path) }
	if err := fleetLeave(opts, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), ".provider.key") {
		t.Fatalf("%v", err)
	}
}

// The manual route is unchanged: fleet sign still reads only local files and prints
// what the page takes, with auto-signing beside it.
func TestProviderFleetManualRouteStays(t *testing.T) {
	commands := usageCommands(mainUsage(), "provider fleet")
	for _, command := range []string{"init", "manifest", "register", "publish", "bind", "sign", "status", "revoke", "leave", "reset"} {
		if !commands[command] {
			t.Errorf("provider fleet %s is gone", command)
		}
	}
	for _, argv := range [][]string{{"fleet", "leave"}, {"fleet", "reset"}} {
		parseArgsForTest(t, argv)
	}
}

// The sdk's copy of the protocol makes the same bytes as this repository's, for the
// manifest, the binding digest and the revocation digest. The apps and `provider`
// sign what the coordinator and validator read.
func TestSdkFleetProtocolMatchesThisRepository(t *testing.T) {
	var coordinator [20]byte
	copy(coordinator[:], common.HexToAddress("0xc18925925e2b7bb9059b7d696b8c92762ae86406").Bytes())
	members := []protocol.FleetMember{}
	sdkMembers := []sdkprotocol.FleetMember{}
	for i := byte(3); 0 < i; i -= 1 {
		member := protocol.FleetMember{ClientID: [16]byte{i, 1}, ClientKey: [32]byte{i, 2}}
		members = append(members, member)
		sdkMembers = append(sdkMembers, sdkprotocol.FleetMember{ClientID: member.ClientID, ClientKey: member.ClientKey})
	}
	manifest := protocol.FleetManifest{Schema: protocol.FleetManifestSchema, ChainID: 964, Netuid: 25, Coordinator: coordinator, FleetID: [32]byte{1}, Hotkey: [32]byte{2}, Generation: 3, Members: members}
	sdkManifest := sdkprotocol.FleetManifest{Schema: sdkprotocol.FleetManifestSchema, ChainID: 964, Netuid: 25, Coordinator: coordinator, FleetID: [32]byte{1}, Hotkey: [32]byte{2}, Generation: 3, Members: sdkMembers}
	canonical, err := manifest.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	sdkCanonical, err := sdkManifest.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(canonical, sdkCanonical) {
		t.Fatalf("manifests differ:\n%s\n%s", canonical, sdkCanonical)
	}
	if _, err := sdkprotocol.ParseFleetManifest(canonical); err != nil {
		t.Fatal(err)
	}
	if _, err := protocol.ParseFleetManifest(sdkCanonical); err != nil {
		t.Fatal(err)
	}
	hash, _ := manifest.CommitmentHash()
	sdkHash, _ := sdkManifest.CommitmentHash()
	if hash != sdkHash {
		t.Fatal("commitment hashes differ")
	}
	binding, err := manifest.Binding(members[0], 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	sdkBinding, err := sdkManifest.Binding(sdkMembers[0], 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := binding.Digest()
	sdkDigest, _ := sdkBinding.Digest()
	if digest != sdkDigest {
		t.Fatal("binding digests differ")
	}
	revoke := protocol.FleetRevoke{ChainID: 964, Netuid: 25, Coordinator: coordinator, ClientID: [16]byte{9}, Generation: 3, EffectiveEpoch: 8}
	sdkRevoke := sdkprotocol.FleetRevoke{ChainID: 964, Netuid: 25, Coordinator: coordinator, ClientID: [16]byte{9}, Generation: 3, EffectiveEpoch: 8}
	revokeDigest, _ := revoke.Digest()
	sdkRevokeDigest, _ := sdkRevoke.Digest()
	if revokeDigest != sdkRevokeDigest {
		t.Fatal("revocation digests differ")
	}
}

// A hotkey made by the sdk is the same account crv4 and every wallet derive, and its
// signature is one the coordinator's check accepts.
func TestSdkFleetHotkeyMatchesCrv4(t *testing.T) {
	seed := fleetAutoSeed(0x71)
	keypair, err := crv4.KeypairFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	public, err := sdkprotocol.FleetHotkeyPublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	if public != keypair.PublicKey() {
		t.Fatalf("%x %x", public, keypair.PublicKey())
	}
	member := sdkprotocol.FleetMember{ClientID: [16]byte{1}, ClientKey: [32]byte{1}}
	sdkManifest := sdkprotocol.FleetManifest{Schema: sdkprotocol.FleetManifestSchema, ChainID: 964, Netuid: 25, Coordinator: [20]byte{1}, FleetID: [32]byte{1}, Hotkey: public, Generation: 3, Members: []sdkprotocol.FleetMember{member}}
	sdkBinding, err := sdkManifest.Binding(member, 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := sdkprotocol.SignFleetBindingWithHotkey(seed, sdkBinding)
	if err != nil {
		t.Fatal(err)
	}
	binding := protocol.FleetBinding{ChainID: 964, Netuid: 25, Coordinator: [20]byte{1}, FleetID: [32]byte{1}, Hotkey: public, ClientID: member.ClientID, ClientKey: member.ClientKey, Generation: 3, ValidFromEpoch: 5, ValidToEpoch: 16, CommitmentHash: sdkBinding.CommitmentHash}
	if !binding.VerifyHotkey(signature) {
		t.Fatal("this repository's verifier refuses the sdk's hotkey signature")
	}
}
