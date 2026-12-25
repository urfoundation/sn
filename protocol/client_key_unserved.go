// Unserved client keys (2026-12-21): the operator's signed statement that a
// client named in a validator's decision has a current key, and that the
// operator can't answer for it with a signed history.
//
// It is not an absence (client_key_absence.go): the client did nothing to its
// key, and GET /key/<client_id> still answers it. The validator has no signed
// key to count the client's evidence for, so the client's local key is zero for
// that decision as for an absence, under a reason of its own. It answers the
// validator's own request, claims nothing about a later decision and grants no
// key.
package protocol

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"

	"github.com/ethereum/go-ethereum/common"
)

const (
	ClientKeyUnservedObservationSchema = "urnetwork-operator-client-key-unserved-v1"
	// The wrapper kind of an unserved statement.
	ClientKeyUnservedEvidenceKind = "client-key-unserved-v1"
	// The client's signed history is larger than a batch of its own carries. A
	// history is never truncated. An operator states it only in answer to a
	// batch of this one client: beside other clients it is a crowded member.
	ClientKeyUnservedHistoryTooLarge = "history-too-large"
	// The operator serves no signed history for the client in the request's
	// domain, as GET /key/<client_id>/history answers.
	ClientKeyUnservedNoServedHistory = "no-served-history"
)

var clientKeyUnservedReasonCodes = map[string]byte{ClientKeyUnservedHistoryTooLarge: 1, ClientKeyUnservedNoServedHistory: 2}

// One request-bound statement that the client's key is not served. ObservedAt
// is unix seconds of the operator's clock.
type ClientKeyUnservedObservation struct {
	Schema     string                      `json:"schema"`
	Domain     ClientKeyHistoryDomain      `json:"domain"`
	ClientID   [16]byte                    `json:"client_id"`
	Reason     string                      `json:"reason"`
	ObservedAt uint64                      `json:"observed_at"`
	Request    ClientKeyObservationRequest `json:"request"`
	Signer     common.Address              `json:"signer"`
	Signature  [65]byte                    `json:"signature"`
}

func (self ClientKeyUnservedObservation) Digest() ([32]byte, error) {
	return clientKeyOutcomeStatement(self).digest(ClientKeyUnservedObservationSchema, clientKeyUnservedReasonCodes)
}

// The operator-owned signer of observations. Failure leaves the input intact.
func SignClientKeyUnservedObservation(unserved *ClientKeyUnservedObservation, key *ecdsa.PrivateKey) error {
	if unserved == nil {
		return errors.New("client-key unserved signing owner is unavailable")
	}
	signed, err := clientKeyOutcomeStatement(*unserved).sign(ClientKeyUnservedObservationSchema, clientKeyUnservedReasonCodes, key)
	if err != nil {
		return err
	}
	*unserved = ClientKeyUnservedObservation(signed)
	return nil
}

// A statement check, not an onchain signer verdict.
func (self ClientKeyUnservedObservation) VerifySignature() error {
	return clientKeyOutcomeStatement(self).verifySignature(ClientKeyUnservedObservationSchema, clientKeyUnservedReasonCodes)
}

// The complete canonical signed bytes, which content custody covers.
func (self ClientKeyUnservedObservation) Bytes() ([]byte, error) {
	if err := self.VerifySignature(); err != nil {
		return nil, err
	}
	return json.Marshal(self)
}

// The signer must come from the independently pinned operator version at the
// request's decision boundary, as an observation's does.
func (self ClientKeyUnservedObservation) Verify(domain ClientKeyHistoryDomain, request ClientKeyObservationRequest, observationSigner common.Address) error {
	if err := self.VerifySignature(); err != nil {
		return err
	}
	return clientKeyOutcomeStatement(self).answers(domain, request, observationSigner)
}

// Failure never returns a partially decoded, valid-looking statement.
func DecodeClientKeyUnservedObservation(encoded []byte) (ClientKeyUnservedObservation, error) {
	var unserved ClientKeyUnservedObservation
	if err := decodeClientKeyStatement(encoded, &unserved); err != nil {
		return ClientKeyUnservedObservation{}, err
	}
	if err := unserved.VerifySignature(); err != nil {
		return ClientKeyUnservedObservation{}, err
	}
	return unserved, nil
}

// One capture of an unserved client: its sealed statement alone.
type ClientKeyUnservedResponse struct {
	Unserved []byte `json:"unserved"`
}

// The canonical bounded body of one unserved capture.
func DecodeClientKeyUnservedResponse(encoded []byte, maximum uint64) (ClientKeyUnservedResponse, error) {
	var response ClientKeyUnservedResponse
	if err := decodeClientKeyOutcomeResponse(encoded, maximum, &response); err != nil {
		return ClientKeyUnservedResponse{}, err
	}
	if len(response.Unserved) == 0 || len(response.Unserved) > MaxClientKeyEvidenceBytes {
		return ClientKeyUnservedResponse{}, errors.New("client-key unserved response is incomplete or excessive")
	}
	return response, nil
}
