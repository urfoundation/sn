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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urfoundation/sn/clientauth"
	"github.com/urfoundation/sn/crv4"
	"github.com/urfoundation/sn/miner/onchain"
	"github.com/urfoundation/sn/protocol"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
	sdkprotocol "github.com/urnetwork/sdk/sn/protocol"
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
	asked      []string
	server     *httptest.Server
}

func newFleetAutoServer(t *testing.T) *fleetAutoServer {
	t.Helper()
	self := &fleetAutoServer{work: map[string]map[string]any{}, signatures: map[string][]map[string]string{}, leaves: map[string][]map[string]any{}, binding: map[string]map[string]any{}}
	self.server = httptest.NewServer(http.HandlerFunc(self.serve))
	t.Cleanup(self.server.Close)
	return self
}

func (self *fleetAutoServer) serve(w http.ResponseWriter, request *http.Request) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	token := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
	clientId, err := clientauth.ClientIdFromJwt(token)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	client := clientId.String()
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
	store, err := newProviderFleetStore(fleetAutoId(t, clientId))
	if err != nil {
		t.Fatal(err)
	}
	return sdk.NewSnFleetDeviceWithClientKey(ctx, api, fleetAutoId(t, clientId), seed, store)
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
	askedBefore := len(server.asked)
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
	// and the second process had no reason to ask for the consent again
	if asked := server.asked[askedBefore:]; len(asked) == 0 || strings.Contains(strings.Join(asked, " "), "need_consent") {
		t.Fatalf("asked %v", asked)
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

// The state of a pinned coldkey stops a changed one, and says why in the log.
func TestProviderChangedColdkeySaysWhy(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.work[fleetAutoClientA] = fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true)
	device := fleetAutoDevice(t, server, fleetAutoClientA, seed)
	if _, err := device.CheckSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	server.work[fleetAutoClientA] = fleetAutoWork(t, fleetAutoSeed(0x91), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 3, false)
	result, err := device.CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.RefusalCode != sdk.SnFleetRefusalColdkeyChanged {
		t.Fatalf("%+v", result)
	}
	var logged bytes.Buffer
	log := &providerFleetLog{provider: 0, out: &logged}
	log.SnFleetDeviceChecked(result)
	log.SnFleetDeviceChecked(result)
	if strings.Count(logged.String(), "\n") != 1 || !strings.Contains(logged.String(), "coldkey_changed") || !strings.Contains(logged.String(), "coldkey changed") && !strings.Contains(logged.String(), "pinned the coldkey") {
		t.Fatalf("log %q", logged.String())
	}
}

// A file that can't be read isn't a new device.
func TestProviderUnreadableFleetStateStopsSigning(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	server := newFleetAutoServer(t)
	server.work[fleetAutoClientA] = fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 2, true)
	store, err := newProviderFleetStore(fleetAutoId(t, fleetAutoClientA))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeProviderFleetFile(store.path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.RefusalCode != sdk.SnFleetRefusalStateUnreadable || len(server.signatures[fleetAutoClientA]) != 0 {
		t.Fatalf("%+v", result)
	}
	if store.LoadSnFleetDeviceState() != "not json" {
		t.Fatal("the state was overwritten")
	}
}

