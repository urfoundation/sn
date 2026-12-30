// A vote whose transaction is still open is looked for in every block since it
// was prepared, and one of those blocks can carry a runtime upgrade.
package crv4

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gsrpc "github.com/centrifuge/go-substrate-rpc-client/v4"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/blake2b"
)

// The block with the new runtime answers with more than 5 MiB over a real
// websocket. The scan reads it, proves the vote absent from it, and finds the
// vote in a later block.
func TestReceiptScanPassesRuntimeUpgradeBlockOverWebsocket(t *testing.T) {
	upgrade := make([]byte, 2_635_383)
	upgrade[0] = 4
	vote := []byte("synthetic vote")
	fixture := newReceiptScanTestFixture(t, [][][]byte{{{4, 0}}, {{4, 1}, upgrade}, nil, {vote}}, 1)
	if size := len(fixture.bodies[6]); size <= 5*1024*1024 {
		t.Fatalf("the upgrade block has only %d bytes", size)
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := (&websocket.Upgrader{}).Upgrade(writer, request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		for {
			var input chainContextRPCRequest
			if err := connection.ReadJSON(&input); err != nil {
				return
			}
			param := ""
			if len(input.Params) == 1 {
				param = strings.Trim(string(input.Params[0]), "\"")
			}
			var result any
			for number, hash := range fixture.hashes {
				switch {
				case input.Method == "chain_getFinalizedHead" && number == fixture.through:
					result = hash.Hex()
				case input.Method == "chain_getBlockHash" && param == fmt.Sprint(number):
					result = hash.Hex()
				case input.Method == "chain_getHeader" && param == hash.Hex():
					result = receiptTestHeaderWire(fixture.headers[number])
				case input.Method == "chain_getBlock" && param == hash.Hex():
					result = fixture.bodies[number]
				}
			}
			if err := connection.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": input.ID, "result": result}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	client, err := dialContextSubstrateClient(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	chain := &Chain{API: &gsrpc.SubstrateAPI{Client: client}}

	scan, err := chain.ScanFinalizedExtrinsicRange(t.Context(), types.Hash(blake2b.Sum256(vote)), FinalizedExtrinsicScanRange{First: 5, MaximumBlocks: 3})
	if err != nil {
		t.Fatalf("the scan stopped at the runtime upgrade: %v", err)
	}
	number, hash, absent := scan.AbsenceBoundary()
	if !absent || number != 7 || hash != fixture.hashes[7] {
		t.Fatalf("the scan covered %d", number)
	}
	scan, err = chain.ScanFinalizedExtrinsicRange(t.Context(), types.Hash(blake2b.Sum256(vote)), FinalizedExtrinsicScanRange{First: 8, PreviousHash: hash, MaximumBlocks: 1})
	if err != nil || scan.Receipt() == nil || scan.Receipt().BlockNumber != 8 {
		t.Fatalf("the vote after the upgrade was not found: %v", err)
	}
}
