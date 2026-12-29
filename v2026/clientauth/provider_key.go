// Provider key custody precedes client allocation and spans all proxy workers.
// A missing retained key is recovery work, never a request for a new identity,
// except on a signed-in device that never sent a registration, which
// registers by itself (ProviderClientKeyOptions.SelfRegister). A device whose
// signed-out identity a person's sign-in set aside is such a device again
// (SetAsideSignedOutProvider).
package clientauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The role of a provider's registration scope. A new provider registration
// declares provide intent, so the server judges the client as a provider:
// exempt from the device limits at creation, counted once it fails
// qualification at connection.
const providerClientRole = "provider-v1"

// The caller owns Close after every device and authentication worker has joined.
// Seed returns a copy; the retained key is never rewritten by a device callback.
type ProviderClientKeyOwner struct {
	store *registrationStore
	seed  []byte
	// this open generated the seed: the directory held no provider identity
	created bool
	// the directory was a signed-in device that never sent a registration
	selfRegistering bool
}

// These are separate operator decisions. Legacy adoption asserts that the
// retained seed is the recovered original; JWT claims cannot prove that link.
// Adoption permits no new client allocation and cannot repair versioned history.
//
// SelfRegister lets a signed-in device that never sent a registration register
// by itself, as AllowCreate would (owner 2026-12-10): the 2026.3.23 miner kept
// only the network sign-in token and made a new client on every start, and its
// installs run a bare provide. The directory must hold the sign-in token
// (`jwt`, naming a network principal and no client) and no provider file but
// the key, its identity marker and the owner lock (providerUnregistered). Such
// an open creates the key when there is none, and SelfRegistering reports it
// so that every slot may register; a key published by a first start that was
// stopped before any request finishes the same way. Everything else keeps its
// refusal: no sign-in, client history without its key, a key that differs
// from its marker, a request already sent and unsafe custody. Like
// AllowCreate, it is exclusive with legacy adoption. A signed-out identity
// keeps its refusal too; only once a person's sign-in moved the whole of it
// aside does the directory hold no provider file and register here.
type ProviderClientKeyOptions struct {
	AllowCreate    bool
	AdoptLegacyKey bool
	SelfRegister   bool
}

// This observer can stop only after actual seed publication and directory sync.
type providerClientKeyHooks struct{ afterSeed func() error }

// Explicit creation is meaningful only without any retained provider history.
// Complete loss of every custody file cannot be distinguished from a new install.
func OpenProviderClientKey(ctx context.Context, keyPath string, options ProviderClientKeyOptions) (_ *ProviderClientKeyOwner, returnErr error) {
	return openProviderClientKey(ctx, keyPath, options, providerClientKeyHooks{})
}

