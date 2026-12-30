package protocol

// Parity of the wallet mapping and delegation consents: the displayed text a
// wallet signs, the operator's signature inside it, and the sr25519 signature
// over the raw or <Bytes>-wrapped text.

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"testing"

	schnorrkel "github.com/ChainSafe/go-schnorrkel"

	sdkprotocol "github.com/urnetwork/sdk/v2026/sn/protocol"
)

// An epoch interval of at most 65,536 epochs after the given epoch.
func (self *parityRandom) interval(after uint64) (uint64, uint64) {
	from := after + self.uint(62)
	return from, from + [...]uint64{0, 65535, uint64(self.intn(65536))}[self.intn(3)]
}

// A generation and the predecessor that goes with it.
func (self *parityRandom) generation() (uint64, [32]byte) {
	if self.intn(3) == 0 {
		return 1, [32]byte{}
	}
	return uint64(2 + self.intn(MaxWalletMappingHistory-1)), self.hash()
}

// The signed message of a wallet consent whose statement is the given object
// with the operator's approval appended: the operator signs the sha256 of the
// statement with a zero signature in its place.
func parityApprovedStatement(key paritySecp256k1Key, boundary ClientKeyEffectiveBoundary, statement func(prospective parityRaw) parityRaw) (parityRaw, [65]byte) {
	approval := func(signature [65]byte) parityRaw {
		return parityObject("boundary", parityBoundaryObject(boundary), "signer", key.address, "signature", signature)
	}
	signature := key.sign(sha256.Sum256([]byte(statement(approval([65]byte{})))))
	return statement(approval(signature)), signature
}

func checkApprovalRefusesChanges(t *testing.T, random *parityRandom, approval *WalletMappingProspectiveApproval, verify func() error) {
	t.Helper()
	signature := approval.Signature
	for _, changed := range parityChangedSecp256k1(random, signature) {
		approval.Signature = changed
		if verify() == nil {
			t.Fatalf("changed operator signature %x verifies", changed)
		}
	}
	approval.Signature = signature
}

// Checks a wallet's consent over the reference message in both wallet forms,
// and its content hash.
func checkWalletConsentParity(t *testing.T, random *parityRandom, message string, sign func(message []byte) [64]byte, verify func(original WalletMappingConsent) ([32]byte, error)) {
	t.Helper()
	for _, signed := range []string{message, "<Bytes>" + message + "</Bytes>"} {
		original := WalletMappingConsent{Message: message, Signature: sign([]byte(signed))}
		want := sha256.Sum256([]byte(parityObject("message", parityRaw(parityEscaped(message)), "signature", original.Signature)))
		if got, err := verify(original); err != nil || got != want {
			t.Fatalf("consent %+v: hash %x, %v; reference %x", original, got, err, want)
		}
		changed := original
		changed.Signature = [64]byte(parityFlipped(random, original.Signature[:]))
		if _, err := verify(changed); !errors.Is(err, ErrWalletMappingIntegrity) {
			t.Fatalf("consent with changed signature %x: %v", changed.Signature, err)
		}
	}
	for _, signed := range []string{message + "\n", " " + message, "<Bytes>" + message, message + "</Bytes>", "", "<Bytes><Bytes>" + message + "</Bytes></Bytes>"} {
		if _, err := verify(WalletMappingConsent{Message: message, Signature: sign([]byte(signed))}); !errors.Is(err, ErrWalletMappingIntegrity) {
			t.Fatalf("a signature of %q is accepted for %q: %v", signed, message, err)
		}
	}
}

// A message as a JSON string: the statements hold only quotes, a newline and
// printable text.
func parityEscaped(message string) string {
	out := []byte{'"'}
	for _, c := range []byte(message) {
		switch c {
		case '"':
			out = append(out, '\\', '"')
		case '\n':
			out = append(out, '\\', 'n')
		default:
			out = append(out, c)
		}
	}
	return string(append(out, '"'))
}

