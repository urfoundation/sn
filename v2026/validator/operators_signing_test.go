package validator

import (
	"crypto/ecdsa"
	"testing"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urfoundation/sn/v2026/operatorlist"
)

// Every operator list a validator test serves is signed by this generated key,
// which stands in for the subnet owner's. Nothing here reaches the owner's
// key.
var operatorTestListKey = func() *ecdsa.PrivateKey {
	key, err := crypto.GenerateKey()
	if err != nil {
		panic(err)
	}
	return key
}()

func init() {
	operatorListSigner = crypto.PubkeyToAddress(operatorTestListKey.PublicKey)
}

// raw with the test key's signature at serial, as the list tool attaches it.
func signOperatorTestList(t testing.TB, raw string, serial uint64) string {
	t.Helper()
	list, err := operatorlist.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	signature, err := crypto.Sign(accounts.TextHash([]byte(list.Message(operatorlist.MainnetChainID, operatorlist.MainnetNetuid, serial))), operatorTestListKey)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := operatorlist.WithSignature([]byte(raw), operatorlist.Signature{Serial: serial, Bytes: signature})
	if err != nil {
		t.Fatal(err)
	}
	return string(signed)
}