// The internal observer does not replace a key read, random seed or fsync.
func openProviderClientKey(ctx context.Context, keyPath string, options ProviderClientKeyOptions, hooks providerClientKeyHooks) (_ *ProviderClientKeyOwner, returnErr error) {
	if ctx == nil || filepath.Base(keyPath) != ".provider.key" {
		return nil, errors.New("provider key requires its context and canonical key name")
	}
	if (options.AllowCreate || options.SelfRegister) && options.AdoptLegacyKey {
		return nil, errors.New("provider legacy key adoption cannot authorize new creation")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	store, err := openRegistrationStore(keyPath)
	if err != nil {
		return nil, err
	}
	self := &ProviderClientKeyOwner{store: store}
	defer func() {
		if returnErr != nil {
			returnErr = errors.Join(returnErr, self.Close())
		}
	}()
	seed, err := store.read(".provider.key")
	if errors.Is(err, os.ErrNotExist) {
		allowCreate := options.AllowCreate
		if !allowCreate && options.SelfRegister {
			if allowCreate, err = providerUnregistered(store); err != nil {
				return nil, err
			}
			self.selfRegistering = allowCreate
		}
		if !allowCreate {
			return nil, &RegistrationRefusedError{Code: "provider_key_requires_explicit_recovery"}
		}
		names, err := store.names(4096)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if strings.HasPrefix(name, ".provider") && name != ".provider.key.registration.lock" {
				return nil, &RegistrationRefusedError{Code: "provider_key_missing_with_retained_history"}
			}
		}
		seed = make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := store.write(".provider.key", seed); err != nil {
			return nil, err
		}
		self.created = true
		if hooks.afterSeed != nil {
			if err := hooks.afterSeed(); err != nil {
				return nil, err
			}
		}
	} else if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize || bytes.Equal(seed, make([]byte, ed25519.SeedSize)) {
		return nil, errors.New("provider client key must be an existing nonzero 32-byte seed")
	}
	public := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	expected := []byte("urnetwork-provider-client-key-v1\n0x" + hex.EncodeToString(public) + "\n")
	marker, err := store.read(".provider.key.identity")
	if errors.Is(err, os.ErrNotExist) {
		if err := admitProviderKeyMarker(store, options.AdoptLegacyKey); err != nil {
			return nil, err
		}
		if err := store.write(".provider.key.identity", expected); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if !bytes.Equal(marker, expected) {
		return nil, errors.New("provider client key differs from its retained public identity")
	}
	if options.SelfRegister && !options.AllowCreate && !self.created {
		// A first start stopped after publishing the key, before any request.
		// Best effort: a retained key started without this census before, so
		// one that fails (an unreadable token, a directory over its bound)
		// leaves the start as it was.
		self.selfRegistering, _ = providerUnregistered(store)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	self.seed = seed
	return self, nil
}

// Whether the directory is a signed-in device that never sent a registration:
// it holds the network sign-in token, which names a network principal and no
// client, and no provider file but the key, its identity marker and the owner
// lock. Any other provider file is client history (a credential, a request,
// its first-send anchor, an existing-client marker, a rejection, a slot lock,
// a certificate or an unknown name), which keeps the explicit rules.
func providerUnregistered(store *registrationStore) (bool, error) {
	names, err := store.names(4096)
	if err != nil {
		return false, err
	}
	signedIn := false
	for _, name := range names {
		switch {
		case name == "jwt":
			signedIn = true
		case name == ".provider.key", name == ".provider.key.identity", name == ".provider.key.registration.lock":
		case strings.HasPrefix(name, ".provider"):
			return false, nil
		}
	}
	if !signedIn {
		return false, nil
	}
	raw, err := store.read("jwt")
	if err != nil {
		return false, err
	}
	identity, err := registrationIdentity(strings.TrimSpace(string(raw)))
	if err != nil {
		return false, nil
	}
	return validRegistrationIdentityId(identity.NetworkId) && validRegistrationIdentityId(identity.UserId) && identity.clientId == "" && identity.deviceId == "", nil
}

// A bare retained seed can finish the key-before-marker crash window. Existing
// provider history cannot: without a marker its original key is unproven. A
// separate first-upgrade assertion can adopt only legacy JWTs and legacy side
// files, never a retained versioned operation or evidence of an earlier upgrade.
func admitProviderKeyMarker(store *registrationStore, adoptLegacy bool) error {
	names, err := store.names(4096)
	if err != nil {
		return err
	}
	var history, credentials bool
	for _, name := range names {
		if !strings.HasPrefix(name, ".provider") || name == ".provider.key" || name == ".provider.key.registration.lock" {
			continue
		}
		history = true
		if !adoptLegacy {
			return &RegistrationRefusedError{Code: "provider_key_identity_missing_with_retained_history"}
		}
		if name == ".provider.cert" || providerExtenderKeyName(name) {
			continue
		}
		if !providerClientCredentialName(name) {
			return &RegistrationRefusedError{Code: "provider_key_legacy_adoption_has_nonlegacy_history"}
		}
		raw, err := store.read(name)
		if err != nil {
			return err
		}
		identity, err := registrationIdentity(strings.TrimSpace(string(raw)))
		if err != nil || !validRegistrationIdentityId(identity.clientId) || !validRegistrationIdentityId(identity.deviceId) {
			return errors.New("provider legacy key adoption requires retained client identity")
		}
		credentials = true
	}
	if history && !credentials {
		return &RegistrationRefusedError{Code: "provider_key_legacy_adoption_lacks_credential"}
	}
	return nil
}

// Whether a provider state file is an extender identity seed, the side file a
// legacy adoption keeps: the one file every slot of a run once shared, or the
// file of one gossip node's own key, named by its client id, which a node
// renames the shared one to when it adopts it (sn miner
// providerExtenderKeyFileName). Any other `.provider.extender.` name, such as
// the measurement key, is not one.
func providerExtenderKeyName(name string) bool {
	if name == ".provider.extender.key" {
		return true
	}
	value, ok := strings.CutPrefix(name, ".provider.extender.")
	if !ok {
		return false
	}
	value, ok = strings.CutSuffix(value, ".key")
	if !ok {
		return false
	}
	_, err := connect.ParseId(value)
	return err == nil
}

// Only the direct credential or the established proxy credential name can be
// written through this key owner. Callers cannot select its seed or marker.
func providerClientCredentialName(name string) bool {
	if name == ".provider.jwt" {
		return true
	}
	if !strings.HasPrefix(name, ".provider-") || !strings.HasSuffix(name, ".jwt") {
		return false
	}
	value := strings.TrimSuffix(strings.TrimPrefix(name, ".provider-"), ".jwt")
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 8 && value == hex.EncodeToString(raw)
}

// Every attempt borrows the same physical key directory. The immutable cached
// key is useful only with that original custody, never a replacement pathname.
func (self *ProviderClientKeyOwner) LoadOrRegisterClientJwt(ctx context.Context, api *sdk.Api, networkPath, clientPath, slot string, allowCreate bool) (string, connect.Id, error) {
	if self == nil || self.store == nil || len(self.seed) != ed25519.SeedSize || !providerClientCredentialName(filepath.Base(clientPath)) || api == nil {
		return "", connect.Id{}, errors.New("provider registration lacks its retained custody owner")
	}
	endpoint, err := api.NetworkClientRegistrationEndpoint()
	if err != nil {
		return "", connect.Id{}, err
	}
	public := ed25519.NewKeyFromSeed(self.seed).Public().(ed25519.PublicKey)
	scope := RegistrationScope{Endpoint: endpoint, ClientKey: "0x" + hex.EncodeToString(public), ClientRole: providerClientRole, ClientSlot: slot}
	return loadOrRegisterClientJwtInDirectory(ctx, api, networkPath, clientPath, "provider", scope, allowCreate, registrationHooks{}, self.store)
}

// A completed refresh can update only a credential in the key owner's original
// directory. The enclosing API callback still validates its original identity.
func (self *ProviderClientKeyOwner) PersistClientJwt(clientPath, token string) (returnErr error) {
	if self == nil || self.store == nil || !providerClientCredentialName(filepath.Base(clientPath)) || strings.TrimSpace(token) == "" {
		return errors.New("provider refresh lacks owned credential custody")
	}
	store, err := openRegistrationStoreForOwner(clientPath, self.store)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, store.close()) }()
	return store.write(filepath.Base(clientPath), []byte(strings.TrimSpace(token)))
}

