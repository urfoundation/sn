//go:build linux || darwin

package clientauth

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func signedOutProviderFiles(t *testing.T) map[string][]byte {
	seed := bytes.Repeat([]byte{61}, ed25519.SeedSize)
	return map[string][]byte{
		"jwt":                                     selfRegistrationSignIn(t, ""),
		".provider.key":                           seed,
		".provider.key.identity":                  selfRegistrationMarker(seed),
		".provider.key.registration.lock":         nil,
		".provider.jwt.registration":              []byte("synthetic"),
		".provider.jwt.registration.started":      []byte("synthetic"),
		".provider.jwt.registration.lock":         nil,
		".provider.jwt.rejected":                  []byte("blocked"),
		".provider-0123456789abcdef.jwt.rejected": []byte("blocked"),
	}
}

func setAsideNames(t *testing.T, dir string) []string {
	t.Helper()
	names, err := directoryNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

// A device whose identity isn't blocked in every slot, or holds anything this
// code doesn't know, keeps every file.
func TestSetAsideSignedOutProviderLeavesEveryOtherIdentity(t *testing.T) {
	for label, change := range map[string]func(files map[string][]byte){
		"a slot with its credential": func(files map[string][]byte) { files[".provider-0123456789abcdef.jwt"] = []byte("synthetic") },
		"a blocked slot signed in":   func(files map[string][]byte) { files[".provider.jwt"] = []byte("synthetic") },
		"a slot without a rejection": func(files map[string][]byte) {
			files[".provider-fedcba9876543210.jwt.registration"] = []byte("synthetic")
		},
		"an unknown provider file":     func(files map[string][]byte) { files[".provider-domain-x"] = []byte("synthetic") },
		"a measurement role":           func(files map[string][]byte) { files[".validator.key"] = []byte("synthetic") },
		"a key lost before the change": func(files map[string][]byte) { delete(files, ".provider.key") },
		"no slot": func(files map[string][]byte) {
			for name := range files {
				if name != "jwt" && name != ".provider.key" && name != ".provider.key.identity" {
					delete(files, name)
				}
			}
		},
	} {
		files := signedOutProviderFiles(t)
		change(files)
		dir := filepath.Dir(selfRegistrationDir(t, files))
		before := setAsideNames(t, dir)
		moved, err := SetAsideSignedOutProvider(filepath.Join(dir, "jwt"), time.Unix(1, 0))
		if err != nil || moved != "" {
			t.Fatalf("%s: moved to %q, %v", label, moved, err)
		}
		if after := setAsideNames(t, dir); !slices.Equal(before, after) {
			t.Fatalf("%s: %v became %v", label, before, after)
		}
	}
}

// A fresh device's sign-in leaves no file behind.
func TestSetAsideSignedOutProviderWritesNothingOnAnOrdinarySignIn(t *testing.T) {
	dir := filepath.Dir(selfRegistrationDir(t, map[string][]byte{"jwt": selfRegistrationSignIn(t, "")}))
	if moved, err := SetAsideSignedOutProvider(filepath.Join(dir, "jwt"), time.Unix(1, 0)); err != nil || moved != "" {
		t.Fatal(moved, err)
	}
	if names := setAsideNames(t, dir); !slices.Equal(names, []string{"jwt"}) {
		t.Fatalf("an ordinary sign-in left %v", names)
	}
}

// A running provider owns the key: its identity never moves under it.
func TestSetAsideSignedOutProviderWaitsForItsOwner(t *testing.T) {
	path := selfRegistrationDir(t, signedOutProviderFiles(t))
	owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	before := setAsideNames(t, filepath.Dir(path))
	if moved, err := SetAsideSignedOutProvider(filepath.Join(filepath.Dir(path), "jwt"), time.Unix(1, 0)); !errors.Is(err, errRegistrationOwnerActive) || moved != "" {
		t.Fatal("moved a running provider's identity", moved, err)
	}
	if after := setAsideNames(t, filepath.Dir(path)); !slices.Equal(before, after) {
		t.Fatalf("%v became %v", before, after)
	}
}

// Stopped after any of its moves, the device is still refused, and the next
// sign-in finishes in the same directory. No file is lost at any point.
func TestSetAsideSignedOutProviderFinishesAnInterruptedMove(t *testing.T) {
	files := signedOutProviderFiles(t)
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	leaves := signedOutProviderLeaves(names)
	if leaves[0] != ".provider.key" {
		t.Fatalf("the key doesn't move first: %v", leaves)
	}
	for moves := 0; moves <= len(leaves); moves++ {
		path := selfRegistrationDir(t, files)
		dir := filepath.Dir(path)
		first := filepath.Join(dir, newSignedOutProviderDir(nil, time.Unix(1, 0)))
		if err := os.Mkdir(first, 0700); err != nil {
			t.Fatal(err)
		}
		for _, leaf := range leaves[:moves] {
			if err := os.Rename(filepath.Join(dir, leaf), filepath.Join(first, leaf)); err != nil {
				t.Fatal(err)
			}
		}
		if 0 < moves && moves < len(leaves) {
			for _, options := range []ProviderClientKeyOptions{{SelfRegister: true}, {AllowCreate: true}} {
				if owner, err := OpenProviderClientKey(t.Context(), path, options); err == nil {
					owner.Close()
					t.Fatalf("a device with %d of %d files moved started", moves, len(leaves))
				}
			}
		}
		moved, err := SetAsideSignedOutProvider(filepath.Join(dir, "jwt"), time.Unix(2, 0))
		if err != nil {
			t.Fatalf("%d moves: %v", moves, err)
		}
		switch moves {
		case 0:
			// only the empty directory was made
			if moved == first || moved == "" {
				t.Fatalf("0 moves: moved to %q", moved)
			}
			first = moved
		case len(leaves):
			if moved != "" {
				t.Fatalf("a finished move went on to %q", moved)
			}
		default:
			if moved != first {
				t.Fatalf("%d moves: went on in %q, want %q", moves, moved, first)
			}
		}
		kept := setAsideNames(t, first)
		want := slices.Sorted(slices.Values(leaves))
		if !slices.Equal(kept, want) {
			t.Fatalf("%d moves: kept %v, want %v", moves, kept, want)
		}
		owner, err := OpenProviderClientKey(t.Context(), path, ProviderClientKeyOptions{SelfRegister: true})
		if err != nil {
			t.Fatalf("%d moves: %v", moves, err)
		}
		if !owner.Created() || !owner.SelfRegistering() {
			t.Fatalf("%d moves: the device doesn't register as a new one", moves)
		}
		if err := owner.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
