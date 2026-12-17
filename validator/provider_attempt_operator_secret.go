//go:build linux || darwin

// Once an operator closes the reads of its attempt objects, its api answers
// them only to its own monitor, with the operator secret, and to admitted
// validators (owner decisions 51 and 55, 2026-12-12). The operator's own
// readers, such as the economic monitor, send the secret, and only to the
// origins they are configured with.
package validator

import (
	"errors"
)

// A copy of the source whose attempt reads of the configured origins carry
// the operator secret, as the operator's own monitor reads them. Reads of
// every other origin carry nothing; a reader follows no redirect.
func (self *ProviderAttemptAuthoritySource) WithOperatorSecret(secret string, origins []string) (*ProviderAttemptAuthoritySource, error) {
	if self == nil {
		return nil, errors.New("provider attempt source is unavailable")
	}
	if !operatorSecretValid(secret) {
		return nil, errors.New("operator secret is empty or is not a header value")
	}
	configured, err := operatorSecretOrigins(origins)
	if err != nil {
		return nil, err
	}
	source := *self
	source.operatorSecret, source.operatorOrigins = secret, configured
	return &source, nil
}

// Whether origins may be configured to receive the operator secret: bare
// https origins, or http to a loopback address; at least one, each once.
func ProviderAttemptOperatorOriginsAllowed(origins []string) error {
	_, err := operatorSecretOrigins(origins)
	return err
}

// An origin's attempt reader. A configured origin's carries the operator
// secret (WithOperatorSecret).
func (self *ProviderAttemptAuthoritySource) attemptReader(origin string, bounds AttemptCutV2Bounds, metadataBytes uint64) (*HTTPAttemptStreamV2Reader, error) {
	reader, err := newHttpAttemptStreamV2Reader(origin, bounds, metadataBytes)
	if err != nil || self.operatorSecret == "" || !self.operatorOrigins[operatorSecretOriginKey(&reader.endpoint)] {
		return reader, err
	}
	return reader.withOperatorSecret(self.operatorSecret)
}

// A copy of the reader whose requests carry the operator secret. Its origin
// must be allowed to receive it (operatorSecretOriginAllowed).
func (self *HTTPAttemptStreamV2Reader) withOperatorSecret(secret string) (*HTTPAttemptStreamV2Reader, error) {
	if self == nil || self.client == nil {
		return nil, errors.New("attempt stream reader is unavailable")
	}
	if !operatorSecretValid(secret) {
		return nil, errors.New("operator secret is empty or is not a header value")
	}
	if err := operatorSecretOriginAllowed(&self.endpoint); err != nil {
		return nil, err
	}
	reader := *self
	client := *self.client
	client.Transport = &operatorSecretTransport{base: self.client.Transport, scheme: self.endpoint.Scheme, host: self.endpoint.Host, secret: secret}
	reader.client = &client
	return &reader, nil
}
