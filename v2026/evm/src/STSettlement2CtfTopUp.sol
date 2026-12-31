// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {STSettlement2Ctf} from "./STSettlement2Ctf.sol";
import {ISTSettlementVault2} from "./interfaces/ISTSettlementVault2.sol";
import {STCoordinator} from "./STCoordinator.sol";

/// @title STSettlement2CtfTopUp
/// @notice The capture the flag upgrade of STSettlement2 (CAPTURETHEFLAG.md
/// §3.1) for a proxy that runs the operator top-up implementation, as mainnet
/// has since 2026-12-19 (STSettlement2TopUp, evm/src/STSettlement2TopUp.sol).
/// STSettlement2Ctf alone would replace that implementation and drop topUp, so
/// this contract is STSettlement2Ctf, inherited unchanged, plus the top-up
/// implementation's two calls, restated from it:
///
/// - `topUp`: a provider pool's deposit signer adds the alpha its operator
///   gave vault2's coldkey on its deposit hotkey to the pool's next unfunded
///   epoch, absorbing exactly that position and assigning exactly the
///   absorbed amount, as STSettlement2TopUp does;
/// - `topUpTarget`: the view of what a top-up would do now.
///
/// Each keeps STSettlement2TopUp's behaviour, event and errors for every
/// provider pool id. The one difference: both refuse an id from 2^32, a CTF
/// pool's (NoIdOutOfRange). A CTF pool is funded by its UID's emission and the
/// carry's return (CAPTURETHEFLAG.md §4.5, §4.6), never by an operator top-up,
/// and no v1 operator's deposit signer may fund another operator's CTF pool.
/// The owner's timelocked `assignSurplus` still serves every pool.
///
/// It declares no storage. STSettlement2Ctf's layout, phase C's slots 0 to 50
/// and the census mapping at slot 51, is this contract's, and phase C's is the
/// top-up implementation's, so the upgrade from it moves no live value and
/// only adds slot 51 (evm/layout/STSettlement2CtfTopUp.json).
contract STSettlement2CtfTopUp is STSettlement2Ctf {
    /// @dev STSettlement2Ctf's CTF_POOL_BASE, which is private to it: pool ids
    /// from here on are CTF pools.
    uint256 private constant FIRST_CTF_POOL_ID = 1 << 32;

    /// @notice Pool `noId`'s deposit signer added `amount`, absorbed from
    /// vault2's coldkey's stake on the operator's deposit hotkey `hotkey`, to
    /// the funding of the pool's next unfunded epoch `epoch`. vault2 emits
    /// StakeAbsorbed and SurplusAssigned(noId, epoch, amount) in the same call.
    event OperatorTopUp(
        uint256 indexed noId, uint256 indexed epoch, bytes32 indexed hotkey, uint256 amount, address signer
    );

    error TopUpBelowMinimum(uint256 amount, uint256 minAmount);
    error TopUpAccountingMismatch();

    /// @notice Deposit signer, not paused. STSettlement2TopUp's: absorbs all
    /// the stake vault2's coldkey can move off the operator's deposit hotkey
    /// and adds exactly that amount to provider pool `noId`'s funding. It
    /// enters the funding snapshot of `epoch`, which must be the pool's next
    /// unfunded epoch, `lastFundedEpoch(noId) + 1`, so a close that lands
    /// first refuses the call instead of funding a later epoch. The caller must
    /// be the deposit signer, and the operator active, of
    /// `operatorAt(noId, currentEpoch())` on the v1 coordinator. A CTF pool's
    /// id, from 2^32, is refused (NoIdOutOfRange). vault2 refuses a deposit
    /// hotkey that is its escrow or a pool hotkey (InvalidHotkey) and an empty
    /// position (NothingToAbsorb); an amount below `minAmount` is refused here.
    function topUp(uint256 noId, uint256 epoch, uint256 minAmount)
        external
        whenNotPaused
        returns (uint256 amount)
    {
        if (noId >= FIRST_CTF_POOL_ID) revert NoIdOutOfRange();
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

    /// @notice STSettlement2TopUp's: what a top-up of provider pool `noId`
    /// would do now: the epoch it would fund, the deposit hotkey whose
    /// vault2-owned stake it would absorb, and the deposit signer that may send
    /// it. Reverts NoIdOutOfRange for a CTF pool's id and UnknownPool for a
    /// pool vault2 does not hold. Whether the operator is active is
    /// `operatorAt(noId, currentEpoch()).active` on the v1 coordinator.
    function topUpTarget(uint256 noId) external view returns (uint256 epoch, bytes32 hotkey, address signer) {
        if (noId >= FIRST_CTF_POOL_ID) revert NoIdOutOfRange();
        ISTSettlementVault2 v = ISTSettlementVault2(vault);
        if (!v.pools(noId).registered) revert UnknownPool();
        STCoordinator v1 = STCoordinator(payable(v1Coordinator));
        STCoordinator.OperatorVersion memory op = v1.operatorAt(noId, v1.currentEpoch());
        return (v.lastFundedEpoch(noId) + 1, op.depositHotkey, op.depositSigner);
    }
}
