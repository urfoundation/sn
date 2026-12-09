package clientauth

// Only a provider's durable registration record may declare provide intent, and
// a provider record from before the declaration stays valid.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

// A validator's record that declares provide intent is refused; a provider's
// record is valid with it and without it.
func TestRegistrationRecordProvideIntentOnlyForProviders(t *testing.T) {
	fixture := newRegistrationTestFixture(t)
	bootstrap, err := ReadToken(fixture.networkPath)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := registrationIdentity(bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	newRecord := func(scope RegistrationScope, description string, provideIntent bool) *registrationRecord {
		raw, err := json.Marshal(scope)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		return &registrationRecord{Schema: registrationRecordSchema, Scope: scope, Principal: identity.registrationPrincipal, Request: sdk.RegisterNetworkClientArgs{Schema: sdk.NetworkClientRegistrationSchema, RegistrationId: strings.Repeat("45", 32), ScopeSha256: hex.EncodeToString(digest[:]), DeviceDescription: description, ProvideIntent: provideIntent}}
	}

	validator := fixture.scope
	if err := validateRegistrationRecord(newRecord(validator, "validator measurement", true), validator, "validator measurement"); err == nil {
		t.Fatal("a validator's record that declares provide intent was accepted")
	}
	if err := validateRegistrationRecord(newRecord(validator, "validator measurement", false), validator, "validator measurement"); err != nil {
		t.Fatalf("a validator's record was refused: %s", err)
	}

	provider := RegistrationScope{Endpoint: fixture.scope.Endpoint, ClientKey: fixture.scope.ClientKey, ClientRole: providerClientRole, ClientSlot: "direct"}
	for _, provideIntent := range []bool{true, false} {
		if err := validateRegistrationRecord(newRecord(provider, "provider", provideIntent), provider, "provider"); err != nil {
			t.Fatalf("a provider's record with provide intent %t was refused: %s", provideIntent, err)
		}
	}
}
