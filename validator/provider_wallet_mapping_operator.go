// The wallet consent histories answer only the operator's monitor, with the
// operator secret, and admitted validators, with their bearer and validator
// class token (owner decision 53, 2026-12-12: "Sign-in like Q1 now"). A
// validator's reader already sends its credentials through the validator api
// transport. The operator's own monitor reads with the operator secret.
package validator

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// The header the operator's api reads the operator secret from.
const walletHistoryOperatorSecretHeader = "X-UR-Operator-Secret"

// A copy of the reader that reads as the operator's monitor: every request to
// the reader's own api origin carries secret. Nothing else gets it, since the
// reader follows no redirect and the secret is attached by origin. The secret
// travels over https only, or to a loopback api address.
func (self *HttpWalletMappingReader) WithOperatorSecret(secret string) (*HttpWalletMappingReader, error) {
	if self == nil || self.client == nil {
		return nil, errors.New("wallet mapping reader is unavailable")
	}
	if !walletHistoryOperatorSecretValid(secret) {
		return nil, errors.New("operator secret is empty or is not a header value")
	}
	origin, err := self.operatorSecretOrigin()
	if err != nil {
		return nil, err
	}
	reader := *self
	client := *self.client
	client.Transport = &walletHistoryOperatorTransport{base: self.client.Transport, scheme: origin.Scheme, host: origin.Host, secret: secret}
	reader.client = &client
	return &reader, nil
}

// Whether the reader's api may be sent the operator secret: over https, or
// to a loopback api address.
func (self *HttpWalletMappingReader) OperatorSecretAllowed() error {
	if self == nil {
		return errors.New("wallet mapping reader is unavailable")
	}
	_, err := self.operatorSecretOrigin()
	return err
}

// The reader's api origin, when it may be sent the operator secret.
func (self *HttpWalletMappingReader) operatorSecretOrigin() (*url.URL, error) {
	origin, err := url.Parse(self.endpoint)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(origin.Scheme, "https") {
		address := net.ParseIP(origin.Hostname())
		if !strings.EqualFold(origin.Scheme, "http") || address == nil || !address.IsLoopback() {
			return nil, errors.New("operator secret is sent over https only, or to a loopback api address")
		}
	}
	return origin, nil
}

// A secret is one line of visible ASCII, as the api compares it.
func walletHistoryOperatorSecretValid(secret string) bool {
	if secret == "" || 4096 < len(secret) {
		return false
	}
	for index := 0; index < len(secret); index++ {
		if secret[index] < 0x21 || 0x7e < secret[index] {
			return false
		}
	}
	return true
}

// Adds the operator secret to requests for one api origin.
type walletHistoryOperatorTransport struct {
	base   http.RoundTripper
	scheme string
	host   string
	secret string
}

// See http.RoundTripper. The request is cloned before its headers change.
func (self *walletHistoryOperatorTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	base := self.base
	if base == nil {
		base = http.DefaultTransport
	}
	if r.URL == nil || !strings.EqualFold(r.URL.Scheme, self.scheme) || !strings.EqualFold(r.URL.Host, self.host) {
		return base.RoundTrip(r)
	}
	clone := r.Clone(r.Context())
	clone.Header.Set(walletHistoryOperatorSecretHeader, self.secret)
	return base.RoundTrip(clone)
}

// Closes the base transport's idle connections, as http.Client asks.
func (self *walletHistoryOperatorTransport) CloseIdleConnections() {
	if closer, ok := self.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
