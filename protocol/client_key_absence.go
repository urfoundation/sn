// Client-key absence (2026-12-21): the operator's signed statement that it
// states no client key for a client named in a validator's decision.
//
// A validator records every actively bound client's own key beside its
// binding, from an operator-signed capture. Any registered hotkey can bind any
// client id, and a client's owner can remove it or rotate its key at any time,
// so a decision can name a client the operator has no signed key statement
// for. Without a signed statement of that absence, one such client left the
// decision with no capture for its binding. An absence statement is that
// capture: it answers the validator's own request (its nonce and decision)
// under the operator root that signs observations, and the client's local key
// is then zero, as for a signed key withdrawal. The shared eligibility rule
// excludes the binding from that decision alone.
//
// The statement discloses nothing the operator's public current key read does
// not already answer: whether the client has a current key. It carries no
// removal or rotation time, no earlier key or generation, and not which cause
// left a current key unstated. The evidence is public by content hash, and no
// reader needs more. It claims nothing about a later decision and grants no
// key.
package protocol

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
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
	// The operator serves a current key for the client but states none for this
	// decision: the client's key was superseded after the decision, the
	// operator holds no signed history for it in the request's domain, or it
	// is another client's child, whose key history is not published.
	ClientKeyAbsenceNotStated = "not-stated"
)

// Fixed-width tags for the signing digest; the JSON spelling is not signed.
// A reader refuses a reason it does not know.
var clientKeyAbsenceReasonCodes = map[string]byte{ClientKeyAbsenceNoCurrentKey: 1, ClientKeyAbsenceNotStated: 2}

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
	if err := errors.Join(self.Domain.Validate(), self.Request.Validate()); err != nil {
		return [32]byte{}, err
	}
	code, known := clientKeyAbsenceReasonCodes[self.Reason]
	if self.Schema != ClientKeyAbsenceObservationSchema || !known || self.ClientID == ([16]byte{}) || self.ClientID != self.Request.ClientID || self.ObservedAt == 0 || self.Signer == (common.Address{}) {
		return [32]byte{}, errors.New("client-key absence statement is incomplete")
	}
	data := append([]byte(ClientKeyAbsenceObservationSchema), 0)
	data = append(data, self.Domain.payload()...)
	data = append(data, self.ClientID[:]...)
	data = append(data, code)
	data = binary.BigEndian.AppendUint64(data, self.ObservedAt)
	data = append(data, self.Request.payload()...)
	data = append(data, self.Signer[:]...)
	return sha256.Sum256(data), nil
}

// The operator-owned signer of observations, as SignClientKeyObservation.
// Failure leaves the input intact.
func SignClientKeyAbsenceObservation(absence *ClientKeyAbsenceObservation, key *ecdsa.PrivateKey) error {
	if absence == nil || !validClientKeyStatementSigner(key) {
		return errors.New("client-key absence signing owner is unavailable")
	}
	owned := *absence
	owned.Schema, owned.Signer = ClientKeyAbsenceObservationSchema, crypto.PubkeyToAddress(key.PublicKey)
	digest, err := owned.Digest()
	if err != nil {
		return err
	}
	signature, err := crypto.Sign(digest[:], key)
	if err != nil {
		return err
	}
	copy(owned.Signature[:], signature)
	*absence = owned
	return nil
}

// A statement check, not an onchain signer verdict.
func (self ClientKeyAbsenceObservation) VerifySignature() error {
	digest, err := self.Digest()
	if err != nil {
		return err
	}
	return verifyClientKeyStatementSignature(digest, self.Signature, self.Signer)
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
	if err := errors.Join(domain.Validate(), request.Validate(), self.VerifySignature()); err != nil {
		return err
	}
	if self.Domain != domain || self.Request != request || self.ClientID != request.ClientID || self.Signer != observationSigner {
		return errors.New("client-key absence differs from the independent request or operator authority")
	}
	return nil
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
	if maximum == 0 || maximum > MaxClientKeyHistoryResponseBytes || len(encoded) == 0 || uint64(len(encoded)) > maximum {
		return response, errors.New("client-key absence response exceeds its independent byte allowance")
	}
	if err := decodeCanonicalClientKeyJSON(encoded, &response); err != nil {
		return ClientKeyAbsenceResponse{}, err
	}
	if len(response.Absence) == 0 || len(response.Absence) > MaxClientKeyEvidenceBytes {
		return ClientKeyAbsenceResponse{}, errors.New("client-key absence response is incomplete or excessive")
	}
	return response, nil
}

// A batch request carries this header, with this value, when its reader takes
// absence members. Without it an operator answers only histories and refuses
// the whole batch when one member has none, as before absences: a reader of an
// earlier version decodes no other member form. An operator of an earlier
// version ignores it.
const (
	ClientKeyObservationMembersHeader    = "X-Ur-Client-Key-Members"
	ClientKeyObservationMembersAbsenceV1 = "absence-v1"
)

// One member of a batch response, exactly one of: a served history with its
// signed observation, or a signed absence.
type ClientKeyObservationMember struct {
	History *ClientKeyHistoryResponse
	Absence *ClientKeyAbsenceResponse
}

// The canonical encoding of each form begins with its own first field, so
// the form is read from that prefix and then decoded strictly.
func DecodeClientKeyObservationMember(encoded []byte, maximum uint64) (ClientKeyObservationMember, error) {
	switch {
	case bytes.HasPrefix(encoded, []byte(`{"history":`)):
		history, err := DecodeClientKeyHistoryResponse(encoded, maximum)
		if err != nil {
			return ClientKeyObservationMember{}, err
		}
		return ClientKeyObservationMember{History: &history}, nil
	case bytes.HasPrefix(encoded, []byte(`{"absence":`)):
		absence, err := DecodeClientKeyAbsenceResponse(encoded, maximum)
		if err != nil {
			return ClientKeyObservationMember{}, err
		}
		return ClientKeyObservationMember{Absence: &absence}, nil
	}
	return ClientKeyObservationMember{}, errors.New("client-key batch member is neither a history nor an absence")
}
