package validator

// The cap safe harbor (settlement amendment version 5, mainnet/CAP-SAFE-HARBOR.md):
// the pure part, shared by live steering, replay and the measurement verifier.
//
// A priced deposit for epoch e is audited against epoch e-1's usage statement, which
// exists only once e-1's settlement v2 root is committed in its root window. Until
// then the audit is artifact_pending, and after the window artifact_unavailable: the
// pool has no weight from e's start until the root is committed, and none for all of
// e if it never is. While a signed cap safe harbor entry is in force for e, a deposit
// of exactly the epoch cap in force is judged so:
//
//   - while e-1's root is not committed, inside its window or after it, it is
//     cap_safe_harbor, compliant, and the pool's weight is what the last verified
//     usage earns: the usage statement of the latest epoch before e-1 whose root was
//     committed in its own window, at most amendment.CapSafeHarborLookbackEpochs
//     back, read and verified exactly as a source epoch's statement is. With no such
//     epoch, or one whose statement does not verify now, the audit is that failure,
//     with no weight;
//   - once e-1's root is committed, e-1's statement is read as always. When it
//     verifies the deposit stays compliant: compliant as always when what its usage
//     owes reaches the cap, cap_safe_harbor weighted by that usage when it owes less.
//     A statement that does not verify, or cannot be read yet, is that failure as
//     always.
//
// Any other amount is judged exactly as without the amendment. An audit the safe
// harbor changed carries the signed entry it applied, so anyone checks it offline
// under the deployment's pinned signer, as the price entry is checked.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/urfoundation/sn/v2026/amendment"
	"github.com/urfoundation/sn/v2026/demand/usage"
	"github.com/urfoundation/sn/v2026/protocol"
)

// The error of a cap deposit with no verified usage within the lookback.
const capSafeHarborNoUsageError = "source ledger root is not committed on chain, and the cap safe harbor finds no earlier epoch whose root was committed in its own window within its lookback"

// capSafeHarborApplies reports whether a deposit policy has a cap the safe harbor can
// judge by: a priced policy with a nonzero cap. A zero price audits no deposit, and a
// zero cap would make a deposit of nothing compliant.
func capSafeHarborApplies(policy protocol.DepositPolicy) bool {
	return !policy.IsZeroPrice() && policy.EpochCapRaoPerOperator != 0
}

// capSafeHarborCapDeposit reports whether observed is exactly the cap the safe harbor
// judges by, the only deposit it changes the audit of.
func capSafeHarborCapDeposit(observed *big.Int, policy protocol.DepositPolicy) bool {
	return capSafeHarborApplies(policy) && observed != nil && observed.Cmp(new(big.Int).SetUint64(policy.EpochCapRaoPerOperator)) == 0
}

// capSafeHarborWire is a signed entry as an audit carries it: its exact line and the
// pinned signer's signature in 0x hex. A configured entry has no signature, and the
// safe harbor is never configured.
func capSafeHarborWire(entry *amendment.Entry) (line, signature string, err error) {
	if entry == nil || entry.Kind() != amendment.KindCapSafeHarbor || entry.Configured() || len(entry.Signature) == 0 {
		return "", "", errors.New("the cap safe harbor applies only as a signed entry")
	}
	if line, err = entry.Line(); err != nil {
		return "", "", err
	}
	return line, "0x" + hex.EncodeToString(entry.Signature), nil
}

// verifiedCapSafeHarborEntry authenticates the entry an audit carries: a version 5
// line for this deployment and operator, in force at epoch, signed by the
// deployment's pinned amendment signer.
func verifiedCapSafeHarborEntry(line, signature string, chainID uint64, netuid uint16, noID, epoch uint64) (*amendment.Entry, error) {
	entry, err := amendment.ParseLine(line)
	if err != nil {
		return nil, err
	}
	switch {
	case entry.Kind() != amendment.KindCapSafeHarbor:
		return nil, fmt.Errorf("the cap safe harbor carries %s", entry)
	case entry.ChainID != chainID || entry.Netuid != netuid:
		return nil, fmt.Errorf("the cap safe harbor %s is for chain %d sn %d, not chain %d sn %d", entry, entry.ChainID, entry.Netuid, chainID, netuid)
	case entry.NoID != noID:
		return nil, fmt.Errorf("the cap safe harbor %s is not operator %d's", entry, noID)
	case entry.FromEpoch > epoch:
		return nil, fmt.Errorf("the cap safe harbor %s is not in force at epoch %d", entry, epoch)
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(signature, "0x"))
	if err != nil || len(raw) == 0 || "0x"+hex.EncodeToString(raw) != signature {
		return nil, errors.New("the cap safe harbor signature is not canonical 0x hex")
	}
	signer, pinned := releaseAmendmentSigner(chainID, netuid)
	if !pinned {
		return nil, errors.New("the cap safe harbor names a deployment with no pinned signer")
	}
	entry.Signature = raw
	if err := entry.Verify(chainID, netuid, signer); err != nil {
		return nil, err
	}
	return entry, nil
}