func TestParityWalletConsents(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds / 3 {
		operator, wallet := random.secp256k1Key(t), random.sr25519Key(t)
		coldkey := paritySr25519Public(t, wallet)
		sign := func(message []byte) [64]byte { return paritySr25519Sign(t, wallet, message) }
		domain, boundary := random.historyDomain(), random.boundary()
		generation, previousHash := random.generation()
		from, through := random.interval(boundary.Epoch)
		issuedAt := int64(random.uint(60))
		userId, clientId, networkId, nonce := random.id(), random.id(), random.id(), random.hash()

		provider := WalletMappingStatement{
			Schema: WalletMappingConsentSchema, Domain: domain, UserId: userId, ClientId: clientId, NetworkId: networkId, Coldkey: coldkey,
			Generation: generation, PreviousHash: previousHash, Nonce: nonce, IssuedAt: issuedAt, ExpiresAt: issuedAt + 300,
			FromEpoch: from, ThroughEpoch: through,
		}
		providerObject := func(schema string, more ...any) parityRaw {
			return parityObject(append([]any{
				"schema", schema, "domain", parityDomainObject(domain), "user_id", userId, "client_id", clientId, "network_id", networkId,
				"coldkey", coldkey, "generation", generation, "previous_hash", previousHash, "nonce", nonce, "issued_at", issuedAt,
				"expires_at", issuedAt + 300, "from_epoch", from, "through_epoch", through,
			}, more...)...)
		}
		verifyProvider := func(original WalletMappingConsent) ([32]byte, error) {
			_, hash, err := VerifyWalletMappingConsent(t.Context(), original)
			return hash, err
		}
		message := "Approve URnetwork provider wallet mapping\n" + string(providerObject("urnetwork-provider-wallet-mapping-consent-v1"))
		if got, err := provider.Message(); err != nil || got != message {
			t.Fatalf("message %q, %v; reference %q", got, err, message)
		}
		checkWalletConsentParity(t, random, message, sign, verifyProvider)

		object, signature := parityApprovedStatement(operator, boundary, func(prospective parityRaw) parityRaw {
			return providerObject("urnetwork-provider-wallet-mapping-consent-v2", "prospective", prospective)
		})
		message = "Approve URnetwork provider wallet mapping\n" + string(object)
		if err := SignProspectiveWalletMapping(&provider, boundary, operator.product); err != nil || provider.Prospective.Signature != signature {
			t.Fatalf("operator signature %x, %v; decred %x", provider.Prospective.Signature, err, signature)
		}
		if got, err := provider.Message(); err != nil || got != message {
			t.Fatalf("message %q, %v; reference %q", got, err, message)
		}
		checkWalletConsentParity(t, random, message, sign, verifyProvider)
		checkApprovalRefusesChanges(t, random, &provider.Prospective, func() error { return provider.VerifyProspectiveSignature() })

		network := NetworkWalletMappingStatement{
			Domain: domain, UserId: userId, NetworkId: networkId, Coldkey: coldkey, Generation: generation, PreviousHash: previousHash,
			Nonce: nonce, IssuedAt: issuedAt, ExpiresAt: issuedAt + 1, FromEpoch: from, ThroughEpoch: through,
		}
		object, signature = parityApprovedStatement(operator, boundary, func(prospective parityRaw) parityRaw {
			return parityObject("schema", NetworkWalletMappingConsentSchema, "scope", "network", "domain", parityDomainObject(domain), "user_id", userId,
				"network_id", networkId, "coldkey", coldkey, "generation", generation, "previous_hash", previousHash, "nonce", nonce,
				"issued_at", issuedAt, "expires_at", issuedAt+1, "from_epoch", from, "through_epoch", through, "prospective", prospective)
		})
		message = "Approve URnetwork network wallet mapping\n" + string(object)
		if err := SignProspectiveNetworkWalletMapping(&network, boundary, operator.product); err != nil || network.Prospective.Signature != signature {
			t.Fatalf("operator signature %x, %v; decred %x", network.Prospective.Signature, err, signature)
		}
		if got, err := network.Message(); err != nil || got != message {
			t.Fatalf("message %q, %v; reference %q", got, err, message)
		}
		checkWalletConsentParity(t, random, message, sign, func(original WalletMappingConsent) ([32]byte, error) {
			_, hash, err := VerifyNetworkWalletMappingConsent(t.Context(), original)
			return hash, err
		})
		checkApprovalRefusesChanges(t, random, &network.Prospective, func() error { return network.VerifyProspectiveSignature() })

		delegation := HotkeyNetworkDelegationStatement{
			Domain: domain, UserId: userId, NetworkId: networkId, Hotkey: coldkey, ConsentHeadHash: random.hash(),
			ConsentGeneration: uint64(1 + random.intn(MaxWalletMappingHistory)), Generation: generation, PreviousHash: previousHash,
			Nonce: nonce, IssuedAt: issuedAt, ExpiresAt: issuedAt + 300, FromEpoch: from, ThroughEpoch: through,
		}
		object, signature = parityApprovedStatement(operator, boundary, func(prospective parityRaw) parityRaw {
			return parityObject("schema", "urnetwork-hotkey-network-delegation-v1", "scope", "hotkey-network", "domain", parityDomainObject(domain),
				"user_id", userId, "network_id", networkId, "hotkey", coldkey, "consent_head_hash", delegation.ConsentHeadHash,
				"consent_generation", delegation.ConsentGeneration, "generation", generation, "previous_hash", previousHash, "nonce", nonce,
				"issued_at", issuedAt, "expires_at", issuedAt+300, "from_epoch", from, "through_epoch", through, "prospective", prospective)
		})
		message = "Delegate URnetwork network wallet to hotkey\n" + string(object)
		if err := SignProspectiveHotkeyNetworkDelegation(&delegation, boundary, operator.product); err != nil || delegation.Prospective.Signature != signature {
			t.Fatalf("operator signature %x, %v; decred %x", delegation.Prospective.Signature, err, signature)
		}
		if got, err := delegation.Message(); err != nil || got != message {
			t.Fatalf("message %q, %v; reference %q", got, err, message)
		}
		checkWalletConsentParity(t, random, message, sign, func(original WalletMappingConsent) ([32]byte, error) {
			_, hash, err := VerifyHotkeyNetworkDelegation(t.Context(), original)
			return hash, err
		})
		checkApprovalRefusesChanges(t, random, &delegation.Prospective, func() error { return delegation.VerifyProspectiveSignature() })
	}
}

