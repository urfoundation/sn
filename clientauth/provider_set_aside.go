package clientauth

// A provider whose session was signed out, or whose client was removed, is
// blocked for good: custody keeps its key and answers client_revoked at every
// start (RejectClientJwt). A person who signs in again on the device wants it to
// provide again, as a new provider. So that sign-in, and nothing else, sets
// the blocked identity aside: every file of it moves into a dated directory
// beside it and none is deleted, and the next start registers the device as one
// that never registered (ProviderClientKeyOptions.SelfRegister).

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Not a .provider name: custody counts those as a retained identity.
const signedOutProviderDirPrefix = "provider-signed-out-"

const (
	providerKeyName     = ".provider.key"
	providerKeyLockName = ".provider.key.registration.lock"
)

// ErrProviderRunning means that a running provider owns the identity, so
// nothing moved.
var ErrProviderRunning = errors.New("the provider is still running")

// SignedOutProvider reports whether the provider identity beside the network
// token at networkPath is blocked in every slot, so that no start uses it and
// a person's sign-in sets it aside. It reads names only and takes no lock.
func SignedOutProvider(networkPath string) (bool, error) {
	names, err := directoryNames(filepath.Dir(networkPath))
	return err == nil && signedOutProvider(names), err
}

// SetAsideSignedOutProvider moves the provider identity beside the network
// token at networkPath into a dated directory there, and returns that
// directory. It moves an identity only when every slot of it is blocked, and
// returns "" with nothing changed for any other: a slot with a credential or
// without a rejection, a file it doesn't know, a missing key, and a directory
// that also holds a validator's measurement role. A running provider holds the
// key's lock, so its identity never moves (ErrProviderRunning). The caller
// decides that a person signed in; no start, renewal or hotkey sign-in calls
// this.
//
// The key moves first and the rejections last, each durable before the next
// one, so a stop in between leaves an identity that is still refused, and the
// next sign-in finishes the same directory.
func SetAsideSignedOutProvider(networkPath string, now time.Time) (_ string, returnErr error) {
	// an ordinary sign-in takes no lock and leaves no file
	if signedOut, err := SignedOutProvider(networkPath); err != nil || !signedOut {
		return "", err
	}
	store, err := openRegistrationStore(filepath.Join(filepath.Dir(networkPath), providerKeyName))
	if errors.Is(err, errRegistrationOwnerActive) {
		return "", ErrProviderRunning
	}
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, store.close()) }()
	names, err := store.names(4096)
	if err != nil || !signedOutProvider(names) {
		return "", err
	}
	leaves := signedOutProviderLeaves(names)
	name := newSignedOutProviderDir(names, now)
	if !slices.Contains(names, providerKeyName) {
		if name, err = unfinishedSignedOutProviderDir(store.path, names, leaves); err != nil || name == "" {
			return "", err
		}
	}
	directory, err := store.setAsideDirectory(name)
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, directory.Close()) }()
	for _, leaf := range leaves {
		if err := store.moveLeaf(leaf, directory); err != nil {
			return "", err
		}
	}
	return filepath.Join(store.path, name), nil
}

func directoryNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// Whether the names are a provider identity with at least one slot, each of
// them blocked: its rejection is there and its credential isn't.
func signedOutProvider(names []string) bool {
	slots := map[string]bool{}
	for _, name := range names {
		if strings.HasPrefix(name, ".validator") {
			return false
		}
		if !strings.HasPrefix(name, ".provider") {
			continue
		}
		switch {
		case name == providerKeyName, name == providerKeyLockName, name == ".provider.key.identity", name == ".provider.cert", strings.HasPrefix(name, ".provider.extender."):
			continue
		}
		stem, _, ok := strings.Cut(name, ".jwt")
		if !ok || !providerClientCredentialName(stem+".jwt") {
			return false
		}
		slots[stem+".jwt"] = true
	}
	for slot := range slots {
		if slices.Contains(names, slot) || !slices.Contains(names, filepath.Base(rejectionPath(slot))) {
			return false
		}
	}
	return 0 < len(slots)
}

// The identity's names in the order they move. The key's lock stays: the
// caller holds it.
func signedOutProviderLeaves(names []string) []string {
	rank := func(name string) int {
		switch {
		case name == providerKeyName:
			return 0
		case strings.HasSuffix(name, ".jwt.rejected"):
			return 2
		default:
			return 1
		}
	}
	leaves := []string{}
	for _, name := range names {
		if strings.HasPrefix(name, ".provider") && name != providerKeyLockName {
			leaves = append(leaves, name)
		}
	}
	slices.SortFunc(leaves, func(a, b string) int {
		if order := rank(a) - rank(b); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	return leaves
}

func newSignedOutProviderDir(names []string, now time.Time) string {
	stem := signedOutProviderDirPrefix + now.UTC().Format("20060102-150405")
	name := stem
	for count := 2; slices.Contains(names, name); count++ {
		name = stem + "-" + strconv.Itoa(count)
	}
	return name
}

// The directory an interrupted move left: it has the key, and none of the
// files still to move. Without one the key is lost, which no sign-in repairs.
func unfinishedSignedOutProviderDir(dir string, names []string, leaves []string) (string, error) {
	for _, name := range slices.Backward(slices.Sorted(slices.Values(names))) {
		if !strings.HasPrefix(name, signedOutProviderDirPrefix) {
			continue
		}
		moved, err := directoryNames(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		if slices.Contains(moved, providerKeyName) && !slices.ContainsFunc(leaves, func(leaf string) bool { return slices.Contains(moved, leaf) }) {
			return name, nil
		}
	}
	return "", nil
}
