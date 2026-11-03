// A provider's half of claiming a Top 200 spot from the network's app (apple
// BTEASY.md, "Headless miners"). The checks and the signing are the sdk's, the same
// code the apps run; this file gives it a place to save what it receives and a place
// to say why it stopped.
//
// A running provider asks the server, slowly and with jitter, whether its network
// chose it. Almost always the answer is no, and nothing else happens. When the
// answer is a binding under a hotkey its network's coldkey authorized, it checks it,
// signs with the client key it already holds, saves the result in its state
// directory and sends the signature. The operator runs no command, and the fleet's
// hotkey is never on this host. Operators who hold their own hotkey keep using
// `provider fleet sign` and `provider fleet bind`: the server sends a device work
// only for a coldkey-authorized hotkey, so theirs never sign anything by themselves.
//
// `provide --no-fleet-auto-sign` asks for nothing and signs nothing.

package miner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/docopt/docopt-go"

	"github.com/urfoundation/sn/clientauth"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// The directory under the provider state directory. Not a .provider name: the key's
// custody counts those as a retained identity.
const providerFleetStateDirName = "fleet-binding"

// providerFleetStore saves one client's state as one file, durably, before its
// signature leaves. Slots on one host share a client key under separate client ids,
// so each slot has its own file and signs for its own id.
type providerFleetStore struct {
	path string
}

func newProviderFleetStore(clientId connect.Id) (*providerFleetStore, error) {
	stateDir, err := providerStateDir()
	if err != nil {
		return nil, err
	}
	return &providerFleetStore{path: filepath.Join(stateDir, providerFleetStateDirName, clientId.String()+".json")}, nil
}

// A read that fails answers text that isn't a state, which stops signing. Answering
// "" would pin the next coldkey as if this were a new device.
func (self *providerFleetStore) LoadSnFleetDeviceState() string {
	raw, err := os.ReadFile(self.path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		return "unreadable"
	}
	if len(raw) == 0 {
		return "empty"
	}
	return string(raw)
}

func (self *providerFleetStore) SaveSnFleetDeviceState(stateJson string) bool {
	return writeProviderFleetFile(self.path, []byte(stateJson)) == nil
}

// One rename over a synced file, then a synced directory, so a crash leaves the old
// state or the new one and a saved state survives power loss.
func writeProviderFleetFile(path string, content []byte) (returnErr error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if returnErr != nil {
			_ = temporary.Close()
			_ = os.Remove(temporary.Name())
		}
	}()
	if err := temporary.Chmod(0600); err != nil {
		return err
	}
	if _, err := temporary.Write(content); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return err
	}
	syncProviderFleetDirectory(directory)
	return nil
}

// Best effort: some platforms can't sync a directory, and the rename still holds.
func syncProviderFleetDirectory(directory string) {
	if handle, err := os.Open(directory); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
}

// providerFleetLog says what auto-signing did, once per change, so a provider that
// was refused says why and doesn't repeat itself every check.
type providerFleetLog struct {
	provider uint64
	out      io.Writer

	stateLock sync.Mutex
	last      string
}

func (self *providerFleetLog) SnFleetDeviceChecked(result *sdk.SnFleetDeviceCheckResult) {
	line := ""
	switch result.Action {
	case sdk.SnFleetDeviceActionPinned:
		line = "saw this network's payout consent and pinned its coldkey"
	case sdk.SnFleetDeviceActionSigned:
		line = fmt.Sprintf("signed its Top 200 fleet binding, generation %d", result.Generation)
	case sdk.SnFleetDeviceActionResent:
		line = fmt.Sprintf("sent its saved Top 200 fleet binding again, generation %d", result.Generation)
	case sdk.SnFleetDeviceActionRefused:
		line = fmt.Sprintf("refused a Top 200 fleet binding (%s): %s", result.RefusalCode, result.RefusalMessage)
	default:
		return
	}
	if result.SendFailed {
		line += "; the server didn't take it, so it will try again"
	}
	self.stateLock.Lock()
	repeated := line == self.last
	self.last = line
	self.stateLock.Unlock()
	if !repeated {
		fmt.Fprintf(self.out, "provider %d %s\n", self.provider, line)
	}
}

// Whether this run asks for and signs bindings: unless its operator opted out. A
// reviewed capture launch runs only what its profile names.
func (self providerRunSettings) fleetAutoSign(captureLaunch bool) bool {
	return !self.noFleetAutoSign && !captureLaunch
}

