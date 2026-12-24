// Client-key absence (2026-12-21): the operator's signed statement that a
// client named in a validator's decision has no client key in it.
//
// A validator records every actively bound client's own key beside its
// binding, from an operator-signed capture. A client's owner can remove it or
// rotate its key at any time, while its binding stays active for its epoch, so
// a decision can name a client that has no key in it. An absence statement is
// that binding's capture: it answers the
// validator's own request (its nonce and decision) under the operator root
// that signs observations, and the client's local key is then zero, as for a
// signed key withdrawal. The shared eligibility rule excludes the binding from
// that decision alone.
//
// An absence is never signed for a client whose key of the decision is still
// its current key. A client the operator can't answer for otherwise is unserved
// (client_key_unserved.go), which says that it does have a key.
//
// The statement discloses nothing the operator's public key reads do not
// already answer. It carries no removal or rotation time and no earlier key or
// generation. The evidence is public by content hash, and no reader needs
// more. It claims nothing about a later decision and grants no key.
package protocol

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"

	"github.com/ethereum/go-ethereum/common"
)

const (
	ClientKeyAbsenceObservationSchema = "urnetwork-operator-client-key-absence-v1"
	// The wrapper kind of an absence statement. A reader of an earlier
	// version refuses it by kind before reading its payload.
	ClientKeyAbsenceEvidenceKind = "client-key-absence-v1"
	// The operator serves no current key for the client, publicly or signed:
	// its network removed it, it was deleted, it withdrew its key, or it never
	// registered one. GET /key/<client_id> answers the same.
	ClientKeyAbsenceNoCurrentKey = "no-current-key"
	// The key the client had at the decision was superseded: its current
	// registration was made after the decision, so the key it holds now is not
	// a key of this decision, not even when it is the same key again.
	ClientKeyAbsenceSuperseded = "superseded"
)

// Fixed-width tags for the signing digest; the JSON spelling is not signed.
// A reader refuses a reason it does not know.
var clientKeyAbsenceReasonCodes = map[string]byte{ClientKeyAbsenceNoCurrentKey: 1, ClientKeyAbsenceSuperseded: 2}

// One request-bound statement that the operator states no key for the client.
// ObservedAt is unix seconds of the operator's clock.
type ClientKeyAbsenceObservation struct {
	Schema     string                      `json:"schema"`
	Domain     ClientKeyHistoryDomain      `json:"domain"`
	ClientID   [16]byte                    `json:"client_id"`
	Reason     string                      `json:"reason"`
	ObservedAt uint64                      `json:"observed_at"`
	Request    ClientKeyObservationRequest `json:"request"`
	Signer     common.Address              `json:"signer"`
	Signature  [65]byte                    `json:"signature"`
}

// Whether the statement says that a current key read finds no key.
func (self ClientKeyAbsenceObservation) NoCurrentKey() bool {
	return self.Reason == ClientKeyAbsenceNoCurrentKey
}

// Signs a request-bound absence, not an arbitrary caller-supplied message.
func (self ClientKeyAbsenceObservation) Digest() ([32]byte, error) {
	return clientKeyOutcomeStatement(self).digest(ClientKeyAbsenceObservationSchema, clientKeyAbsenceReasonCodes)
}

// The operator-owned signer of observations, as SignClientKeyObservation.
// Failure leaves the input intact.
func SignClientKeyAbsenceObservation(absence *ClientKeyAbsenceObservation, key *ecdsa.PrivateKey) error {
	if absence == nil {
		return errors.New("client-key absence signing owner is unavailable")
	}
	signed, err := clientKeyOutcomeStatement(*absence).sign(ClientKeyAbsenceObservationSchema, clientKeyAbsenceReasonCodes, key)
	if err != nil {
		return err
	}
	*absence = ClientKeyAbsenceObservation(signed)
	return nil
}

// A statement check, not an onchain signer verdict.
func (self ClientKeyAbsenceObservation) VerifySignature() error {
	return clientKeyOutcomeStatement(self).verifySignature(ClientKeyAbsenceObservationSchema, clientKeyAbsenceReasonCodes)
}

// The complete canonical signed bytes, which content custody covers.
func (self ClientKeyAbsenceObservation) Bytes() ([]byte, error) {
	if err := self.VerifySignature(); err != nil {
		return nil, err
	}
	return json.Marshal(self)
}

// The signer must come from the independently pinned operator version at the
// request's decision boundary, as an observation's does.
func (self ClientKeyAbsenceObservation) Verify(domain ClientKeyHistoryDomain, request ClientKeyObservationRequest, observationSigner common.Address) error {
	if err := self.VerifySignature(); err != nil {
		return err
	}
	return clientKeyOutcomeStatement(self).answers(domain, request, observationSigner)
}

// Failure never returns a partially decoded, valid-looking statement.
func DecodeClientKeyAbsenceObservation(encoded []byte) (ClientKeyAbsenceObservation, error) {
	var absence ClientKeyAbsenceObservation
	if err := decodeClientKeyStatement(encoded, &absence); err != nil {
		return ClientKeyAbsenceObservation{}, err
	}
	if err := absence.VerifySignature(); err != nil {
		return ClientKeyAbsenceObservation{}, err
	}
	return absence, nil
}

// One capture of an absent client: its sealed absence statement alone. A
// served history never accompanies it, so a reader of an earlier version,
// which requires a history, refuses it.
type ClientKeyAbsenceResponse struct {
	Absence []byte `json:"absence"`
}

// The canonical bounded body of one absence capture.
func DecodeClientKeyAbsenceResponse(encoded []byte, maximum uint64) (ClientKeyAbsenceResponse, error) {
	var response ClientKeyAbsenceResponse
	if err := decodeClientKeyOutcomeResponse(encoded, maximum, &response); err != nil {
		return ClientKeyAbsenceResponse{}, err
	}
	if len(response.Absence) == 0 || len(response.Absence) > MaxClientKeyEvidenceBytes {
		return ClientKeyAbsenceResponse{}, errors.New("client-key absence response is incomplete or excessive")
	}
	return response, nil
}
