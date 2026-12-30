// Registration v2 (owner decisions 52 and 53, 2026-12-12): a client-key
// registration with no account field. A v1 registration names the client's
// network_id, and GET /key/<client_id>/history serves it without sign-in, so
// anyone holding a device id could join devices to accounts. A v2 registration
// carries everything a verifier checks (domain, client, generation, key,
// predecessor, boundary and the operator's signature) and no network id,
// commitment or label. The operator keeps "a device never changes account"
// in its own database.
//
// A history moves to v2 once: exactly one v1 -> v2 step, which re-states the
// v1 head (the same presence and key) as the next generation and links the v1
// head's content hash; v2 -> v2 steps follow as v1 steps did; nothing returns
// to v1. Once the operator stops serving v1 generations, a served history
// starts either at generation one or at that step, whose v1 predecessor is
// withheld (ClientKeyHistoryRegistration.StartsServedHistory).
package protocol

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

const ClientKeyRegistrationV2Schema = "urnetwork-client-key-registration-v2"

// The v1 registration without its account field. JSON names and order are the
// v1 ones with network_id removed, so the canonical bytes differ from any v1
// encoding in the schema string at least.
type ClientKeyRegistrationV2 struct {
	Schema            string                     `json:"schema"`
	Domain            ClientKeyHistoryDomain     `json:"domain"`
	ClientID          [16]byte                   `json:"client_id"`
	Generation        uint64                     `json:"generation"`
	Present           bool                       `json:"present"`
	PublicKey         [32]byte                   `json:"public_key"`
	PreviousHash      [32]byte                   `json:"previous_hash"`
	EffectiveBoundary ClientKeyEffectiveBoundary `json:"effective_boundary"`
	Signer            common.Address             `json:"signer"`
	Signature         [65]byte                   `json:"signature"`
}

// The v1 digest's fixed-width fields without the network id, under the v2
// schema tag, so no v1 digest can equal a v2 digest.
func (self ClientKeyRegistrationV2) Digest() ([32]byte, error) {
	if err := errors.Join(self.Domain.Validate(), self.EffectiveBoundary.Validate()); err != nil {
		return [32]byte{}, err
	}
	if self.Schema != ClientKeyRegistrationV2Schema || self.ClientID == ([16]byte{}) || self.Generation == 0 || self.Signer == (common.Address{}) || self.Present == (self.PublicKey == ([32]byte{})) || (self.Generation == 1) != (self.PreviousHash == ([32]byte{})) {
		return [32]byte{}, errors.New("client-key v2 registration identity, generation or key is invalid")
	}
	data := append([]byte(ClientKeyRegistrationV2Schema), 0)
	data = append(data, self.Domain.payload()...)
	data = append(data, self.ClientID[:]...)
	data = binary.BigEndian.AppendUint64(data, self.Generation)
	if self.Present {
		data = append(data, 1)
	} else {
		data = append(data, 0)
	}
	data = append(data, self.PublicKey[:]...)
	data = append(data, self.PreviousHash[:]...)
	data = append(data, self.EffectiveBoundary.payload()...)
	data = append(data, self.Signer[:]...)
	return sha256.Sum256(data), nil
}

// The operator-owned signer, as SignClientKeyRegistration. Failure leaves the
// input intact.
func SignClientKeyRegistrationV2(registration *ClientKeyRegistrationV2, key *ecdsa.PrivateKey) error {
	if registration == nil || !validClientKeyStatementSigner(key) {
		return errors.New("client-key v2 registration signing owner is unavailable")
	}
	owned := *registration
	owned.Schema, owned.Signer = ClientKeyRegistrationV2Schema, crypto.PubkeyToAddress(key.PublicKey)
	digest, err := owned.Digest()
	if err != nil {
		return err
	}
	signature, err := crypto.Sign(digest[:], key)
	if err != nil {
		return err
	}
	copy(owned.Signature[:], signature)
	*registration = owned
	return nil
}

// A statement check, not an onchain signer or history verdict.
func (self ClientKeyRegistrationV2) VerifySignature() error {
	digest, err := self.Digest()
	if err != nil {
		return err
	}
	return verifyClientKeyStatementSignature(digest, self.Signature, self.Signer)
}

// The complete canonical signed bytes, which content custody covers.
func (self ClientKeyRegistrationV2) Bytes() ([]byte, error) {
	if err := self.VerifySignature(); err != nil {
		return nil, err
	}
	return json.Marshal(self)
}

// The byte identity a successor links to, never the signing digest.
func (self ClientKeyRegistrationV2) ContentHash() ([32]byte, error) {
	encoded, err := self.Bytes()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(encoded), nil
}