// The global hotkey mapping carries two signatures of one message, and neither
// key can sign for the other.
func TestParityHotkeyWalletConsent(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds / 3 {
		coldkey, hotkey := random.sr25519Key(t), random.sr25519Key(t)
		generation, previousHash := random.generation()
		from, through := random.interval(0)
		statement := HotkeyWalletMappingStatement{
			Schema: HotkeyWalletMappingConsentSchema, Scope: HotkeyWalletMappingScope,
			Subnet: HotkeyWalletMappingSubnet{ChainID: random.uint(64), GenesisHash: random.hash(), Netuid: uint16(random.uint(16))},
			Hotkey: paritySr25519Public(t, hotkey), Coldkey: paritySr25519Public(t, coldkey), Generation: generation, PreviousHash: previousHash,
			Nonce: random.hash(), IssuedAt: int64(random.uint(63)), FromEpoch: from, ThroughEpoch: through,
		}
		message := "Approve URnetwork hotkey wallet mapping\n" + string(parityObject(
			"schema", "urnetwork-hotkey-wallet-mapping-consent-v1", "scope", "hotkey",
			"subnet", parityObject("chain_id", statement.Subnet.ChainID, "genesis_hash", statement.Subnet.GenesisHash, "netuid", statement.Subnet.Netuid),
			"hotkey", statement.Hotkey, "coldkey", statement.Coldkey, "generation", generation, "previous_hash", previousHash,
			"nonce", statement.Nonce, "issued_at", statement.IssuedAt, "from_epoch", from, "through_epoch", through))
		if got, err := statement.Message(); err != nil || got != message {
			t.Fatalf("message %q, %v; reference %q", got, err, message)
		}
		original := HotkeyWalletMappingConsent{
			Message: message, ColdkeySignature: paritySr25519Sign(t, coldkey, []byte(message)),
			HotkeySignature: paritySr25519Sign(t, hotkey, []byte("<Bytes>"+message+"</Bytes>")),
		}
		want := sha256.Sum256([]byte(parityObject("message", parityRaw(parityEscaped(message)), "coldkey_signature", original.ColdkeySignature,
			"hotkey_signature", original.HotkeySignature)))
		if got, hash, err := VerifyHotkeyWalletMappingConsent(t.Context(), original); err != nil || hash != want || *got != statement {
			t.Fatalf("consent %+v: hash %x, %v; reference %x", original, hash, err, want)
		}
		swapped := original
		swapped.ColdkeySignature, swapped.HotkeySignature = original.HotkeySignature, original.ColdkeySignature
		flippedColdkey, flippedHotkey := original, original
		flippedColdkey.ColdkeySignature = [64]byte(parityFlipped(random, original.ColdkeySignature[:]))
		flippedHotkey.HotkeySignature = [64]byte(parityFlipped(random, original.HotkeySignature[:]))
		for _, changed := range []HotkeyWalletMappingConsent{swapped, flippedColdkey, flippedHotkey} {
			if _, _, err := VerifyHotkeyWalletMappingConsent(t.Context(), changed); !errors.Is(err, ErrWalletMappingIntegrity) {
				t.Fatalf("changed consent %+v: %v", changed, err)
			}
		}
	}
}

