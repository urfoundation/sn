//go:build linux || darwin

// The cap safe harbor (settlement amendment version 5, mainnet/CAP-SAFE-HARBOR.md):
// live steering's audit and its replay. cap_safe_harbor.go holds the pure part.
//
// Both read the same chain facts at the decision's pinned block: whether the source
// epoch's root is committed in its window by then, and, while it is not, the latest
// earlier epoch whose root was committed in its own window
// (readCapSafeHarborSourceV2). That epoch's usage statement is read, retained and
// replayed exactly as a source epoch's is, under its own observation slot.
package validator

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/urfoundation/sn/v2026/amendment"
)

// capSafeHarborAt is the signed cap safe harbor entry in force for operator noID in
// epoch, from the file the last refresh kept, or nil for none. Without a verified
// file what is in force is unknown, and the answer is none: the pass judges the
// source epoch as it always has.
func (self *releaseAmendments) capSafeHarborAt(noID, epoch uint64) (*amendment.Entry, error) {
	if self == nil {
		return nil, nil
	}
	self.lock.Lock()
	file := self.file
	self.lock.Unlock()
	entry, err := file.CapSafeHarborAt(noID, epoch)
	if errors.Is(err, amendment.ErrUnknown) {
		return nil, nil
	}
	return entry, err
}

// capSafeHarborSourceV2 is the last verified usage's epoch for a source epoch whose
// root is not committed: the latest earlier epoch, within the lookback and from the
// pool's first v2 epoch, whose root was committed in its own window. Its statement
// gives the pool's weight.
type capSafeHarborSourceV2 struct {
	epoch     uint64
	start     uint64
	end       uint64
	startHash [32]byte
	endHash   [32]byte
	commit    *releaseDepositUsageCommit
	// The operator's root signer at epoch, who committed its root.
	rootSigner common.Address
}

// readCapSafeHarborSourceV2 finds the last verified usage's epoch for operator noID's
// uncommitted source epoch, nil for none, reading every fact at the decision's pinned
// block and the pool's registration at poolBlock, where the caller read whether the
// source epoch settled under v2. It looks at most
// amendment.CapSafeHarborLookbackEpochs back, and no further back than the pool's
// first v2 epoch, whose statements are the only usage statements.
func (self *ChainClient) readCapSafeHarborSourceV2(ctx context.Context, v2 SettlementV2Addresses, block uint64, hash [32]byte, poolBlock uint64, poolHash [32]byte, noID, source uint64) (*capSafeHarborSourceV2, error) {
	for back := uint64(1); back <= amendment.CapSafeHarborLookbackEpochs && back <= source; back++ {
		epoch := source - back
		settled, err := self.releaseUsageSettledV2Context(ctx, v2, poolBlock, poolHash, noID, epoch)
		if err != nil {
			return nil, err
		}
		if !settled {
			return nil, ctx.Err()
		}
		epochBig := new(big.Int).SetUint64(epoch)
		start, err := self.ReleaseEpochStartBlockAtHashContext(ctx, block, hash, epochBig)
		if err != nil {
			return nil, fmt.Errorf("cap safe harbor epoch %d start: %w", epoch, err)
		}
		end, err := self.ReleaseEpochEndBlockAtHashContext(ctx, block, hash, epochBig)
		if err != nil {
			return nil, fmt.Errorf("cap safe harbor epoch %d end: %w", epoch, err)
		}
		if start == 0 || end <= start || end > block {
			return nil, fmt.Errorf("cap safe harbor epoch %d has inconsistent finalized boundaries [%d,%d] at block %d", epoch, start, end, block)
		}
		deadline, err := self.releaseUsageRootDeadlineContext(ctx, block, hash, epoch, end)
		if err != nil {
			return nil, err
		}
		commit, err := self.readDepositUsageCommitV2(ctx, v2.Vault, noID, epoch, end, min(deadline, block))
		if err != nil {
			return nil, err
		}
		if commit == nil {
			continue
		}
		found := &capSafeHarborSourceV2{epoch: epoch, start: start, end: end, commit: commit}
		if found.startHash, err = self.BlockHashContext(ctx, start); err != nil {
			return nil, fmt.Errorf("cap safe harbor epoch %d start hash: %w", epoch, err)
		}
		if found.endHash, err = self.BlockHashContext(ctx, end); err != nil {
			return nil, fmt.Errorf("cap safe harbor epoch %d end hash: %w", epoch, err)
		}
		version, err := self.ReleaseOperatorAtHashContext(ctx, block, hash, new(big.Int).SetUint64(noID), epochBig)
		if err != nil {
			return nil, fmt.Errorf("cap safe harbor epoch %d operator version: %w", epoch, err)
		}
		found.rootSigner = version.RootSigner
		return found, ctx.Err()
	}
	return nil, ctx.Err()
}

