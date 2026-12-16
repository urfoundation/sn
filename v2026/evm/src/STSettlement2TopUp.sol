// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {STSettlement2PhaseC} from "./STSettlement2PhaseC.sol";
import {ISTSettlementVault2} from "./interfaces/ISTSettlementVault2.sol";
import {STCoordinator} from "./STCoordinator.sol";

/// @title STSettlement2TopUp
/// @notice The operator top-up upgrade of STSettlement2, built on the live
/// phase C implementation. It adds one call, `topUp`, by which a pool's
/// deposit signer adds alpha its operator paid for to the pool's next
/// unfunded epoch, without the owner's timelocked `assignSurplus`:
///
/// - the operator first gives the alpha to vault2's own coldkey on its
///   deposit hotkey (a `transferStake`), as the owner's make-up route does;
/// - `topUp` then absorbs exactly that position into vault2's escrow
///   (vault2's `absorbStake`, which moves only vault2's coldkey's stake) and
///   assigns exactly the absorbed amount to the pool's next unfunded epoch
///   (vault2's `assignSurplus`, which emits SurplusAssigned).
///
/// It can only add. vault2 assigns surplus to a pool's funding and never
/// takes any away, and `topUp` assigns only what its own absorb moved: the
/// escrow's live stake and its accounted total each grow by exactly that
/// amount, so every other unaccounted stake stays the owner's to assign.
///
/// Every phase C function, event, error and storage slot is phase C's, which
/// this contract inherits unchanged; it declares no storage of its own, so the
/// upgrade moves no live value (evm/layout/STSettlement2TopUp.json).
contract STSettlement2TopUp is STSettlement2PhaseC {
    /// @notice Pool `noId`'s deposit signer added `amount`, absorbed from
    /// vault2's coldkey's stake on the operator's deposit hotkey `hotkey`, to
    /// the funding of the pool's next unfunded epoch `epoch`. vault2 emits
    /// StakeAbsorbed and SurplusAssigned(noId, epoch, amount) in the same call.
    event OperatorTopUp(
        uint256 indexed noId, uint256 indexed epoch, bytes32 indexed hotkey, uint256 amount, address signer
    );

    error TopUpBelowMinimum(uint256 amount, uint256 minAmount);
    error TopUpAccountingMismatch();

    /// @notice Deposit signer, not paused. Absorbs all the stake vault2's
    /// coldkey can move off the operator's deposit hotkey and adds exactly
    /// that amount to pool `noId`'s funding. It enters the funding snapshot of
    /// `epoch`, which must be the pool's next unfunded epoch,
    /// `lastFundedEpoch(noId) + 1`, so a close that lands first refuses the
    /// call instead of funding a later epoch. The caller must be the deposit
    /// signer, and the operator active, of `operatorAt(noId, currentEpoch())`
    /// on the v1 coordinator. vault2 refuses a deposit hotkey that is its
    /// escrow or a pool hotkey (InvalidHotkey) and an empty position
    /// (NothingToAbsorb); an amount below `minAmount` is refused here.
    function topUp(uint256 noId, uint256 epoch, uint256 minAmount)
        external
        whenNotPaused
        returns (uint256 amount)
    {
        ISTSettlementVault2 v = ISTSettlementVault2(vault);
        if (!v.pools(noId).registered) revert UnknownPool();
        if (epoch != v.lastFundedEpoch(noId) + 1) revert InvalidEpoch();
        STCoordinator v1 = STCoordinator(payable(v1Coordinator));
        STCoordinator.OperatorVersion memory op = v1.operatorAt(noId, v1.currentEpoch());
        if (!op.active) revert InactiveOperator();
        if (msg.sender != op.depositSigner) revert Unauthorized();
        uint256 liveBefore = v.liveEscrowStake();
        uint256 accountedBefore = v.escrowAccounted();
        amount = v.absorbStake(op.depositHotkey);
        if (amount < minAmount) revert TopUpBelowMinimum(amount, minAmount);
        v.assignSurplus(noId, amount);
        // Exactly the absorbed amount joined the escrow and its accounted
        // total, so the surplus that was there before is still there.
        if (v.liveEscrowStake() != liveBefore + amount || v.escrowAccounted() != accountedBefore + amount) {
            revert TopUpAccountingMismatch();
        }
        emit OperatorTopUp(noId, epoch, op.depositHotkey, amount, msg.sender);
    }

    /// @notice What a top-up of pool `noId` would do now: the epoch it would
    /// fund, the deposit hotkey whose vault2-owned stake it would absorb, and
    /// the deposit signer that may send it. Reverts UnknownPool for a pool
    /// vault2 does not hold. Whether the operator is active is
    /// `operatorAt(noId, currentEpoch()).active` on the v1 coordinator.
    function topUpTarget(uint256 noId) external view returns (uint256 epoch, bytes32 hotkey, address signer) {
        ISTSettlementVault2 v = ISTSettlementVault2(vault);
        if (!v.pools(noId).registered) revert UnknownPool();
        STCoordinator v1 = STCoordinator(payable(v1Coordinator));
        STCoordinator.OperatorVersion memory op = v1.operatorAt(noId, v1.currentEpoch());
        return (v.lastFundedEpoch(noId) + 1, op.depositHotkey, op.depositSigner);
    }
}