// capSafeHarborNoUsageAudit is, under the safe harbor, the audit of a cap deposit
// whose source epoch's root is not committed and which finds no epoch of verified
// usage within the lookback: nothing gives the pool a weight, so the status is the
// one without the safe harbor, pending inside the source epoch's window and
// unavailable after it.
func capSafeHarborNoUsageAudit(epoch, sourceEpoch, noID uint64, observed, conviction *big.Int, status, line, signature string) DepositAudit {
	audit := FailedDepositAudit(epoch, sourceEpoch, noID, observed, conviction, status, errors.New(capSafeHarborNoUsageError))
	audit.UsageEvidence = usage.EvidenceKind
	audit.CapSafeHarbor, audit.CapSafeHarborSignature = line, signature
	return audit
}

// finishCapSafeHarborAudit turns usageAudit, the audit of the last verified usage's
// statement read for a cap deposit in decision epoch epoch, into that epoch's audit
// under the safe harbor. Its source epoch is the uncommitted one again, and the epoch
// it read is UsageSourceEpoch. A statement that verified was judged against what its
// own usage owes; the safe harbor makes the cap deposit compliant and keeps the usage
// for the weight. A statement that did not verify keeps its failure, with no weight.
func finishCapSafeHarborAudit(usageAudit DepositAudit, sourceEpoch uint64, policy protocol.DepositPolicy, line, signature string) DepositAudit {
	audit := usageAudit
	audit.UsageSourceEpoch, audit.SourceEpoch = audit.SourceEpoch, sourceEpoch
	audit.CapSafeHarbor, audit.CapSafeHarborSignature = line, signature
	if audit.Status != DepositAuditCompliant && audit.Status != DepositAuditMismatch {
		return audit
	}
	audit.RequiredDepositRao = new(big.Int).SetUint64(policy.EpochCapRaoPerOperator).String()
	audit.Status, audit.Compliant, audit.Disposition, audit.Error = DepositAuditCapSafeHarbor, true, "pool_weight_eligible", ""
	return audit
}

// keepCapSafeHarborAudit is, under the safe harbor, the audit of a cap deposit whose
// source epoch's root is committed: audit as always, except that a statement that
// verified and owes less than the cap leaves the deposit compliant, weighted by that
// statement's usage, rather than a mismatch. A deposit made at the cap while the root
// was not committed stays compliant once it is.
func keepCapSafeHarborAudit(audit DepositAudit, policy protocol.DepositPolicy, line, signature string) DepositAudit {
	epochCap := new(big.Int).SetUint64(policy.EpochCapRaoPerOperator).String()
	// Only the statement's judgment makes a mismatch of a statement that verified.
	if audit.Status != DepositAuditMismatch || audit.ObservedDepositRao != epochCap || audit.ArtifactHash == "" {
		return audit
	}
	audit.UsageSourceEpoch = audit.SourceEpoch
	audit.CapSafeHarbor, audit.CapSafeHarborSignature = line, signature
	audit.RequiredDepositRao = epochCap
	audit.Status, audit.Compliant, audit.Disposition, audit.Error = DepositAuditCapSafeHarbor, true, "pool_weight_eligible", ""
	return audit
}

// depositAuditStatementEpoch is the epoch whose usage statement an audit read, and so
// whose committed rows it names: under the safe harbor the usage epoch's, otherwise
// its source epoch. Its observation is the source epoch's either way.
func depositAuditStatementEpoch(audit DepositAudit) uint64 {
	if audit.CapSafeHarbor != "" {
		return audit.UsageSourceEpoch
	}
	return audit.SourceEpoch
}

// capSafeHarborAuditClaimed reports whether an audit says it applied the safe harbor.
func capSafeHarborAuditClaimed(audit DepositAudit) bool {
	return audit.CapSafeHarbor != "" || audit.CapSafeHarborSignature != "" || audit.UsageSourceEpoch != 0 || audit.Status == DepositAuditCapSafeHarbor
}

