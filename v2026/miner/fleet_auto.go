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
// `provide --no-fleet-auto-sign`, or URNETWORK_FLEET_AUTO_SIGN=0 for a service, asks
// for nothing and signs nothing.

package miner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/docopt/docopt-go"

	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urfoundation/sn/v2026/internal/durablesync"
	"github.com/urfoundation/sn/v2026/operatorlist"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// Off with 0, false, off or no. A service keeps it from the shell that installed it
// (minerServiceEnvironment), and every child of --all-operators inherits it.
const minerFleetAutoSignEnv = "URNETWORK_FLEET_AUTO_SIGN"

// Whether this run asks for and signs Top 200 bindings: unless its operator opted out.
func minerFleetAutoSignEnabled() bool {
	return minerSwitchEnabled(minerFleetAutoSignEnv)
}

// The directory under the provider state directory. Not a .provider name: the key's
// custody counts those as a retained identity.
const providerFleetStateDirName = "fleet-binding"

// Held for one read, or one compare and rename.
const providerFleetLockFileName = "lock"

const providerFleetLockTimeout = 5 * time.Second

// providerFleetStore saves one client's state as one file, durably, before its
// signature leaves. Slots on one host share a client key under separate client ids,
// so each slot has its own file and signs for its own id.
//
// `provider fleet leave` and `provider fleet reset` write the same file from another
// process while the provider runs. A check takes as long as the server does, so it
// could save what it read before a leave over what the leave wrote, and the device
// would sign again. A save over anything this store didn't read is refused, and a
// refused save sends no signature.
type providerFleetStore struct {
	path string

	stateLock sync.Mutex
	// the text this store last read or wrote, "" for no file
	seen string
	// the last save was refused because another process had written
	overtaken bool
}

func newProviderFleetStore(stateDir string, clientId connect.Id) *providerFleetStore {
	return &providerFleetStore{path: filepath.Join(stateDir, providerFleetStateDirName, clientId.String()+".json")}
}

// Another process never waits long for this one, nor this one for a process that
// stopped while it held the lock.
func (self *providerFleetStore) lock() (unlock func(), err error) {
	path := filepath.Join(filepath.Dir(self.path), providerFleetLockFileName)
	deadline := time.Now().Add(providerFleetLockTimeout)
	for {
		unlock, err := tryLockFile(path)
		if !errors.Is(err, errFileLocked) || !time.Now().Before(deadline) {
			return unlock, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (self *providerFleetStore) LoadSnFleetDeviceState() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.overtaken = false
	// a rename is whole without the lock, but Windows refuses one over a file that
	// is being read. A new device has no directory to lock, and nothing to read
	if unlock, err := self.lock(); err == nil {
		defer unlock()
	}
	self.seen = readProviderFleetFile(self.path)
	return self.seen
}

func (self *providerFleetStore) SaveSnFleetDeviceState(stateJson string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.overtaken = false
	if err := os.MkdirAll(filepath.Dir(self.path), 0700); err != nil {
		return false
	}
	unlock, err := self.lock()
	if err != nil {
		return false
	}
	defer unlock()
	if readProviderFleetFile(self.path) != self.seen {
		self.overtaken = true
		return false
	}
	if err := writeProviderFleetFile(self.path, []byte(stateJson)); err != nil {
		return false
	}
	self.seen = stateJson
	return true
}

// Runs one leave or reset, and again when a running provider's check wrote between its
// read and its save.
func (self *providerFleetStore) retryOvertaken(change func() error) error {
	for range 4 {
		err := change()
		if err == nil {
			return nil
		}
		self.stateLock.Lock()
		overtaken := self.overtaken
		self.stateLock.Unlock()
		if !overtaken {
			return err
		}
	}
	return change()
}

// A read that fails answers text that isn't a state, which stops signing. Answering
// "" would pin the next coldkey as if this were a new device.
func readProviderFleetFile(path string) string {
	raw, err := os.ReadFile(path)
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
	// some filesystems can't sync a directory, and the rename still holds
	_ = durablesync.SyncParent(path)
	return nil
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
		// also with no binding offered, when the network's keys aren't the pinned ones
		line = fmt.Sprintf("signs no Top 200 fleet binding (%s): %s", result.RefusalCode, result.RefusalMessage)
		switch result.RefusalCode {
		case sdk.SnFleetRefusalColdkeyChanged, sdk.SnFleetRefusalHotkeyChanged, sdk.SnFleetRefusalLeft, sdk.SnFleetRefusalStateUnreadable:
			line += " The reset is: provider fleet reset"
		}
	default:
		return
	}
	if result.SendFailed && result.Action != sdk.SnFleetDeviceActionRefused {
		line += "; the server didn't take it, so it will try again"
	}
	line = providerFleetLogText(line)
	self.stateLock.Lock()
	repeated := line == self.last
	self.last = line
	self.stateLock.Unlock()
	if !repeated {
		fmt.Fprintf(self.out, "provider %d %s\n", self.provider, line)
	}
}

// One bounded line of plain text: a refusal quotes what the server sent.
func providerFleetLogText(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, text)
	if runes := []rune(text); 1000 < len(runes) {
		text = string(runes[:1000]) + "..."
	}
	return text
}