// startProviderFleetAutoSign runs one slot's checks until the slot ends. Nothing
// here can stop providing: a store or server that fails only means no binding.
func startProviderFleetAutoSign(ctx context.Context, api *sdk.Api, clientId connect.Id, clientKeySeed []byte, provider uint64, out io.Writer) (stop func()) {
	store, err := newProviderFleetStore(clientId)
	if err != nil {
		fmt.Fprintf(out, "provider %d Top 200 auto-signing is off: %v\n", provider, err)
		return func() {}
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	device := sdk.NewSnFleetDeviceWithClientKey(runCtx, api, clientId, clientKeySeed, store)
	go func() {
		defer close(done)
		defer func() {
			if cause := recover(); cause != nil {
				fmt.Fprintf(out, "provider %d Top 200 auto-signing stopped: %v\n", provider, cause)
			}
		}()
		device.RunWithContext(runCtx, &providerFleetLog{provider: provider, out: out})
	}()
	return func() {
		cancel()
		<-done
	}
}

// One device of this host: a slot's client id and credential.
type providerFleetSlot struct {
	proxySettings *connect.ProxySettings
	token         string
	clientId      connect.Id
}

// The host's slots with a client identity: the direct one, or one per proxy. A slot
// that never registered has nothing to leave.
func readProviderFleetSlots() ([]*providerFleetSlot, error) {
	proxies := readProxySettings()
	if len(proxies) == 0 {
		proxies = []*connect.ProxySettings{nil}
	}
	slots := []*providerFleetSlot{}
	for _, proxySettings := range proxies {
		path, err := providerClientJwtPath(proxySettings)
		if err != nil {
			return nil, err
		}
		token, err := clientauth.ReadToken(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		clientId, err := clientauth.ClientIdFromJwt(token)
		if err != nil {
			return nil, err
		}
		slots = append(slots, &providerFleetSlot{proxySettings: proxySettings, token: token, clientId: clientId})
	}
	if len(slots) == 0 {
		return nil, errors.New("this device has no client identity: it was never bound")
	}
	return slots, nil
}

func readProviderFleetClientKey() ([]byte, error) {
	seed, err := readProviderClientKeySeed()
	if err != nil {
		return nil, err
	}
	if len(seed) == 0 {
		return nil, errors.New("this device has no client key (.provider.key), so it can't leave. A binding made under a lost key runs to its end")
	}
	return seed, nil
}

const providerFleetLeaveTimeout = 2 * time.Minute

// The last sentence of the easy flows' funds disclaimer (sdk sn_fleet_disclaimer.go):
// Leave signs with the client key, and the fleet's keys are never on this host.
const providerFleetFundsDisclaimer = "URnetwork does not touch and is not responsible for any user funds."

// fleetLeave implements `provider fleet leave`: every slot of this host signs a
// revocation with the client key and the relay sends it. No manifest, no RPC
// endpoint, no relayer key. Each slot is back in the pool from the next epoch.
func fleetLeave(opts docopt.Opts, stdout io.Writer) error {
	apiUrl, err := resolveApiUrl(opts)
	if err != nil {
		return err
	}
	seed, err := readProviderFleetClientKey()
	if err != nil {
		return err
	}
	slots, err := readProviderFleetSlots()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), providerFleetLeaveTimeout)
	defer cancel()
	failures := []error{}
	for _, slot := range slots {
		if err := fleetLeaveSlot(ctx, apiUrl, seed, slot, stdout); err != nil {
			failures = append(failures, fmt.Errorf("client %s: %w", slot.clientId, err))
		}
	}
	if len(failures) < len(slots) {
		fmt.Fprintln(stdout, providerFleetFundsDisclaimer)
	}
	return errors.Join(failures...)
}

func fleetLeaveSlot(ctx context.Context, apiUrl string, seed []byte, slot *providerFleetSlot, stdout io.Writer) error {
	store, err := newProviderFleetStore(slot.clientId)
	if err != nil {
		return err
	}
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.ProxySettings = slot.proxySettings
	strategy := connect.NewClientStrategy(ctx, strategySettings)
	defer strategy.Close()
	api := sdk.NewApi(ctx, strategy, apiUrl)
	defer func() { _ = api.CloseAndWait(context.Background()) }()
	api.SetByJwt(slot.token)
	outcome, err := sdk.NewSnFleetDeviceWithClientKey(ctx, api, slot.clientId, seed, store).LeaveSync(ctx)
	if err != nil {
		return err
	}
	if outcome.EffectiveEpoch == 0 {
		fmt.Fprintf(stdout, "client %s left its fleet. It had nothing on chain to end, and won't be chosen again.\n", slot.clientId)
		return nil
	}
	fmt.Fprintf(stdout, "client %s left its fleet: it's back in the pool from epoch %d. This device won't sign another binding until you run provider fleet reset.\n", slot.clientId, outcome.EffectiveEpoch)
	return nil
}

// fleetReset implements `provider fleet reset`: after a person decided a changed
// coldkey or hotkey is real, or wants a device that left back in, each slot forgets
// what it pinned and pins again at the next consent it sees.
func fleetReset(stdout io.Writer) error {
	slots, err := readProviderFleetSlots()
	if err != nil {
		return err
	}
	seed, err := readProviderFleetClientKey()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failures := []error{}
	for _, slot := range slots {
		store, err := newProviderFleetStore(slot.clientId)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		strategy := connect.NewClientStrategy(ctx, connect.DefaultClientStrategySettings())
		api := sdk.NewApi(ctx, strategy, DefaultApiUrl)
		api.SetByJwt(slot.token)
		err = sdk.NewSnFleetDeviceWithClientKey(ctx, api, slot.clientId, seed, store).Reset()
		_ = api.CloseAndWait(context.Background())
		strategy.Close()
		if err != nil {
			failures = append(failures, fmt.Errorf("client %s: %w", slot.clientId, err))
			continue
		}
		fmt.Fprintf(stdout, "client %s forgot its pinned coldkey and hotkey. It trusts the next payout consent it sees.\n", slot.clientId)
	}
	return errors.Join(failures...)
}
