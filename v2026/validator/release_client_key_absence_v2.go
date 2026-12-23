//go:build linux || darwin

// A bound client without a signed key history for the decision is captured by
// the operator's signed statement of why, instead of a served history: an
// absence (sn protocol/client_key_absence.go), or, for a client that does have
// a key, an unserved statement (protocol/client_key_unserved.go). The statement
// answers the validator's own request under the operator root at the decision
// boundary, as an observation does, and its capture fills the binding's
// observation slot. The client's local key is then zero, as for a signed key
// withdrawal, so the shared eligibility rule excludes the binding from that
// decision: a removal or a rotation earns nothing and hides nothing. The slot
// names the decision, so a later decision asks again.
package validator

import (
	"bytes"
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// The verified statement of one capture: the served head, or the reason there
// is none.
type releaseClientKeyStatementV2 struct {
	registration protocol.ClientKeyHistoryRegistration
	// empty for a served head
	keylessReason string
}

// The measured client's key as its capture states it: the head's key, zero
// for a signed withdrawal, and zero without a served head. The collector and
// the historical verifier both derive a binding row's local key from this.
func (self releaseClientKeyStatementV2) localClientKey() string {
	if self.keylessReason != "" {
		return releaseHex32([32]byte{})
	}
	return releaseCapturedLocalClientKeyV2(self.registration)
}

// Whether the operator's public current key read must agree with the
// statement: a served head names the current key, and a no-current-key absence
// says there is none. Under the other reasons the client has a current key
// that is not stated for the decision, so that read finds one.
func (self releaseClientKeyStatementV2) statesCurrentKey() bool {
	return self.keylessReason == "" || self.keylessReason == protocol.ClientKeyAbsenceNoCurrentKey
}

// The steering diagnostic of each reason, whose attempt field is the number of
// bindings excluded under it.
var releaseClientKeylessDiagnosticsV2 = []struct{ reason, code string }{
	{protocol.ClientKeyAbsenceNoCurrentKey, "head_client_key_absent"},
	{protocol.ClientKeyAbsenceSuperseded, "head_client_key_superseded"},
	{protocol.ClientKeyUnservedHistoryTooLarge, "head_client_history_too_large"},
	{protocol.ClientKeyUnservedNoServedHistory, "head_client_history_unserved"},
}

func reportReleaseClientKeylessV2(ctx context.Context, epoch uint64, operatorId uint64, reasonCounts map[string]uint64) {
	for _, diagnostic := range releaseClientKeylessDiagnosticsV2 {
		if count := reasonCounts[diagnostic.reason]; count != 0 {
			releaseDiagnostic(ctx, "steering", diagnostic.code, epoch, true, count, releaseDiagnosticFacts{operatorId: operatorId, operatorKnown: true})
		}
	}
}

// Either signed statement of a client without a served history.
type releaseClientKeylessV2 struct {
	domain  protocol.ClientKeyHistoryDomain
	request protocol.ClientKeyObservationRequest
	reason  string
	verify  func(domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, signer common.Address) error
}

// The canonical body of each form begins with its only field. A crowded member
// is neither: it is no capture, and the history decoder refuses it.
func releaseClientKeyCaptureIsKeylessV2(encoded []byte) bool {
	return bytes.HasPrefix(encoded, []byte(`{"absence":`)) || bytes.HasPrefix(encoded, []byte(`{"unserved":`))
}

// Any form of a capture, with the same reservation as
// verifyReservedReleaseClientKeyCaptureV2.
func verifyReservedReleaseClientKeyStatementV2(ctx context.Context, chain *ChainClient, encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, retained bool) (releaseClientKeyStatementV2, error) {
	if releaseClientKeyCaptureIsKeylessV2(encoded) {
		reason, err := verifyReservedReleaseClientKeylessV2(ctx, chain, encoded, maximum, domain, request, retained)
		return releaseClientKeyStatementV2{keylessReason: reason}, err
	}
	registration, err := verifyReservedReleaseClientKeyCaptureV2(ctx, chain, encoded, maximum, domain, request, retained)
	if err != nil {
		return releaseClientKeyStatementV2{}, err
	}
	return releaseClientKeyStatementV2{registration: registration}, nil
}

// The statement must answer the independent request (its retained nonce on
// recovery) in the independent domain, signed by the operator root the
// coordinator names at the decision boundary. Returns its reason.
func verifyReservedReleaseClientKeylessV2(ctx context.Context, chain *ChainClient, encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, retained bool) (reason string, resultErr error) {
	if ctx == nil {
		return "", errors.New("client-key statement verifier context is absent")
	}
	defer func() {
		resultErr = errors.Join(resultErr, ctx.Err())
		if resultErr != nil {
			reason = ""
		}
	}()
	keyless, request, err := decodeReleaseClientKeylessV2(encoded, maximum, domain, request, retained)
	if err != nil {
		return "", err
	}
	signer, err := chain.readReleaseClientKeyAuthorityV2(ctx, domain, request.DecisionBoundary)
	if err != nil {
		return "", err
	}
	if err := keyless.verify(domain, request, signer); err != nil {
		return "", err
	}
	return keyless.reason, nil
}

// The response, its evidence wrapper and the signed statement, decoded
// strictly and bound to the independent request, which is returned with the
// statement's nonce when retained. No authority is read.
func decodeReleaseClientKeylessV2(encoded []byte, maximum uint64, domain protocol.ClientKeyHistoryDomain, request protocol.ClientKeyObservationRequest, retained bool) (releaseClientKeylessV2, protocol.ClientKeyObservationRequest, error) {
	refuse := func(err error) (releaseClientKeylessV2, protocol.ClientKeyObservationRequest, error) {
		return releaseClientKeylessV2{}, protocol.ClientKeyObservationRequest{}, err
	}
	member, err := protocol.DecodeClientKeyObservationMember(encoded, maximum)
	if err != nil {
		return refuse(err)
	}
	var keyless releaseClientKeylessV2
	switch {
	case member.Absence != nil:
		envelope, err := protocol.DecodeClientKeyEvidence(member.Absence.Absence, domain, protocol.ClientKeyAbsenceEvidenceKind)
		if err != nil {
			return refuse(err)
		}
		absence, err := protocol.DecodeClientKeyAbsenceObservation(envelope.Payload)
		if err != nil {
			return refuse(err)
		}
		keyless = releaseClientKeylessV2{domain: absence.Domain, request: absence.Request, reason: absence.Reason, verify: absence.Verify}
	case member.Unserved != nil:
		envelope, err := protocol.DecodeClientKeyEvidence(member.Unserved.Unserved, domain, protocol.ClientKeyUnservedEvidenceKind)
		if err != nil {
			return refuse(err)
		}
		unserved, err := protocol.DecodeClientKeyUnservedObservation(envelope.Payload)
		if err != nil {
			return refuse(err)
		}
		keyless = releaseClientKeylessV2{domain: unserved.Domain, request: unserved.Request, reason: unserved.Reason, verify: unserved.Verify}
	default:
		return refuse(errors.New("client-key capture carries no signed statement"))
	}
	if retained {
		request.Nonce = keyless.request.Nonce
	}
	if err := request.Validate(); err != nil || keyless.request != request || keyless.domain != domain {
		return refuse(errors.Join(errors.New("client-key statement does not answer the independent decision request"), err))
	}
	return keyless, request, nil
}

// A statement without a history reads only the decision boundary's operator
// authority.
func releaseClientKeylessV2Queries(source releaseClientKeyCapturedV2Response, retained bool) ([]stabi.ClientKeyAuthorityQuery, error) {
	_, request, err := decodeReleaseClientKeylessV2(source.encoded, source.maximum, source.domain, source.request, retained)
	if err != nil {
		return nil, err
	}
	return []stabi.ClientKeyAuthorityQuery{{Domain: source.domain, Boundary: request.DecisionBoundary}}, nil
}