// go-schnorrkel, which checks every wallet, against curve25519-voi over any
// message: the same accounts from the same seeds, each library accepting the
// other's signatures, and one verdict on changed ones. The SDK's wallet check
// also takes ed25519 wallets.
func TestParitySubstrateSignatures(t *testing.T) {
	random := parityRandomForTest(t)
	for range parityRounds {
		seed, message := random.hash(), random.bytes(random.intn(400))
		mini, err := schnorrkel.NewMiniSecretKeyFromRaw(seed)
		if err != nil {
			t.Fatal(err)
		}
		reference := parityKeyFromSeed(t, seed)
		public := paritySr25519Public(t, reference)
		if got := mini.Public().Encode(); got != public {
			t.Fatalf("seed %x: go-schnorrkel account %x, curve25519-voi %x", seed, got, public)
		}
		signed, err := mini.ExpandEd25519().Sign(schnorrkel.NewSigningContext([]byte("substrate"), message))
		if err != nil {
			t.Fatal(err)
		}
		for _, signature := range [][64]byte{signed.Encode(), paritySr25519Sign(t, reference, message)} {
			changedKey, changedMessage := [32]byte(parityFlipped(random, public[:])), append(message[:len(message):len(message)], 0)
			changedSignature := [64]byte(parityFlipped(random, signature[:]))
			for _, c := range []struct {
				public    [32]byte
				message   []byte
				signature [64]byte
				valid     bool
			}{
				{public: public, message: message, signature: signature, valid: true},
				{public: changedKey, message: message, signature: signature},
				{public: public, message: changedMessage, signature: signature},
				{public: public, message: message, signature: changedSignature},
			} {
				product := verifyWalletMappingColdkeySignature(c.public, WalletMappingConsent{Message: string(c.message), Signature: c.signature}) == nil
				sdk := sdkprotocol.VerifyWalletSignature(c.public, string(c.message), c.signature[:])
				if want := paritySr25519Verify(t, c.public, c.message, c.signature); product != want || sdk != want || want != c.valid {
					t.Fatalf("key %x message %x signature %x: product %v, sdk %v, curve25519-voi %v", c.public, c.message, c.signature, product, sdk, want)
				}
			}
		}
		key := random.ed25519Key(t)
		for _, text := range []string{string(message), "<Bytes>" + string(message) + "</Bytes>"} {
			checkEd25519Parity(t, random, key, []byte(text), ed25519.Sign(key.product, []byte(text)), func(signature []byte) bool {
				return sdkprotocol.VerifyWalletSignature(key.public, string(message), signature)
			})
		}
	}
}

// A signature made by the Rust schnorrkel, published in sr25519-crust's
// test/ds.cpp and repeated in go-schnorrkel's own tests.
func TestParitySubstratePublishedSignature(t *testing.T) {
	public := [32]byte(parityHex("46ebddef8cd9bb167dc30878d7113b7e168e6f0646beffd77d69d39bad76b47a"))
	signature := [64]byte(parityHex("4e172314444b8f820bb54c22e95076f220ed25373e5c178234aa6c211d292712" +
		"44b947e3ff3418ff6b45fd1df1140c8cbff69fc58ee6dc96df70936a2bb74b82"))
	for message, valid := range map[string]bool{"this is a message": true, "this is a message.": false} {
		reference := paritySr25519Verify(t, public, []byte(message), signature)
		product := verifyWalletMappingColdkeySignature(public, WalletMappingConsent{Message: message, Signature: signature}) == nil
		sdk := sdkprotocol.VerifyWalletSignature(public, message, signature[:])
		if reference != valid || product != valid || sdk != valid {
			t.Fatalf("%q: curve25519-voi %v, product %v, sdk %v; published %v", message, reference, product, sdk, valid)
		}
	}
}

func parityHex(text string) []byte {
	data, err := hex.DecodeString(text)
	if err != nil {
		panic(err)
	}
	return data
}

// Amounts at the ends of the JSON integer range keep every digit.
func TestParityStatementIntegers(t *testing.T) {
	statement := walletMappingTestStatement()
	statement.Coldkey = [32]byte{1}
	statement.Domain.ChainID, statement.Domain.NoID = math.MaxUint64, math.MaxUint64
	statement.Generation, statement.PreviousHash = math.MaxUint64, [32]byte{1}
	statement.FromEpoch, statement.ThroughEpoch = math.MaxUint64-65535, math.MaxUint64
	statement.IssuedAt, statement.ExpiresAt = math.MaxInt64-300, math.MaxInt64
	want := "Approve URnetwork provider wallet mapping\n" + string(parityObject("schema", WalletMappingConsentSchema, "domain", parityDomainObject(statement.Domain),
		"user_id", statement.UserId, "client_id", statement.ClientId, "network_id", statement.NetworkId, "coldkey", statement.Coldkey,
		"generation", parityRaw("18446744073709551615"), "previous_hash", statement.PreviousHash, "nonce", statement.Nonce,
		"issued_at", parityRaw("9223372036854775507"), "expires_at", parityRaw("9223372036854775807"),
		"from_epoch", parityRaw("18446744073709486080"), "through_epoch", parityRaw("18446744073709551615")))
	got, err := statement.Message()
	if err != nil || got != want {
		t.Fatalf("message %q, %v; reference %q", got, err, want)
	}
	if decoded, err := DecodeWalletMappingStatement(want); err != nil || *decoded != statement {
		t.Fatalf("decoded %+v, %v", decoded, err)
	}
}
