// Client-key absence (2026-12-21): the operator's signed statement that a
// client named in a validator's decision has no current key at the operator.
//
// A validator records every actively bound client's own key beside its
// binding, from an operator-signed capture. A client its network removed, or
// one deleted since, keeps its signed history at the operator, but the
// operator serves no current key for it, publicly or signed. Without a signed
// statement of that absence, one removed bound client left a decision with no
// capture for its binding. An absence statement is that capture: it answers
// the validator's own request (its nonce and decision) under the operator root
// that signs observations, and the client's local key is then zero, as for a
// signed key withdrawal. The shared eligibility rule excludes the binding.
//
// The statement names, for replay and audit, the last signed generation the
// operator holds for the client in the request's domain and its content hash
// (zero when none is held), when the client was removed (zero when unknown),
// and when the operator observed the absence. It claims nothing about any key
// registered after its decision and grants no key.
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
	// The client's network removed it: the client is inactive, and its signed
	// history, when it has one, is kept.
	ClientKeyAbsenceRemoved = "removed"
	// The client was deleted, or reaped after its removal: its history is
	// retired, and may since have passed its retention.
	ClientKeyAbsenceRetired = "retired"
)

// Fixed-width tags for the signing digest; the JSON spelling is not signed.
var clientKeyAbsenceReasonCodes = map[string]byte{ClientKeyAbsenceRemoved: 1, ClientKeyAbsenceRetired: 2}

// One request-bound statement that the client has no current key at the
// operator. Times are unix seconds of the operator's clock.
type ClientKeyAbsenceObservation struct {
	Schema               string                      `json:"schema"`
	Domain               ClientKeyHistoryDomain      `json:"domain"`
	ClientID             [16]byte                    `json:"client_id"`
	Reason               string                      `json:"reason"`
	LastGeneration       uint64                      `json:"last_generation"`
	LastRegistrationHash [32]byte                    `json:"last_registration_hash"`
	RemovedAt            uint64                      `json:"removed_at"`
	ObservedAt           uint64                      `json:"observed_at"`
	Request              ClientKeyObservationRequest `json:"request"`
	Signer               common.Address              `json:"signer"`
	Signature            [65]byte                    `json:"signature"`
}

// Signs a request-bound absence, not an arbitrary caller-supplied message.
// A generation and its content hash are named together or not at all, and the
// removal cannot follow the observation.
func (self ClientKeyAbsenceObservation) Digest() ([32]byte, error) {
	if err := errors.Join(self.Domain.Validate(), self.Request.Validate()); err != nil {
		return [32]byte{}, err
	}
	code, known := clientKeyAbsenceReasonCodes[self.Reason]
	if self.Schema != ClientKeyAbsenceObservationSchema || !known || self.ClientID == ([16]byte{}) || self.ClientID != self.Request.ClientID || (self.LastGeneration == 0) != (self.LastRegistrationHash == ([32]byte{})) || self.ObservedAt == 0 || self.RemovedAt > self.ObservedAt || self.Signer == (common.Address{}) {
		return [32]byte{}, errors.New("client-key absence statement is incomplete")
	}
	data := append([]byte(ClientKeyAbsenceObservationSchema), 0)
	data = append(data, self.Domain.payload()...)
	data = append(data, self.ClientID[:]...)
	data = append(data, code)
	data = binary.BigEndian.AppendUint64(data, self.LastGeneration)
	data = append(data, self.LastRegistrationHash[:]...)
	data = binary.BigEndian.AppendUint64(data, self.RemovedAt)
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

// Per-member refusals of a batch. Each is final for the member's decision: a
// retry of the same decision is refused the same way. A refusal is transport
// status, never evidence, and is not retained.
const (
	// The client is another client's child, whose key history is not
	// published (owner, 2026-12-12).
	ClientKeyRefusalUnpublished = "unpublished"
	// The operator serves a current key for the client but holds no complete
	// signed history for it in the requested domain.
	ClientKeyRefusalUnservable = "unservable"
	// The client's current signed head was registered after the decision.
	ClientKeyRefusalFollowsDecision = "follows_decision"
)

// One refused member of a batch response.
type ClientKeyObservationRefusal struct {
	Refused string `json:"refused"`
}

// Refusal codes a reader accepts; any other is a malformed response.
func validClientKeyObservationRefusal(code string) bool {
	return code == ClientKeyRefusalUnpublished || code == ClientKeyRefusalUnservable || code == ClientKeyRefusalFollowsDecision
}

// One member of a batch response, exactly one of: a served history with its
// signed observation, a signed absence, or a refusal.
type ClientKeyObservationMember struct {
	History *ClientKeyHistoryResponse
	Absence *ClientKeyAbsenceResponse
	Refused string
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
	case bytes.HasPrefix(encoded, []byte(`{"refused":`)):
		var refusal ClientKeyObservationRefusal
		if maximum == 0 || len(encoded) == 0 || uint64(len(encoded)) > maximum {
			return ClientKeyObservationMember{}, errors.New("client-key refusal exceeds its independent byte allowance")
		}
		if err := decodeCanonicalClientKeyJSON(encoded, &refusal); err != nil {
			return ClientKeyObservationMember{}, err
		}
		if !validClientKeyObservationRefusal(refusal.Refused) {
			return ClientKeyObservationMember{}, errors.New("client-key refusal code is unknown")
		}
		return ClientKeyObservationMember{Refused: refusal.Refused}, nil
	}
	return ClientKeyObservationMember{}, errors.New("client-key batch member is neither a history, an absence nor a refusal")
}