// A v2 -> v2 step, as v1's Follows: no skipped generation, relink, domain or
// client change, repeated value or boundary rollback. A nil prior is
// generation one of a client first registered under v2.
func (self ClientKeyRegistrationV2) Follows(prior *ClientKeyRegistrationV2) error {
	if err := self.VerifySignature(); err != nil {
		return err
	}
	if prior == nil {
		if self.Generation != 1 || self.PreviousHash != ([32]byte{}) {
			return errors.New("client-key v2 registration has no exact initial predecessor")
		}
		return nil
	}
	priorHash, err := prior.ContentHash()
	if err != nil {
		return err
	}
	if prior.Generation == math.MaxUint64 || self.Generation != prior.Generation+1 || self.PreviousHash != priorHash || self.Domain != prior.Domain || self.ClientID != prior.ClientID || self.Present == prior.Present && self.PublicKey == prior.PublicKey {
		return errors.New("client-key v2 registration does not extend its exact generation history")
	}
	return clientKeyBoundaryFollows(self.EffectiveBoundary, prior.EffectiveBoundary)
}

// The one v1 -> v2 step. It re-states the v1 head exactly (presence and key)
// as the next generation of the same domain and client, links that head's
// content hash and does not roll its boundary back. A key change waits for the
// v2 generation after it, so a verifier that pinned the v1 head can check the
// step against its pin without the v1 bytes.
func (self ClientKeyRegistrationV2) Continues(prior ClientKeyRegistration) error {
	if err := self.VerifySignature(); err != nil {
		return err
	}
	priorHash, err := prior.ContentHash()
	if err != nil {
		return err
	}
	if prior.Generation == math.MaxUint64 || self.Generation != prior.Generation+1 || self.PreviousHash != priorHash || self.Domain != prior.Domain || self.ClientID != prior.ClientID || self.Present != prior.Present || self.PublicKey != prior.PublicKey {
		return errors.New("client-key v2 registration does not re-state its exact v1 head")
	}
	return clientKeyBoundaryFollows(self.EffectiveBoundary, prior.EffectiveBoundary)
}

// Follows' boundary rule: never an earlier epoch or block, and one block names
// one boundary.
func clientKeyBoundaryFollows(next, prior ClientKeyEffectiveBoundary) error {
	if next.Epoch < prior.Epoch || next.Block < prior.Block || next.Block == prior.Block && next != prior {
		return errors.New("client-key registration rolls back its effective boundary")
	}
	return nil
}

// Failure never returns a partially decoded, valid-looking registration.
func DecodeClientKeyRegistrationV2(encoded []byte) (ClientKeyRegistrationV2, error) {
	var registration ClientKeyRegistrationV2
	if err := decodeClientKeyStatement(encoded, &registration); err != nil {
		return ClientKeyRegistrationV2{}, err
	}
	if err := registration.VerifySignature(); err != nil {
		return ClientKeyRegistrationV2{}, err
	}
	return registration, nil
}

// One generation of a key history as verifiers read it: a v1 or a v2
// registration. The zero value holds neither. Values are immutable copies.
type ClientKeyHistoryRegistration struct {
	version uint8
	v1      ClientKeyRegistration
	v2      ClientKeyRegistrationV2
}

// The v1 registration as a history generation.
func (self ClientKeyRegistration) AsHistory() ClientKeyHistoryRegistration {
	return ClientKeyHistoryRegistration{version: 1, v1: self}
}

// The v2 registration as a history generation.
func (self ClientKeyRegistrationV2) AsHistory() ClientKeyHistoryRegistration {
	return ClientKeyHistoryRegistration{version: 2, v2: self}
}

// 1 or 2, or 0 for the zero value.
func (self ClientKeyHistoryRegistration) Version() int {
	return int(self.version)
}

func (self ClientKeyHistoryRegistration) V1() (ClientKeyRegistration, bool) {
	return self.v1, self.version == 1
}

func (self ClientKeyHistoryRegistration) V2() (ClientKeyRegistrationV2, bool) {
	return self.v2, self.version == 2
}

func (self ClientKeyHistoryRegistration) Schema() string {
	switch self.version {
	case 1:
		return self.v1.Schema
	case 2:
		return self.v2.Schema
	}
	return ""
}

func (self ClientKeyHistoryRegistration) Domain() ClientKeyHistoryDomain {
	if self.version == 2 {
		return self.v2.Domain
	}
	return self.v1.Domain
}

func (self ClientKeyHistoryRegistration) ClientID() [16]byte {
	if self.version == 2 {
		return self.v2.ClientID
	}
	return self.v1.ClientID
}