// startProviderFleetAutoSign runs one slot's checks until the slot ends. Nothing
// here can stop providing: a store or server that fails only means no binding.
func startProviderFleetAutoSign(ctx context.Context, api *sdk.Api, clientId connect.Id, clientKeySeed []byte, provider uint64, out io.Writer) (stop func()) {
	stateDir, err := providerStateDir()
	if err != nil {
		fmt.Fprintf(out, "provider %d Top 200 auto-signing is off: %v\n", provider, err)
		return func() {}
	}
	run := func(ctx context.Context, device *sdk.SnFleetDevice, listener sdk.SnFleetDeviceListener) {
		device.RunWithContext(ctx, listener)
	}
	if hooks, ok := ctx.Value(providerRegistrationHooksKey{}).(providerRegistrationHooks); ok && hooks.runFleetDevice != nil {
		run = hooks.runFleetDevice
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	device := sdk.NewSnFleetDeviceWithClientKey(runCtx, api, clientId, clientKeySeed, newProviderFleetStore(stateDir, clientId))
	go func() {
		defer close(done)
		defer func() {
			if cause := recover(); cause != nil {
				fmt.Fprintf(out, "provider %d Top 200 auto-signing stopped: %v\n", provider, cause)
			}
		}()
		run(runCtx, device, &providerFleetLog{provider: provider, out: out})
	}()
	return func() {
		cancel()
		<-done
	}
}

// One state directory of this host: its own, or one operator's under
// --all-operators, which has its own client key, proxy file and clients.
type providerFleetHome struct {
	dir string
	// the operator's domain, "" for this host's own directory
	operator string
}

// One device of this host: a slot's client id and credential.
type providerFleetSlot struct {
	home          *providerFleetHome
	proxySettings *connect.ProxySettings
	token         string
	clientId      connect.Id
}

func (self *providerFleetSlot) String() string {
	if self.home.operator != "" {
		return fmt.Sprintf("client %s (%s)", self.clientId, self.home.operator)
	}
	return fmt.Sprintf("client %s", self.clientId)
}

func readProviderFleetHomes(base string) ([]*providerFleetHome, error) {
	homes := []*providerFleetHome{{dir: base}}
	entries, err := os.ReadDir(filepath.Join(base, "operators"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			homes = append(homes, &providerFleetHome{dir: operatorlist.DomainStateDir(base, entry.Name()), operator: entry.Name()})
		}
	}
	return homes, nil
}

// The slots of one state directory with a client identity: the direct one, or one
// per proxy. A slot that never registered has nothing to leave, and one whose
// credential can't be read is a failure of its own.
func (self *providerFleetHome) slots() (slots []*providerFleetSlot, failures []error) {
	proxyConfig, err := readProxyConfigIn(self.dir)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: read the proxy file: %w", self.dir, err)}
	}
	proxies := proxySettingsOf(proxyConfig)
	if len(proxies) == 0 {
		proxies = []*connect.ProxySettings{nil}
	}
	for _, proxySettings := range proxies {
		path := filepath.Join(self.dir, providerClientJwtName(proxySettings))
		token, err := clientauth.ReadToken(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var clientId connect.Id
		if err == nil {
			clientId, err = clientauth.ClientIdFromJwt(token)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			continue
		}
		slots = append(slots, &providerFleetSlot{home: self, proxySettings: proxySettings, token: token, clientId: clientId})
	}
	return slots, failures
}

// Where this directory's credentials go: the network this host chose, or the
// operator's own pinned api. An operator's credentials never go to --api_url, which
// names one network.
func (self *providerFleetHome) apiUrl(opts docopt.Opts) (string, error) {
	if self.operator == "" {
		return resolveApiUrlIn(opts, self.dir)
	}
	apiUrl, _, err := operatorlist.PinnedEndpoints(self.dir)
	return apiUrl, err
}

func (self *providerFleetHome) clientKey() ([]byte, error) {
	seed, err := os.ReadFile(filepath.Join(self.dir, ".provider.key"))
	if errors.Is(err, os.ErrNotExist) || err == nil && len(seed) == 0 {
		return nil, errors.New("this device has no client key (.provider.key), so it can't leave. A binding made under a lost key runs to its end")
	}
	return seed, err
}

// Every slot of this host, and what of it can't be read: the rest still leaves.
func readProviderFleetSlots() (slots []*providerFleetSlot, failures []error, err error) {
	base, err := providerStateDir()
	if err != nil {
		return nil, nil, err
	}
	homes, err := readProviderFleetHomes(base)
	if err != nil {
		return nil, nil, err
	}
	for _, home := range homes {
		homeSlots, homeFailures := home.slots()
		slots = append(slots, homeSlots...)
		failures = append(failures, homeFailures...)
	}
	if len(slots) == 0 && len(failures) == 0 {
		return nil, nil, errors.New("this device has no client identity: it was never bound")
	}
	return slots, failures, nil
}

const (
	// for one slot, so a dead proxy costs its own slot and no other
	providerFleetLeaveTimeout = 2 * time.Minute
	// slots leaving at once: a host may run thousands
	providerFleetLeaveParallel = 32
)

// The last sentence of the easy flows' funds disclaimer (sdk sn_fleet_disclaimer.go):
// Leave signs with the client key, and the fleet's keys are never on this host.
const providerFleetFundsDisclaimer = "URnetwork does not touch and is not responsible for any user funds."

// fleetLeave implements `provider fleet leave`: every slot of this host signs a
// revocation with the client key and the relay sends it. No manifest, no RPC
// endpoint, no relayer key. Each slot is back in the pool from the next epoch. Run
// again, it finishes the slots that failed.
func fleetLeave(opts docopt.Opts, stdout io.Writer) error {
	slots, failures, err := readProviderFleetSlots()
	if err != nil {
		return err
	}
	type access struct {
		apiUrl string
		seed   []byte
		err    error
	}
	accesses := map[*providerFleetHome]*access{}
	for _, slot := range slots {
		if accesses[slot.home] != nil {
			continue
		}
		homeAccess := &access{}
		accesses[slot.home] = homeAccess
		homeAccess.apiUrl, homeAccess.err = slot.home.apiUrl(opts)
		if homeAccess.err == nil {
			homeAccess.seed, homeAccess.err = slot.home.clientKey()
		}
		if homeAccess.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", slot.home.dir, homeAccess.err))
		}
	}

	var stateLock sync.Mutex
	left := 0
	slotFailures := make([]error, len(slots))
	running := make(chan struct{}, providerFleetLeaveParallel)
	var wg sync.WaitGroup
	for i, slot := range slots {
		homeAccess := accesses[slot.home]
		if homeAccess.err != nil {
			continue
		}
		running <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-running }()
			line, err := fleetLeaveSlot(homeAccess.apiUrl, homeAccess.seed, slot)
			if err != nil {
				slotFailures[i] = fmt.Errorf("%s: %w", slot, err)
				return
			}
			stateLock.Lock()
			defer stateLock.Unlock()
			left += 1
			fmt.Fprintf(stdout, "%s %s\n", slot, line)
		}()
	}
	wg.Wait()
	if 0 < left {
		fmt.Fprintln(stdout, providerFleetFundsDisclaimer)
	}
	err = errors.Join(append(failures, slotFailures...)...)
	if err != nil {
		return fmt.Errorf("%w\n%d of %d devices left. Run provider fleet leave again to finish", err, left, len(slots))
	}
	return nil
}