// --no-fleet-auto-sign reaches a run and its operator children, and a run that has it
// doesn't start the checks.
func TestProviderFleetAutoSignOptOut(t *testing.T) {
	for _, argv := range [][]string{
		{"provide", "--no-fleet-auto-sign"},
		{"provide", "--all-operators", "--no-fleet-auto-sign"},
		{"auth-provide", "code", "--no-fleet-auto-sign"},
	} {
		opts := parseArgsForTest(t, argv)
		if set, err := opts.Bool("--no-fleet-auto-sign"); err != nil || !set {
			t.Fatalf("%v: %v %v", argv, set, err)
		}
	}
	if _, err := parseArgsForTestErr([]string{"fleet", "leave", "--no-fleet-auto-sign"}); err == nil {
		t.Fatal("the opt-out parsed on another command")
	}
	opts := parseArgsForTest(t, []string{"provide"})
	if set, _ := opts.Bool("--no-fleet-auto-sign"); set {
		t.Fatal("auto-signing is on by default")
	}

	if !(providerRunSettings{}).fleetAutoSign(false) {
		t.Fatal("auto-signing is on by default")
	}
	if (providerRunSettings{noFleetAutoSign: true}).fleetAutoSign(false) {
		t.Fatal("the flag didn't stop it")
	}
	if (providerRunSettings{}).fleetAutoSign(true) {
		t.Fatal("a capture launch runs only what its profile names")
	}

	child := func(noFleetAutoSign bool) []string {
		supervisor := &operatorSupervisor{settings: operatorSupervisorSettings{noFleetAutoSign: noFleetAutoSign}}
		return supervisor.childArgs(operatorChildSpec{apiUrl: "https://a.example", connectUrl: "wss://a.example"})
	}
	if !strings.Contains(strings.Join(child(true), " "), "--no-fleet-auto-sign") {
		t.Fatal("a child of --all-operators lost the opt-out")
	}
	if strings.Contains(strings.Join(child(false), " "), "--no-fleet-auto-sign") {
		t.Fatal("a child opted out unasked")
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

// provider fleet leave needs no manifest, RPC or relayer key: it signs with the client
// key and goes through the server. It ends the binding from the next epoch, and the
// provider signs nothing after. A second device isn't touched.
func TestProviderFleetLeave(t *testing.T) {
	seed, clientKey := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, nil)
	server := newFleetAutoServer(t)
	coordinator := "0xc18925925e2b7bb9059b7d696b8c92762ae86406"
	server.binding[fleetAutoClientA] = map[string]any{"bound": true, "chain_id": 964, "netuid": 25, "coordinator": coordinator, "generation": 3, "valid_from_epoch": 5, "valid_to_epoch": 16, "current_epoch": 7}

	opts := parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL})
	var out bytes.Buffer
	if err := fleetLeave(opts, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "back in the pool from epoch 8") {
		t.Fatalf("said %q", out.String())
	}
	// the easy flows' funds disclaimer, its last sentence: no key of the fleet is here
	if !strings.HasSuffix(out.String(), "\nURnetwork does not touch and is not responsible for any user funds.\n") {
		t.Fatalf("said %q", out.String())
	}
	leaves := server.leaves[fleetAutoClientA]
	if len(leaves) != 1 || leaves[0]["generation"] != float64(3) || leaves[0]["effective_epoch"] != float64(8) {
		t.Fatalf("leaves %+v", leaves)
	}
	signature, err := hex.DecodeString(strings.TrimPrefix(leaves[0]["client_signature"].(string), "0x"))
	if err != nil {
		t.Fatal(err)
	}
	// this repository's digest: the one the coordinator's fleetRevokeDigest matches
	revoke := protocol.FleetRevoke{ChainID: 964, Netuid: 25, ClientID: [16]byte(fleetAutoId(t, fleetAutoClientA)), Generation: 3, EffectiveEpoch: 8}
	copy(revoke.Coordinator[:], common.HexToAddress(coordinator).Bytes())
	if !revoke.VerifyClient(ed25519.PublicKey(clientKey[:]), signature) {
		t.Fatal("the revocation doesn't verify under this repository's digest")
	}

	// a binding offered from now on is refused
	server.work[fleetAutoClientA] = fleetAutoWork(t, fleetAutoSeed(0x51), fleetAutoSeed(0x71), fleetAutoClientA, clientKey, 4, true)
	result, err := fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.RefusalCode != sdk.SnFleetRefusalLeft {
		t.Fatalf("%+v", result)
	}

	// reset lets it back in
	out.Reset()
	if err := fleetReset(&out); err != nil {
		t.Fatal(err)
	}
	result, err = fleetAutoDevice(t, server, fleetAutoClientA, seed).CheckSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != sdk.SnFleetDeviceActionSigned {
		t.Fatalf("after the reset: %+v", result)
	}
}

// Every slot of a host leaves together.
func TestProviderFleetLeaveCoversEverySlot(t *testing.T) {
	seed, _ := fleetAutoKey(t)
	if err := writeProviderClientKeySeed(seed); err != nil {
		t.Fatal(err)
	}
	stateDir, err := providerStateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeProxyConfig(&ProxyConfig{Auths: map[string]*ProxyAuth{}, Servers: map[string]string{"192.0.2.1:1080": "", "192.0.2.2:1080": ""}})
	proxies := readProxySettings()
	if len(proxies) != 2 {
		t.Fatalf("proxies %d", len(proxies))
	}
	fleetAutoWriteSlot(t, fleetAutoClientA, proxies[0])
	fleetAutoWriteSlot(t, fleetAutoClientB, proxies[1])
	slots, err := readProviderFleetSlots()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[connect.Id]bool{}
	for _, slot := range slots {
		if slot.proxySettings == nil {
			t.Fatal("a slot lost its proxy: its leave would go out the direct path")
		}
		seen[slot.clientId] = true
	}
	if len(slots) != 2 || !seen[fleetAutoId(t, fleetAutoClientA)] || !seen[fleetAutoId(t, fleetAutoClientB)] {
		t.Fatalf("slots %+v", slots)
	}
}

// With no key file a device can't leave, and says so. A host that lost its state
// comes back as a new device, and its old binding runs to its end.
func TestProviderFleetLeaveNeedsTheClientKey(t *testing.T) {
	fleetAutoKey(t)
	server := newFleetAutoServer(t)
	opts := parseArgsForTest(t, []string{"fleet", "leave", "--api_url=" + server.server.URL})
	err := fleetLeave(opts, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), ".provider.key") {
		t.Fatalf("%v", err)
	}
	if len(server.asked) != 0 {
		t.Fatal("it asked the server")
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
