// A websocket client's response limit is its own: neither the smaller limit on
// a server's requests nor an unbounded read.
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// One real websocket peer answers every call with a string of the wanted
// length, so the whole frame is that long plus its envelope.
func newWebsocketResponseTestClient(t *testing.T, length func(method string) int) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := (&websocket.Upgrader{}).Upgrade(writer, request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		for {
			var call jsonrpcMessage
			if err := connection.ReadJSON(&call); err != nil {
				return
			}
			result, err := json.Marshal(strings.Repeat("0", length(call.Method)))
			if err != nil {
				t.Error(err)
				return
			}
			if err := connection.WriteJSON(&jsonrpcMessage{Version: vsn, ID: call.ID, Result: result}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := DialWebsocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

// A block with a runtime upgrade answers with 5,278,548 bytes, more than the
// 5 MiB a server accepts as a request. The client reads it, and the connection
// goes on.
func TestWebsocketClientReadsRuntimeUpgradeBlock(t *testing.T) {
	const upgrade = 5_278_548
	client := newWebsocketResponseTestClient(t, func(method string) int {
		if method == "large" {
			return upgrade
		}
		return 8
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, method := range []string{"small", "large", "large", "small"} {
		want := 8
		if method == "large" {
			want = upgrade
		}
		var result string
		if err := client.CallContext(ctx, &result, method); err != nil || len(result) != want {
			t.Fatalf("%s response: %d of %d bytes: %v", method, len(result), want, err)
		}
	}
}

// The limit is finite: one byte over it is refused with nothing published.
func TestWebsocketClientResponseLimitIsFinite(t *testing.T) {
	envelope := len(`{"jsonrpc":"2.0","id":1,"result":""}` + "\n")
	for _, over := range []int{0, 1} {
		client := newWebsocketResponseTestClient(t, func(string) int { return int(maximumWebsocketResponseBytes) - envelope + over })
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		var result string
		err := client.CallContext(ctx, &result, "limit")
		cancel()
		if over == 0 && (err != nil || len(result) != int(maximumWebsocketResponseBytes)-envelope) {
			t.Fatalf("a response of exactly the limit was refused: %d bytes: %v", len(result), err)
		}
		if over == 1 && (!errors.Is(err, websocket.ErrReadLimit) || result != "") {
			t.Fatalf("a response over the limit was published: %d bytes: %v", len(result), err)
		}
	}
}

// What a server accepts from its clients is unchanged.
func TestWebsocketServerRequestLimitUnchanged(t *testing.T) {
	peer := httptest.NewServer(NewServer().WebsocketHandler([]string{"*"}))
	t.Cleanup(peer.Close)
	connection, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(peer.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(30 * time.Second))
	_ = connection.WriteMessage(websocket.TextMessage, []byte(strings.Repeat(" ", maxRequestContentLength+1)))
	if _, _, err := connection.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		t.Fatalf("a server accepted a request over its limit: %v", err)
	}
}