// gatherCapSafeHarborAudit is live steering's audit of a cap deposit whose v2 source
// epoch has no root committed in its window by the decision, under the signed entry
// in force. status is that window's: pending until it closes, then unavailable.
func (self *ReleaseSteerer) gatherCapSafeHarborAudit(ctx context.Context, in releaseDepositUsageGather, deadline uint64, status string, line, signature string) (DepositAudit, error) {
	block, hash := in.snapshot.BlockNumber, in.snapshot.BlockHash
	source, err := self.chain.readCapSafeHarborSourceV2(ctx, self.settlementV2, block, hash, block, hash, in.noID, in.sourceEpoch)
	if err != nil {
		return DepositAudit{}, err
	}
	if source == nil {
		audit := capSafeHarborNoUsageAudit(in.epoch, in.sourceEpoch, in.noID, in.deposit, in.convictionBefore, status, line, signature)
		audit.ArtifactDeadlineBlock = deadline
		return audit, nil
	}
	if in.measurement.depositUsage == nil {
		return DepositAudit{}, errors.New("a usage statement can only be retained by the compact pool gather")
	}
	operator, ok := self.operators[in.noID]
	if !ok {
		return DepositAudit{}, errors.New("usage statement signer is not configured")
	}
	request := newDepositUsageRequest(self.cfg, in.vault, common.HexToAddress(operator.ArtifactSigner), source.rootSigner, source.commit, in.noID, in.epoch, source.epoch, source.start, source.startHash, source.end, source.endHash, in.deposit, in.convictionBefore, in.policy, status)
	usageAudit, err := in.measurement.depositUsage(ctx, request)
	if err != nil {
		return DepositAudit{}, err
	}
	audit := finishCapSafeHarborAudit(usageAudit, in.sourceEpoch, in.policy, line, signature)
	audit.ArtifactDeadlineBlock = deadline
	return audit, nil
}

// releaseCapSafeHarborReplayEntry authenticates the entry a claimed audit carries for
// replay: in force for the operator at the decision, for a cap deposit under a priced
// cap. It returns the entry's wire form, which the replayed audit carries.
func (self *releaseEvidenceV2StartupHistory) releaseCapSafeHarborReplayEntry(observed *releaseDecisionChainV2Observation, operator releaseDecisionChainV2Operator, claimed DepositAudit) (line, signature string, err error) {
	entry, err := verifiedCapSafeHarborEntry(claimed.CapSafeHarbor, claimed.CapSafeHarborSignature, self.cfg.ChainID, self.cfg.Netuid, operator.noID, observed.boundary.SettlementEpoch)
	if err != nil {
		return "", "", fmt.Errorf("usage audit's cap safe harbor: %w", err)
	}
	if !capSafeHarborCapDeposit(operator.deposit, releaseEffectiveDepositPolicy(observed.priceEntry, self.cfg.Policy.Deposit)) {
		return "", "", errors.New("usage audit applies the cap safe harbor to a deposit that is not the cap in force")
	}
	return capSafeHarborWire(entry)
}

