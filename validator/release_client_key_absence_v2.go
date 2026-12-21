//go:build linux || darwin

// A bound client the operator states no key for is captured by the operator's
// signed absence (protocol/client_key_absence.go) instead of a served history.
// The absence answers the validator's own request under the operator root at
// the decision boundary, as an observation does, and its capture fills the
// binding's observation slot. The client's local key is then zero, as for a
// signed key withdrawal, so the shared eligibility rule excludes the binding
// from that decision: a removal or a rotation earns nothing and hides nothing.
// The slot names the decision, so a later decision asks again.
package validator

import (
	"bytes"
	"context"
	"errors"

	"github.com/urfoundation/sn/protocol"
	"github.com/urfoundation/sn/stabi"
)

// The verified statement of one capture: the served head, or the signed
// absence of a stated key.
type releaseClientKeyStatementV2 struct {
	registration protocol.ClientKeyHistoryRegistration
	absence      *protocol.ClientKeyAbsenceObservation
}

// The measured client's key as its capture states it: the head's key, zero
// for a signed withdrawal, and zero for an absence. The collector and the
// historical verifier both derive a binding row's local key from this.
func (self releaseClientKeyStatementV2) localClientKey() string {
	if self.absence != nil {
		return releaseHex32([32]byte{})
	}
	return releaseCapturedLocalClientKeyV2(self.registration)
}

// Whether the operator's public current key read must agree with the
// statement: a served head names the current key, and a no-current-key absence
// says there is none. A not-stated absence leaves that read alone, since the
// key it finds is not the decision's.
func (self releaseClientKeyStatementV2) statesCurrentKey() bool {
	return self.absence == nil || self.absence.NoCurrentKey()
}

// The canonical absence body begins with its only field.
func releaseClientKeyCaptureIsAbsenceV2(encoded []byte) bool {
	return bytes.HasPrefix(encoded, []byte(`{"absence":`))
}

// Either form of a capture, with the same reservation as
// verifyReservedReleaseClientKeyCaptureV2.
func verifyReservedReleaseClientKeyStatementV2(ctx context.Context, chain *ChainClient, encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, retained bool) (releaseClientKeyStatementV2, error) {
	if releaseClientKeyCaptureIsAbsenceV2(encoded) {
		absence, err := verifyReservedReleaseClientKeyAbsenceV2(ctx, chain, encoded, maximum, domain, request, retained)
		if err != nil {
			return releaseClientKeyStatementV2{}, err
		}
		return releaseClientKeyStatementV2{absence: &absence}, nil
	}
	registration, err := verifyReservedReleaseClientKeyCaptureV2(ctx, chain, encoded, maximum, domain, request, retained)
	if err != nil {
		return releaseClientKeyStatementV2{}, err
	}
	return releaseClientKeyStatementV2{registration: registration}, nil
}

// The absence must answer the independent request (its retained nonce on
// recovery) in the independent domain, signed by the operator root the
// coordinator names at the decision boundary.
func verifyReservedReleaseClientKeyAbsenceV2(ctx context.Context, chain *ChainClient, encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, retained bool) (result protocol.ClientKeyAbsenceObservation, resultErr error) {
	if ctx == nil {
		return result, errors.New("client-key absence verifier context is absent")
	}
	defer func() {
		resultErr = errors.Join(resultErr, ctx.Err())
		if resultErr != nil {
			result = protocol.ClientKeyAbsenceObservation{}
		}
	}()
	absence, err := decodeReleaseClientKeyAbsenceV2(encoded, maximum, domain)
	if err != nil {
		return result, err
	}
	if retained {
		request.Nonce = absence.Request.Nonce
	}
	if err := request.Validate(); err != nil || absence.Request != request || absence.Domain != domain {
		return result, errors.Join(errors.New("client-key absence does not answer the independent decision request"), err)
	}
	signer, err := chain.readReleaseClientKeyAuthorityV2(ctx, domain, request.DecisionBoundary)
	if err != nil {
		return result, err
	}
	if err := absence.Verify(domain, request, signer); err != nil {
		return result, err
	}
	return absence, nil
}

// The response, its evidence wrapper and the signed statement, decoded
// strictly; no authority is read.
func decodeReleaseClientKeyAbsenceV2(encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain) (protocol.ClientKeyAbsenceObservation, error) {
	response, err := protocol.DecodeClientKeyAbsenceResponse(encoded, maximum)
	if err != nil {
		return protocol.ClientKeyAbsenceObservation{}, err
	}
	envelope, err := protocol.DecodeClientKeyEvidence(response.Absence, domain, protocol.ClientKeyAbsenceEvidenceKind)
	if err != nil {
		return protocol.ClientKeyAbsenceObservation{}, err
	}
	return protocol.DecodeClientKeyAbsenceObservation(envelope.Payload)
}

// An absence reads only the decision boundary's operator authority.
func releaseClientKeyAbsenceV2Queries(source releaseClientKeyCapturedV2Response, retained bool) ([]stabi.ClientKeyAuthorityQuery, error) {
	absence, err := decodeReleaseClientKeyAbsenceV2(source.encoded, source.maximum, source.domain)
	if err != nil {
		return nil, err
	}
	request := source.request
	if retained {
		request.Nonce = absence.Request.Nonce
	}
	if err := request.Validate(); err != nil || absence.Request != request || absence.ClientID != request.ClientID || absence.Domain != source.domain {
		return nil, errors.Join(errors.New("client-key batch absence differs from its independently owned request"), err)
	}
	return []stabi.ClientKeyAuthorityQuery{{Domain: source.domain, Boundary: request.DecisionBoundary}}, nil
}
