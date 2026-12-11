package runtimeupgrade

// Read-only JSON-RPC over HTTP(S). A subtensor node serves HTTP on the same
// port as its websocket, so ws:// and wss:// endpoints are read as http:// and
// https://. Nothing here signs or submits.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/blake2b"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"github.com/centrifuge/go-substrate-rpc-client/v4/xxhash"
)

// A block with a runtime in its call is about 7 MB of hex.
const maxResponseBytes = 64 << 20

// Keys per state_getKeysPaged page, and the pages one listing may read.
const keysPerPage = 1000
const maxKeyPages = 16

type caller interface {
	call(ctx context.Context, result any, method string, params ...any) error
}

type httpCaller struct {
	url     string
	client  *http.Client
	timeout time.Duration
}

// A block whose extrinsic carries a runtime, or the runtime's metadata, can be
// megabytes from a slow public endpoint (502's first approval: 6.6 MB of hex
// in 271 s from entrypoint-finney); those two reads get this many times the
// request timeout.
const largeReadTimeoutFactor = 10

func newHTTPCaller(endpoint string, timeout time.Duration) (*httpCaller, error) {
	url := endpoint
	switch {
	case strings.HasPrefix(url, "wss://"):
		url = "https://" + strings.TrimPrefix(url, "wss://")
	case strings.HasPrefix(url, "ws://"):
		url = "http://" + strings.TrimPrefix(url, "ws://")
	case strings.HasPrefix(url, "https://"), strings.HasPrefix(url, "http://"):
	default:
		return nil, fmt.Errorf("endpoint %q is not ws, wss, http or https", endpoint)
	}
	return &httpCaller{url: url, client: &http.Client{}, timeout: timeout}, nil
}

type rpcReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (self *httpCaller) call(ctx context.Context, result any, method string, params ...any) error {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	timeout := self.timeout
	if method == "chain_getBlock" || method == "state_getMetadata" {
		timeout *= largeReadTimeoutFactor
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, self.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := self.client.Do(request)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if len(raw) > maxResponseBytes {
		return fmt.Errorf("%s: reply is larger than %d bytes", method, maxResponseBytes)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: http status %d", method, response.StatusCode)
	}
	var reply rpcReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if reply.Error != nil {
		return fmt.Errorf("%s: rpc error %d: %s", method, reply.Error.Code, reply.Error.Message)
	}
	return json.Unmarshal(reply.Result, result)
}

func twox128(data []byte) []byte {
	return xxhash.New128(data).Sum(nil)
}

// The storage key of an item, then each given key part hashed by the item's
// own hashers. Fewer parts than hashers give a prefix for listing.
func storageKey(entry storageEntry, parts ...[]byte) ([]byte, error) {
	if len(parts) > len(entry.hashers) {
		return nil, fmt.Errorf("%s.%s takes %d key parts", entry.prefix, entry.name, len(entry.hashers))
	}
	key := append(twox128([]byte(entry.prefix)), twox128([]byte(entry.name))...)
	for index, part := range parts {
		hashed, err := hashPart(entry.hashers[index], part)
		if err != nil {
			return nil, err
		}
		key = append(key, hashed...)
	}
	return key, nil
}

func hashPart(hasher types.StorageHasherV10, data []byte) ([]byte, error) {
	switch {
	case hasher.IsIdentity:
		return append([]byte{}, data...), nil
	case hasher.IsTwox64Concat:
		return append(xxhash.New64(data).Sum(nil), data...), nil
	case hasher.IsBlake2_128Concat:
		digest, err := blake2b.New(16, nil)
		if err != nil {
			return nil, err
		}
		digest.Write(data)
		return append(digest.Sum(nil), data...), nil
	case hasher.IsTwox128:
		return twox128(data), nil
	case hasher.IsBlake2_256:
		digest := blake2b.Sum256(data)
		return digest[:], nil
	default:
		return nil, errors.New("storage hasher is not supported")
	}
}

func decodeHex(text string) ([]byte, error) {
	if !strings.HasPrefix(text, "0x") {
		return nil, errors.New("hex value lacks its 0x prefix")
	}
	return codec.HexDecodeString(text)
}

func encodeHex(raw []byte) string {
	return codec.HexEncodeToString(raw)
}