// historicalCapSafeHarborAuditV2 is replay of gatherCapSafeHarborAudit, from the
// entry the decision carried, which must authenticate, the chain facts the decision
// observation read and the retained observation of the last verified usage's
// statement. status is the source epoch's window status at the decision.
func (self *releaseEvidenceV2StartupHistory) historicalCapSafeHarborAuditV2(ctx context.Context, observed *releaseDecisionChainV2Observation, operator releaseDecisionChainV2Operator, claimed DepositAudit, decision *ReleaseMeasurementArtifact, custody *releaseEvidenceV2StartupReferences, status string) (DepositAudit, error) {
	line, signature, err := self.releaseCapSafeHarborReplayEntry(observed, operator, claimed)
	if err != nil {
		return DepositAudit{}, err
	}
	if !operator.harborRead {
		return DepositAudit{}, errors.New("the decision observation did not look for the cap safe harbor's last verified usage")
	}
	epoch := observed.boundary.SettlementEpoch
	policy := releaseEffectiveDepositPolicy(observed.priceEntry, self.cfg.Policy.Deposit)
	source := operator.harborSource
	if source == nil {
		if claimed.HttpObservationHash != "" {
			return DepositAudit{}, errors.New("cap safe harbor audit retains a usage request for an epoch the chain never committed")
		}
		audit := capSafeHarborNoUsageAudit(epoch, observed.sourceEpoch, operator.noID, operator.deposit, operator.convictionBefore, status, line, signature)
		audit.ObservedAtBlock, audit.ArtifactDeadlineBlock = observed.boundary.EVMBlock, operator.usageDeadline
		return audit, ctx.Err()
	}
	usageAudit, err := self.replayDepositUsageCustodyV2(ctx, operator, claimed, decision, custody, observed.sourceEpoch, func(signer common.Address) depositUsageRequest {
		return newDepositUsageRequest(&self.cfg, operator.usageVault, signer, source.rootSigner, source.commit, operator.noID, epoch, source.epoch, source.start, source.startHash, source.end, source.endHash, operator.deposit, operator.convictionBefore, policy, status)
	})
	if err != nil {
		return DepositAudit{}, err
	}
	audit := finishCapSafeHarborAudit(usageAudit, observed.sourceEpoch, policy, line, signature)
	audit.ObservedAtBlock, audit.ArtifactDeadlineBlock, audit.HttpObservationHash = observed.boundary.EVMBlock, operator.usageDeadline, claimed.HttpObservationHash
	return audit, nil
}

// verifyOwnerRecycleCapSafeHarborSource is verifyOwnerRecycleDepositAuditSource for
// an audit that applies the cap safe harbor: weighted by the source epoch's own
// statement, its commit is the source epoch's; otherwise the source epoch's root was
// not committed by the decision and the last verified usage it read is the one the
// chain names.
func verifyOwnerRecycleCapSafeHarborSource(claimed DepositAudit, operator releaseDecisionChainV2Operator, observed *releaseDecisionChainV2Observation) error {
	if operator.usageCommit != nil {
		commit, signer := operator.usageCommit, strings.ToLower(operator.sourceVersion.RootSigner.Hex())
		if claimed.Status != DepositAuditCapSafeHarbor || claimed.UsageSourceEpoch != observed.sourceEpoch || claimed.CommittedArtifactHash != releaseHex32(commit.ledgerHash) || claimed.PayoutRoot != releaseHex32(commit.root) ||
			claimed.RootCommitter != signer || claimed.RootSigner != signer || claimed.RootCommitBlock != commit.block ||
			claimed.SourceStartBlock != observed.sourceStart || claimed.SourceEndBlock != observed.sourceEnd || claimed.SourceStartHash != releaseHex32(observed.sourceStartHash) || claimed.SourceEndHash != releaseHex32(observed.sourceEndHash) {
			return errors.New("owner-recycle cap safe harbor audit differs from its source epoch's commitment or boundaries")
		}
		return nil
	}
	if !operator.harborRead {
		return errors.New("owner-recycle decision observation did not look for the cap safe harbor's last verified usage")
	}
	source := operator.harborSource
	if claimed.CommittedArtifactHash == "" {
		if source != nil {
			return errors.New("owner-recycle cap safe harbor audit finds no usage the chain names")
		}
		return nil
	}
	if source == nil {
		return errors.New("owner-recycle cap safe harbor audit reads usage of an epoch the chain does not name")
	}
	signer := strings.ToLower(source.rootSigner.Hex())
	if claimed.UsageSourceEpoch != source.epoch || claimed.CommittedArtifactHash != releaseHex32(source.commit.ledgerHash) || claimed.PayoutRoot != releaseHex32(source.commit.root) ||
		claimed.RootCommitter != signer || claimed.RootSigner != signer || claimed.RootCommitBlock != source.commit.block ||
		claimed.SourceStartBlock != source.start || claimed.SourceEndBlock != source.end || claimed.SourceStartHash != releaseHex32(source.startHash) || claimed.SourceEndHash != releaseHex32(source.endHash) {
		return errors.New("owner-recycle cap safe harbor audit differs from its last verified usage's commitment or boundaries")
	}
	return nil
}
