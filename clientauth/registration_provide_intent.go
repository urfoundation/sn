package clientauth

// A new provider registration declares provide intent (provider_key.go). An
// api from before the declaration refuses a request that carries it. Until the
// api runs a server that accepts it, the registration falls back to the
// request without it, the request every earlier provider registration sent.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// The text of the api router's 400 for a request body its decoder refuses
// (router.InvalidRequestBodyMessage). http.Error adds a trailing newline.
const invalidRequestBodyMessage = "Invalid request body."

// The deepest wrapping of a refusal that provideIntentRefusedByOlderApi reads.
// The sdk returns the transport's reply itself (api_client_registration.go).
const provideIntentRefusalMaxDepth = 16

// Whether err is an api's refusal of a versioned registration because the
// request declares provide_intent. Server c5aff331d, and every server before
// 05e6ec401, decodes the request with only the exact names schema,
// registration_id, scope_sha256, description and device_spec. Its router
// answers a body the decoder refuses with 400 and the fixed text "Invalid
// request body.", before it authenticates the request, takes the registration
// lock or reads a binding, so the refused request binds nothing. Every leaf of
// err must be that reply. Any other status or body, and a joined transient or
// hard sibling, is not this refusal.
func provideIntentRefusedByOlderApi(err error) bool {
	return provideIntentRefusedByOlderApiCause(err, 0)
}

func provideIntentRefusedByOlderApiCause(err error, depth int) bool {
	if err == nil || provideIntentRefusalMaxDepth < depth {
		return false
	}
	switch cause := err.(type) {
	case *connect.HttpStatusError:
		return cause != nil && cause.StatusCode == http.StatusBadRequest && string(bytes.TrimSpace(cause.Body)) == invalidRequestBodyMessage
	case interface{ Unwrap() []error }:
		causes := cause.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !provideIntentRefusedByOlderApiCause(cause, depth+1) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		return provideIntentRefusedByOlderApiCause(cause.Unwrap(), depth+1)
	}
	return false
}

// Sends the registration of record once more without provide intent, after an
// api from before the declaration refused it (provideIntentRefusedByOlderApi).
// The registration id and scope stay the same: the refused request bound
// neither. The record names the request without the declaration durably
// before it is sent, so a reply lost after it is replayed with its exact bytes,
// and the request an api binds is always the record's. The first-send anchor
// keeps naming the declared request (registrationOperationAnchorMatches). A
// completed refusal of the request binds nothing either, so the record then
// declares provide intent again, and the next attempt sends that first.
func registerWithoutProvideIntent(ctx context.Context, api *sdk.Api, owner *registrationStore, recordName string, record *registrationRecord) (*sdk.RegisterNetworkClientResult, error) {
	write := func() error {
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		return owner.write(recordName, raw)
	}
	record.Request.ProvideIntent = false
	if err := write(); err != nil {
		return nil, err
	}
	if err := owner.check(); err != nil {
		return nil, err
	}
	result, err := api.RegisterNetworkClientSyncWithContext(ctx, &record.Request)
	if err == nil && result.Error != nil {
		record.Request.ProvideIntent = true
		if writeErr := write(); writeErr != nil {
			return nil, errors.Join(&RegistrationRefusedError{Code: result.Error.Code}, writeErr)
		}
	}
	return result, err
}

// Whether anchor is the first-send anchor of record: the anchor of its request,
// or, for a provider record that does not declare provide intent, the anchor
// of the same request declaring it. A registration drops the declaration only
// after an api from before it refused the declared request, which binds
// nothing (registerWithoutProvideIntent).
func registrationOperationAnchorMatches(record *registrationRecord, anchor []byte) (bool, error) {
	expected, err := registrationOperationAnchor(record)
	if err != nil {
		return false, err
	}
	if bytes.Equal(anchor, expected) {
		return true, nil
	}
	if record.Scope.ClientRole != providerClientRole || record.Request.ProvideIntent {
		return false, nil
	}
	declared := *record
	declared.Request.ProvideIntent = true
	expected, err = registrationOperationAnchor(&declared)
	if err != nil {
		return false, err
	}
	return bytes.Equal(anchor, expected), nil
}
