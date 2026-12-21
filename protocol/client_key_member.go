// The members of a batch response, one result for each client, and what the
// signed results other than a history share.
package protocol

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// A batch request carries this header, with this value, when its reader takes
// every member form below. Without it an operator answers only histories and
// refuses the whole batch when one member has none, as before: a reader of an
// earlier version decodes no other form. An operator of an earlier version
// ignores it.
const (
	ClientKeyObservationMembersHeader = "X-Ur-Client-Key-Members"
	ClientKeyObservationMembersV1     = "v1"
)

// The whole body of a crowded member. It is a transport answer, as the 413 of
// a census too large for one batch is, and never an observation: the reader
// asks again for that client in a batch of its own, under the same request.
const ClientKeyObservationCrowdedMember = `{"crowded":true}`

// One member of a batch response, exactly one of: a served history with its
// signed observation, a signed absence, a signed unserved statement, or
// crowded.
type ClientKeyObservationMember struct {
	History  *ClientKeyHistoryResponse
	Absence  *ClientKeyAbsenceResponse
	Unserved *ClientKeyUnservedResponse
	// the client's history does not fit beside the batch's other histories
	Crowded bool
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
	case bytes.HasPrefix(encoded, []byte(`{"unserved":`)):
		unserved, err := DecodeClientKeyUnservedResponse(encoded, maximum)
		if err != nil {
			return ClientKeyObservationMember{}, err
		}
		return ClientKeyObservationMember{Unserved: &unserved}, nil
	case IsClientKeyObservationCrowdedMember(encoded):
		return ClientKeyObservationMember{Crowded: true}, nil
	}
	return ClientKeyObservationMember{}, errors.New("client-key batch member has no known form")
}

func IsClientKeyObservationCrowdedMember(encoded []byte) bool {
	return string(encoded) == ClientKeyObservationCrowdedMember
}

func decodeClientKeyOutcomeResponse(encoded []byte, maximum uint64, response any) error {
	if maximum == 0 || maximum > MaxClientKeyHistoryResponseBytes || len(encoded) == 0 || uint64(len(encoded)) > maximum {
		return errors.New("client-key response exceeds its independent byte allowance")
	}
	return decodeCanonicalClientKeyJSON(encoded, response)
}

// The fields an absence and an unserved statement both sign. Each has its own
// schema and reasons, so neither statement ever verifies as the other.
type clientKeyOutcomeStatement struct {
	Schema     string                      `json:"schema"`
	Domain     ClientKeyHistoryDomain      `json:"domain"`
	ClientID   [16]byte                    `json:"client_id"`
	Reason     string                      `json:"reason"`
	ObservedAt uint64                      `json:"observed_at"`
	Request    ClientKeyObservationRequest `json:"request"`
	Signer     common.Address              `json:"signer"`
	Signature  [65]byte                    `json:"signature"`
}

// reasonCodes are fixed-width tags for the digest; the JSON spelling is not
// signed. A reader refuses a reason it does not know.
func (self clientKeyOutcomeStatement) digest(schema string, reasonCodes map[string]byte) ([32]byte, error) {
	if err := errors.Join(self.Domain.Validate(), self.Request.Validate()); err != nil {
		return [32]byte{}, err
	}
	code, known := reasonCodes[self.Reason]
	if self.Schema != schema || !known || self.ClientID == ([16]byte{}) || self.ClientID != self.Request.ClientID || self.ObservedAt == 0 || self.Signer == (common.Address{}) {
		return [32]byte{}, errors.New("client-key statement is incomplete")
	}
	data := append([]byte(schema), 0)
	data = append(data, self.Domain.payload()...)
	data = append(data, self.ClientID[:]...)
	data = append(data, code)
	data = binary.BigEndian.AppendUint64(data, self.ObservedAt)
	data = append(data, self.Request.payload()...)
	data = append(data, self.Signer[:]...)
	return sha256.Sum256(data), nil
}

func (self clientKeyOutcomeStatement) sign(schema string, reasonCodes map[string]byte, key *ecdsa.PrivateKey) (clientKeyOutcomeStatement, error) {
	if !validClientKeyStatementSigner(key) {
		return clientKeyOutcomeStatement{}, errors.New("client-key statement signing owner is unavailable")
	}
	self.Schema, self.Signer = schema, crypto.PubkeyToAddress(key.PublicKey)
	digest, err := self.digest(schema, reasonCodes)
	if err != nil {
		return clientKeyOutcomeStatement{}, err
	}
	signature, err := crypto.Sign(digest[:], key)
	if err != nil {
		return clientKeyOutcomeStatement{}, err
	}
	copy(self.Signature[:], signature)
	return self, nil
}

func (self clientKeyOutcomeStatement) verifySignature(schema string, reasonCodes map[string]byte) error {
	digest, err := self.digest(schema, reasonCodes)
	if err != nil {
		return err
	}
	return verifyClientKeyStatementSignature(digest, self.Signature, self.Signer)
}

// Whether the statement answers the independent request, in the independent
// domain, under the expected signer.
func (self clientKeyOutcomeStatement) answers(domain ClientKeyHistoryDomain, request ClientKeyObservationRequest, signer common.Address) error {
	if err := errors.Join(domain.Validate(), request.Validate()); err != nil {
		return err
	}
	if self.Domain != domain || self.Request != request || self.ClientID != request.ClientID || self.Signer != signer {
		return errors.New("client-key statement differs from the independent request or operator authority")
	}
	return nil
}