// releaseCapSafeHarborClaims is the operators whose audits apply the safe harbor, for
// whom replay looks for the last verified usage.
func releaseCapSafeHarborClaims(audits []DepositAudit) map[uint64]bool {
	var claims map[uint64]bool
	for _, audit := range audits {
		if capSafeHarborAuditClaimed(audit) {
			if claims == nil {
				claims = map[uint64]bool{}
			}
			claims[audit.NoID] = true
		}
	}
	return claims
}

// verifyCapSafeHarborAuditShape is verifyDepositAuditShape for an audit that applies
// the safe harbor: its entry authenticates for its operator and epoch under a priced
// cap, its deposit is exactly the cap, and its status is one the safe harbor gives,
// with the evidence that status needs.
func verifyCapSafeHarborAuditShape(audit DepositAudit, artifact *ReleaseMeasurementArtifact, deposit protocol.DepositPolicy, observed, required, conviction *big.Int) error {
	if _, err := verifiedCapSafeHarborEntry(audit.CapSafeHarbor, audit.CapSafeHarborSignature, artifact.ChainID, artifact.Netuid, audit.NoID, audit.Epoch); err != nil {
		return fmt.Errorf("cap safe harbor: %w", err)
	}
	if artifact.DepositPriceEntry == nil || !capSafeHarborCapDeposit(observed, deposit) || audit.UsageEvidence == "" || artifact.SettlementEpoch < deposit.UsageLagEpochs {
		return errors.New("cap safe harbor audit is not of a cap deposit for a priced v2 source epoch")
	}
	epochCap := new(big.Int).SetUint64(deposit.EpochCapRaoPerOperator)
	// What a usage statement read for the audit left on it.
	statement := audit.ArtifactHash != "" || audit.CommittedArtifactHash != "" || audit.HttpObservationHash != "" || audit.PayoutRoot != "" || audit.RootCommitBlock != 0
	if statement && (audit.UsageSourceEpoch > audit.SourceEpoch || audit.SourceEpoch-audit.UsageSourceEpoch > amendment.CapSafeHarborLookbackEpochs) {
		return errors.New("cap safe harbor usage epoch is not its source epoch or one before it within the lookback")
	}
	if !statement && audit.UsageSourceEpoch != 0 {
		return errors.New("cap safe harbor names a usage epoch it read nothing of")
	}
	// The source epoch's own statement is the safe harbor's only when it verified.
	if statement && audit.UsageSourceEpoch == audit.SourceEpoch && audit.Status != DepositAuditCapSafeHarbor {
		return errors.New("cap safe harbor applied to a source statement that did not verify")
	}
	switch audit.Status {
	case DepositAuditCapSafeHarbor:
		if !audit.Compliant || audit.Disposition != "pool_weight_eligible" || audit.Error != "" || required.Cmp(epochCap) != 0 || !statement {
			return errors.New("cap safe harbor deposit audit is inconsistent")
		}
		// The statement's evidence and the tier, checked as a compliant audit's are,
		// at what the statement's usage owes.
		owed, _, err := protocol.RequiredDepositRao(audit.UsageBytes, audit.Users, conviction, deposit)
		if err != nil {
			return fmt.Errorf("cap safe harbor usage: %w", err)
		}
		// The source epoch's own statement changes the audit only when it owes less
		// than the cap; at the cap the audit is compliant as always.
		if audit.UsageSourceEpoch == audit.SourceEpoch && owed.Cmp(epochCap) >= 0 {
			return errors.New("cap safe harbor applied to a statement that owes the cap")
		}
		priced := audit
		priced.RequiredDepositRao = owed.String()
		return verifyDepositCommitmentEvidence(priced, conviction, owed, deposit)
	case DepositAuditUnavailablePending:
		if audit.Compliant || audit.Disposition != "zero_pool_weight" || audit.Error == "" || audit.ObservedAtBlock > audit.ArtifactDeadlineBlock {
			return errors.New("pending cap safe harbor audit is inconsistent with its deadline")
		}
	case DepositAuditUnavailable:
		if audit.Compliant || audit.Disposition != "zero_pool_weight" || audit.Error == "" || audit.ObservedAtBlock <= audit.ArtifactDeadlineBlock {
			return errors.New("unavailable cap safe harbor audit is inconsistent with its deadline")
		}
	case DepositAuditInvalid, DepositAuditEquivocation:
		if audit.Compliant || audit.Disposition != "zero_pool_weight" || audit.Error == "" {
			return errors.New("failed cap safe harbor audit is not zero-weight")
		}
	default:
		return fmt.Errorf("deposit audit status %q is not one the cap safe harbor gives", audit.Status)
	}
	return nil
}
