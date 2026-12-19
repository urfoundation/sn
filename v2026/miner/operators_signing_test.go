package miner

import (
	"crypto/ecdsa"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/urfoundation/sn/v2026/operatorlist"
)

// Every operator list a miner test serves is signed by this generated key,
// which stands in for the subnet owner's. Nothing here reaches the owner's
// key.
var operatorTestListKey = func() *ecdsa.PrivateKey {
	key, err := crypto.GenerateKey()
	if err != nil {
		panic(err)
	}
	return key
}()

// Each signed list gets a later serial than every list before it, as the
// owner signs them, so a refresher takes each one.
var operatorTestListSerial atomic.Uint64

func init() {
	operatorListSigner = crypto.PubkeyToAddress(operatorTestListKey.PublicKey)
}

// raw with the test key's signature at the next serial, as the list tool
// attaches it, and that serial.
func signOperatorTestList(t testing.TB, raw string) (string, uint64) {
	t.Helper()
	list, err := operatorlist.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	serial := operatorTestListSerial.Add(1)
	signature, err := crypto.Sign(accounts.TextHash([]byte(list.Message(operatorlist.MainnetChainID, operatorlist.MainnetNetuid, serial))), operatorTestListKey)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := operatorlist.WithSignature([]byte(raw), operatorlist.Signature{Serial: serial, Bytes: signature})
	if err != nil {
		t.Fatal(err)
	}
	return string(signed), serial
}