func (self ClientKeyHistoryRegistration) Generation() uint64 {
	if self.version == 2 {
		return self.v2.Generation
	}
	return self.v1.Generation
}

func (self ClientKeyHistoryRegistration) Present() bool {
	if self.version == 2 {
		return self.v2.Present
	}
	return self.v1.Present
}

func (self ClientKeyHistoryRegistration) PublicKey() [32]byte {
	if self.version == 2 {
		return self.v2.PublicKey
	}
	return self.v1.PublicKey
}

func (self ClientKeyHistoryRegistration) PreviousHash() [32]byte {
	if self.version == 2 {
		return self.v2.PreviousHash
	}
	return self.v1.PreviousHash
}

func (self ClientKeyHistoryRegistration) EffectiveBoundary() ClientKeyEffectiveBoundary {
	if self.version == 2 {
		return self.v2.EffectiveBoundary
	}
	return self.v1.EffectiveBoundary
}

func (self ClientKeyHistoryRegistration) Signer() common.Address {
	if self.version == 2 {
		return self.v2.Signer
	}
	return self.v1.Signer
}

func (self ClientKeyHistoryRegistration) VerifySignature() error {
	switch self.version {
	case 1:
		return self.v1.VerifySignature()
	case 2:
		return self.v2.VerifySignature()
	}
	return errors.New("client-key history generation holds no registration")
}

func (self ClientKeyHistoryRegistration) Bytes() ([]byte, error) {
	switch self.version {
	case 1:
		return self.v1.Bytes()
	case 2:
		return self.v2.Bytes()
	}
	return nil, errors.New("client-key history generation holds no registration")
}

func (self ClientKeyHistoryRegistration) ContentHash() ([32]byte, error) {
	switch self.version {
	case 1:
		return self.v1.ContentHash()
	case 2:
		return self.v2.ContentHash()
	}
	return [32]byte{}, errors.New("client-key history generation holds no registration")
}

// The successor rule across both schemas: v1 -> v1 and v2 -> v2 as each
// schema's Follows, exactly one v1 -> v2 step (Continues), and never v2 -> v1.
// A nil prior is a history's generation one.
func (self ClientKeyHistoryRegistration) Follows(prior *ClientKeyHistoryRegistration) error {
	if prior == nil {
		switch self.version {
		case 1:
			return self.v1.Follows(nil)
		case 2:
			return self.v2.Follows(nil)
		}
		return errors.New("client-key history generation holds no registration")
	}
	switch {
	case prior.version == 1 && self.version == 1:
		return self.v1.Follows(&prior.v1)
	case prior.version == 1 && self.version == 2:
		return self.v2.Continues(prior.v1)
	case prior.version == 2 && self.version == 2:
		return self.v2.Follows(&prior.v2)
	case prior.version == 2 && self.version == 1:
		return errors.New("client-key history cannot return from v2 to v1")
	}
	return errors.New("client-key history generation holds no registration")
}

// Checks the first generation of a history as an operator serves it:
// generation one with no predecessor, or, once v1 generations are no longer
// served, a v2 registration past generation one, the step whose v1 head is
// withheld. Its signature is checked here; Continues is checked by whoever
// still holds that head. A v1 history always starts at generation one.
func (self ClientKeyHistoryRegistration) StartsServedHistory() error {
	if self.Generation() == 1 {
		return self.Follows(nil)
	}
	if self.version != 2 {
		return errors.New("client-key history served without its first generation")
	}
	return self.v2.VerifySignature()
}

// Reads either schema by its schema field, with each schema's strict
// canonical decoder. Failure returns the zero value.
func DecodeClientKeyHistoryRegistration(encoded []byte) (ClientKeyHistoryRegistration, error) {
	if len(encoded) == 0 || len(encoded) > MaxClientKeyStatementBytes {
		return ClientKeyHistoryRegistration{}, errors.New("client-key statement exceeds its fixed byte bound")
	}
	var named struct {
		Schema string `json:"schema"`
	}
	if err := json.NewDecoder(bytes.NewReader(encoded)).Decode(&named); err != nil {
		return ClientKeyHistoryRegistration{}, err
	}
	switch named.Schema {
	case ClientKeyRegistrationSchema:
		registration, err := DecodeClientKeyRegistration(encoded)
		if err != nil {
			return ClientKeyHistoryRegistration{}, err
		}
		return registration.AsHistory(), nil
	case ClientKeyRegistrationV2Schema:
		registration, err := DecodeClientKeyRegistrationV2(encoded)
		if err != nil {
			return ClientKeyHistoryRegistration{}, err
		}
		return registration.AsHistory(), nil
	}
	return ClientKeyHistoryRegistration{}, errors.New("client-key registration schema is unknown")
}