// A confirmed rejection is sticky in original provider custody. It never reads
// a replacement directory's bootstrap or uses fresh login as creation
// authority. The one way on is a person's sign-in, which moves the rejected
// identity aside whole (SetAsideSignedOutProvider); the client stays rejected.
func (self *ProviderClientKeyOwner) RejectClientJwt(clientPath string) (returnErr error) {
	if self == nil || self.store == nil || !providerClientCredentialName(filepath.Base(clientPath)) {
		return errors.New("provider rejection lacks owned credential custody")
	}
	store, err := openRegistrationStoreForOwner(clientPath, self.store)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, store.close()) }()
	return errors.Join(store.remove(filepath.Base(clientPath)), store.write(filepath.Base(rejectionPath(clientPath)), []byte("blocked")))
}

// Independent device settings receive their own immutable seed copy.
func (self *ProviderClientKeyOwner) Seed() []byte { return slices.Clone(self.seed) }

// Whether this open generated the key, so the device registers as a new
// provider. A seed retained from an earlier open, including one an interrupted
// first start published, is not created again.
func (self *ProviderClientKeyOwner) Created() bool { return self.created }

// Whether this open found a signed-in device that never sent a registration
// and was asked to let it register by itself (SelfRegister): every slot may
// then register as with explicit creation permission.
func (self *ProviderClientKeyOwner) SelfRegistering() bool { return self.selfRegistering }

// Closing belongs to the enclosing service after every user has joined.
func (self *ProviderClientKeyOwner) Close() error {
	if self == nil {
		return nil
	}
	return self.store.close()
}