func fleetLeaveSlot(apiUrl string, seed []byte, slot *providerFleetSlot) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), providerFleetLeaveTimeout)
	defer cancel()
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.ProxySettings = slot.proxySettings
	strategy := connect.NewClientStrategy(ctx, strategySettings)
	defer strategy.Close()
	api := sdk.NewApi(ctx, strategy, apiUrl)
	defer func() { _ = api.CloseAndWait(context.Background()) }()
	api.SetByJwt(slot.token)
	store := newProviderFleetStore(slot.home.dir, slot.clientId)
	device := sdk.NewSnFleetDeviceWithClientKey(ctx, api, slot.clientId, seed, store)
	var outcome *sdk.SnFleetDeviceLeaveOutcome
	err := store.retryOvertaken(func() (err error) {
		outcome, err = device.LeaveSync(ctx)
		return err
	})
	var status *connect.HttpStatusError
	if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
		// it saved that it left before it asked
		return "has nothing to leave: its operator has no Top 200 spots. It won't sign a binding until you run provider fleet reset.", nil
	}
	if err != nil {
		return "", err
	}
	if outcome.EffectiveEpoch == 0 {
		return "left. It had nothing on chain to end, and it won't sign a binding until you run provider fleet reset.", nil
	}
	return fmt.Sprintf("left its fleet: it's back in the pool from epoch %d. It won't sign another binding until you run provider fleet reset.", outcome.EffectiveEpoch), nil
}

// fleetReset implements `provider fleet reset`: after a person decided a changed
// coldkey or hotkey is real, or wants a device that left back in, each slot forgets
// what it pinned and pins again at the next consent it sees. It asks no server.
func fleetReset(stdout io.Writer) error {
	slots, failures, err := readProviderFleetSlots()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategy := connect.NewClientStrategy(ctx, connect.DefaultClientStrategySettings())
	defer strategy.Close()
	for _, slot := range slots {
		// the api is only who the slot is signed in as
		api := sdk.NewApi(ctx, strategy, DefaultApiUrl)
		api.SetByJwt(slot.token)
		store := newProviderFleetStore(slot.home.dir, slot.clientId)
		err := store.retryOvertaken(sdk.NewSnFleetDeviceWithClientKey(ctx, api, slot.clientId, nil, store).Reset)
		_ = api.CloseAndWait(context.Background())
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", slot, err))
			continue
		}
		fmt.Fprintf(stdout, "%s forgot its pinned coldkey and hotkey. It trusts the next payout consent it sees.\n", slot)
	}
	return errors.Join(failures...)
}
