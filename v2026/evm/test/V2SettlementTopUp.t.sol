// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {TimelockController} from "@openzeppelin/contracts/governance/TimelockController.sol";
import {Initializable} from "@openzeppelin/contracts-upgradeable/proxy/utils/Initializable.sol";
import {IERC1967} from "@openzeppelin/contracts/interfaces/IERC1967.sol";
import {ERC1967Utils} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Utils.sol";
import {SafeCast} from "@openzeppelin/contracts/utils/math/SafeCast.sol";

import {V2StackBase} from "./utils/V2StackBase.sol";
import {V2TreeHelper} from "./utils/V2TreeHelper.sol";
import {STCoordinator} from "../src/STCoordinator.sol";
import {STSettlement2PhaseC} from "../src/STSettlement2PhaseC.sol";
import {STSettlement2TopUp} from "../src/STSettlement2TopUp.sol";
import {ISTSettlement2} from "../src/interfaces/ISTSettlement2.sol";
import {ISTSettlementVault2} from "../src/interfaces/ISTSettlementVault2.sol";

/// @dev The operator top-up upgrade of STSettlement2 on the whole stack: the
///      real v1 coordinator and vault, the real vault2 and the proxy upgraded
///      from phase A to phase C, as mainnet runs, then to the top-up
///      implementation. A pool's deposit signer gives alpha to vault2's
///      coldkey on its deposit hotkey and calls topUp, which absorbs exactly
///      that position and assigns exactly that amount to the pool's next
///      unfunded epoch. TU-1 to TU-4 cover who may call, TU-5 to TU-8 which
///      epoch and what amount, TU-9 to TU-13 that it only adds, TU-14 the
///      accounting under fuzzing, TU-15 the view, and TU-16 to TU-19 the
///      upgrade. V2SettlementTopUpRegression.t.sol reruns the phase A, phase C
///      and timelock suites on this implementation.
contract V2SettlementTopUpTest is V2StackBase {
    uint256 internal constant DELAY = 72 hours;
    // STSettlement2's layout ends with its gap at slots 7 to 49; phase C's
    // mapping takes slot 50 and the top-up implementation adds no slot.
    uint256 internal constant SWEEPS_SLOT = 50;
    bytes32 internal constant WALLET_COLDKEY = keccak256("operator-1-alpha-wallet-coldkey");
    bytes32 internal constant DEPOSIT3 = keccak256("deposit-3");

    address internal wallet = makeAddr("operator-1-alpha-wallet");
    STSettlement2TopUp internal topUp;

    function setUp() public virtual override {
        super.setUp();
        _registerV2Pool(NO1, V2_POOL1, V2_POOL1_UID);
        _registerV2Pool(NO2, V2_POOL2, V2_POOL2_UID);
        vm.startPrank(owner);
        settlement.upgradeToAndCall(address(new STSettlement2PhaseC()), "");
        settlement.upgradeToAndCall(_newTopUpImplementation(), "");
        vm.stopPrank();
        topUp = STSettlement2TopUp(payable(address(settlement)));
        staking.setColdkey(wallet, WALLET_COLDKEY);
    }

    // ------------------------------------------------------------------
    // Helpers
    // ------------------------------------------------------------------

    /// @dev The top-up implementation under test. V2SettlementCtfTopUpRegression.t.sol
    ///      reruns this suite on STSettlement2CtfTopUp, which keeps topUp.
    function _newTopUpImplementation() internal virtual returns (address) {
        return address(new STSettlement2TopUp());
    }

    /// @dev The operator's alpha wallet holds `amount` on deposit hotkey
    ///      `hotkey` and gives it to vault2's coldkey there, as
    ///      `st demand-transfer-stake` does on mainnet.
    function _give(bytes32 hotkey, uint256 amount) internal {
        staking.setStake(hotkey, WALLET_COLDKEY, staking.stakes(hotkey, WALLET_COLDKEY) + amount);
        vm.prank(wallet);
        staking.transferStake(V2_SELF, hotkey, NETUID, NETUID, amount);
    }

    /// @dev vault2's coldkey holds `amount` on the v1 escrow hotkey and a
    ///      stranger absorbs it: surplus that no top-up may spend.
    function _otherSurplus(uint256 amount) internal {
        staking.setStake(ESCROW_HOTKEY, V2_SELF, staking.stakes(ESCROW_HOTKEY, V2_SELF) + amount);
        vm.prank(stranger);
        vault2.absorbStake(ESCROW_HOTKEY);
    }

    function _surplus() internal view returns (uint256) {
        return vault2.liveEscrowStake() - vault2.escrowAccounted();
    }

    function _next(uint256 noId) internal view returns (uint256) {
        return vault2.lastFundedEpoch(noId) + 1;
    }

    function _implementation() internal view returns (address) {
        return address(uint160(uint256(vm.load(address(settlement), ERC1967Utils.IMPLEMENTATION_SLOT))));
    }

    /// @dev Schedules operator NO1's next version, effective at the next epoch.
    function _scheduleNo1(bytes32 depositHotkey, address depositSigner, bool active)
        internal
        returns (uint256)
    {
        uint256 effective = coordinator.currentEpoch() + 1;
        vm.prank(owner);
        coordinator.scheduleOperator(
            NO1, depositHotkey, depositSigner, rootSigner1, active, SafeCast.toUint64(effective)
        );
        return effective;
    }

    function _expectUnauthorized(address caller, uint256 epoch) internal {
        vm.prank(caller);
        vm.expectRevert(ISTSettlement2.Unauthorized.selector);
        topUp.topUp(NO1, epoch, 0);
    }

    // ------------------------------------------------------------------
    // TU-1 to TU-4: who may call
    // ------------------------------------------------------------------

    // TU-1: the deposit signer tops up the pool's next epoch with exactly the
    // stake its wallet gave vault2's coldkey on the deposit hotkey. vault2
    // emits StakeAbsorbed and SurplusAssigned, the proxy OperatorTopUp; the
    // next close snapshots the top-up with its own capture, and the epoch
    // already funded keeps its snapshot. The call writes no coordinator
    // storage.
    function test_TU1_depositSignerTopsUpTheNextEpoch() public {
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        assertEq(next, FIRST_EPOCH + 1);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);
        assertEq(staking.stakes(DEPOSIT1, WALLET_COLDKEY), 0);

        vm.record();
        vm.expectEmit(address(vault2));
        emit ISTSettlementVault2.StakeAbsorbed(DEPOSIT1, 500, 500, address(settlement));
        vm.expectEmit(address(vault2));
        emit ISTSettlementVault2.SurplusAssigned(NO1, next, 500);
        vm.expectEmit(address(settlement));
        emit STSettlement2TopUp.OperatorTopUp(NO1, next, DEPOSIT1, 500, depositSigner1);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 500), 500);
        (, bytes32[] memory writes) = vm.accesses(address(settlement));
        assertEq(writes.length, 0, "topUp writes no coordinator storage");

        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 0);
        assertEq(_surplus(), 0);
        assertEq(vault2.capturedTotal(NO1), 1_500);
        assertEq(vault2.escrowAccounted(), 1_500);
        assertEq(vault2.liveEscrowStake(), 1_500);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH), 1_000);
        assertEq(vault2.lastFundedEpoch(NO1), FIRST_EPOCH);
        assertTrue(vault2.conservationHolds());

        _accrueV2(V2_POOL1, 50);
        _closeV2(next, NO1);
        assertEq(vault2.fundedThrough(NO1, next), 1_550);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH), 1_000);
        assertTrue(vault2.conservationHolds());
    }

    // TU-2: no one but the pool's deposit signer may top it up: not the owner
    // (the timelock on mainnet), the pool's root signer, an auditor, another
    // operator's deposit signer, a stranger, or the proxy itself. Nothing
    // moves.
    function test_TU2_onlyThePoolsDepositSignerMayTopUp() public {
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        address[6] memory callers =
            [owner, rootSigner1, auditor1, depositSigner2, stranger, address(settlement)];
        for (uint256 i; i < callers.length; i++) {
            _expectUnauthorized(callers[i], next);
        }
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);
        assertEq(vault2.capturedTotal(NO1), 0);
        assertEq(vault2.escrowAccounted(), 0);

        // Operator 2's signer tops up only operator 2's pool, from its own
        // deposit hotkey: operator 1's stake stays where it is.
        _give(DEPOSIT2, 70);
        uint256 next2 = _next(NO2);
        vm.prank(depositSigner2);
        assertEq(topUp.topUp(NO2, next2, 70), 70);
        assertEq(vault2.capturedTotal(NO2), 70);
        assertEq(vault2.capturedTotal(NO1), 0);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);
    }

    // TU-3: authority follows the v1 coordinator's operator version of the
    // current epoch: after a rotation takes effect the previous deposit signer
    // is refused and the new one may call; before it, the reverse.
    function test_TU3_aRotationMovesTheAuthorityAtItsEffectiveEpoch() public {
        address rotated = makeAddr("deposit-signer-1-rotated");
        uint256 effective = _scheduleNo1(DEPOSIT1, rotated, true);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        (,, address signer) = topUp.topUpTarget(NO1);
        assertEq(signer, depositSigner1);
        _expectUnauthorized(rotated, next);

        vm.roll(coordinator.epochStartBlock(effective));
        (,, signer) = topUp.topUpTarget(NO1);
        assertEq(signer, rotated);
        _expectUnauthorized(depositSigner1, next);
        vm.prank(rotated);
        assertEq(topUp.topUp(NO1, next, 500), 500);
        assertEq(vault2.capturedTotal(NO1), 500);
    }

    // TU-4: an operator the v1 coordinator holds inactive cannot top up, even
    // with its own signer; and a top-up absorbs only the current version's
    // deposit hotkey, so stake left on a rotated-out hotkey stays there.
    function test_TU4_inactiveOperatorsAndRotatedHotkeys() public {
        uint256 effective = _scheduleNo1(DEPOSIT3, depositSigner1, true);
        _give(DEPOSIT1, 500);
        _give(DEPOSIT3, 30);
        vm.roll(coordinator.epochStartBlock(effective));
        uint256 next = _next(NO1);
        (, bytes32 hotkey,) = topUp.topUpTarget(NO1);
        assertEq(hotkey, DEPOSIT3);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 0), 30);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500, "the old hotkey's stake is not absorbed");

        uint256 off = _scheduleNo1(DEPOSIT3, depositSigner1, false);
        vm.roll(coordinator.epochStartBlock(off));
        _give(DEPOSIT3, 40);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlement2.InactiveOperator.selector);
        topUp.topUp(NO1, next, 0);
        assertEq(staking.stakes(DEPOSIT3, V2_SELF), 40);
        assertEq(vault2.capturedTotal(NO1), 30);
    }

    // ------------------------------------------------------------------
    // TU-5 to TU-8: which epoch and what amount
    // ------------------------------------------------------------------

    // TU-5: refused while the v1 coordinator is paused, as close and commit
    // are; it works again once the owner unpauses.
    function test_TU5_refusedWhileV1IsPaused() public {
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        vm.prank(guardian);
        coordinator.setPaused(true);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlement2.SettlementPaused.selector);
        topUp.topUp(NO1, next, 0);
        vm.prank(owner);
        coordinator.setPaused(false);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 0), 500);
    }

    // TU-6: the named epoch must be the pool's next unfunded epoch, so a close
    // that lands between the signature and the call turns the top-up into a
    // refusal instead of funding the epoch after; a pool vault2 does not hold
    // is refused whatever the epoch.
    function test_TU6_onlyThePoolsNextUnfundedEpoch() public {
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        assertEq(next, FIRST_EPOCH);
        uint256[3] memory wrong = [next + 1, next - 1, 0];
        for (uint256 i; i < wrong.length; i++) {
            vm.prank(depositSigner1);
            vm.expectRevert(ISTSettlement2.InvalidEpoch.selector);
            topUp.topUp(NO1, wrong[i], 0);
        }
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlement2.UnknownPool.selector);
        topUp.topUp(99, next, 0);

        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlement2.InvalidEpoch.selector);
        topUp.topUp(NO1, next, 0);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH), 1_000);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);

        // With closes behind, the next unfunded epoch is the first missed one:
        // the next close defers it with the top-up in its snapshot.
        vm.roll(_end(FIRST_EPOCH + 2));
        assertEq(_next(NO1), FIRST_EPOCH + 1);
        vm.prank(depositSigner1);
        topUp.topUp(NO1, FIRST_EPOCH + 1, 0);
        vm.prank(stranger);
        settlement.closeOperatorEpoch(FIRST_EPOCH + 2, NO1);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH + 1), 1_500);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH + 2), 1_500);
    }

    // TU-7: nothing to absorb is refused by vault2: no stake at all, or stake
    // the wallet still holds itself on the deposit hotkey (it never gave it to
    // vault2's coldkey).
    function test_TU7_nothingToAbsorbIsRefused() public {
        uint256 next = _next(NO1);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlementVault2.NothingToAbsorb.selector);
        topUp.topUp(NO1, next, 0);

        staking.setStake(DEPOSIT1, WALLET_COLDKEY, 500);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlementVault2.NothingToAbsorb.selector);
        topUp.topUp(NO1, next, 0);
        assertEq(staking.stakes(DEPOSIT1, WALLET_COLDKEY), 500);
        assertEq(vault2.capturedTotal(NO1), 0);
    }

    // TU-8: the caller's minimum holds: an absorb that moves less reverts the
    // whole call, so the stake stays on the deposit hotkey. The runtime's
    // one-rao-short escrow read assigns what escrow actually gained.
    function test_TU8_theMinimumAndTheEscrowsActualGain() public {
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        vm.prank(depositSigner1);
        vm.expectRevert(abi.encodeWithSelector(STSettlement2TopUp.TopUpBelowMinimum.selector, 500, 501));
        topUp.topUp(NO1, next, 501);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);
        assertEq(vault2.capturedTotal(NO1), 0);

        staking.setMoveStakeShortfall(1);
        vm.prank(depositSigner1);
        vm.expectRevert(abi.encodeWithSelector(STSettlement2TopUp.TopUpBelowMinimum.selector, 499, 500));
        topUp.topUp(NO1, next, 500);
        vm.expectEmit(address(vault2));
        emit ISTSettlementVault2.SurplusAssigned(NO1, next, 499);
        vm.expectEmit(address(settlement));
        emit STSettlement2TopUp.OperatorTopUp(NO1, next, DEPOSIT1, 499, depositSigner1);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 499), 499);
        assertEq(vault2.capturedTotal(NO1), 499);
        assertEq(_surplus(), 0);
        assertTrue(vault2.conservationHolds());
    }

    // ------------------------------------------------------------------
    // TU-9 to TU-13: it only adds
    // ------------------------------------------------------------------

    // TU-9: surplus that is already in vault2 stays unassigned: the top-up
    // spends only its own absorb, and the owner still assigns the rest.
    function test_TU9_otherSurplusIsNeverSpent() public {
        _otherSurplus(300);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        assertEq(_surplus(), 300);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 0), 500);
        assertEq(_surplus(), 300);
        assertEq(vault2.capturedTotal(NO1), 500);

        vm.prank(owner);
        topUp.assignSurplus(NO1, next, 300);
        assertEq(_surplus(), 0);
        assertEq(vault2.capturedTotal(NO1), 800);
        assertTrue(vault2.conservationHolds());
    }

    // TU-10: another pool's funding, snapshots and roots are untouched.
    function test_TU10_otherPoolsAreUntouched() public {
        _accrueV2(V2_POOL2, 900);
        _closeV2(FIRST_EPOCH, NO2);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        vm.prank(depositSigner1);
        topUp.topUp(NO1, next, 0);
        assertEq(vault2.capturedTotal(NO2), 900);
        assertEq(vault2.fundedThrough(NO2, FIRST_EPOCH), 900);
        assertEq(vault2.lastFundedEpoch(NO2), FIRST_EPOCH);
        assertEq(vault2.capturedTotal(NO1), 500);
        assertEq(vault2.lastFundedEpoch(NO1), FIRST_EPOCH - 1);
    }

    // TU-11: the deposit alpha the coordinator stages on the same deposit
    // hotkey is the coordinator's coldkey's, which vault2 never absorbs: it
    // stays, and the deposit after the top-up still goes through.
    function test_TU11_theCoordinatorsStagedDepositIsUntouched() public {
        _pushDeposit(NO1, 400);
        uint256 staged = staking.stakes(DEPOSIT1, COORD_COLDKEY);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 0), 500);
        assertEq(staking.stakes(DEPOSIT1, COORD_COLDKEY), staged);
        vm.prank(depositSigner1);
        coordinator.deposit(NO1, 400, 0, SafeCast.toUint64(block.number + 10));
        assertEq(coordinator.epochDeposits(coordinator.currentEpoch(), NO1), 400);
        assertEq(vault2.capturedTotal(NO1), 500);
    }

    // TU-12: the known limitation, a delay and never a loss. Anyone may absorb
    // the deposit hotkey's vault2-owned stake before the operator's top-up;
    // it then sits as ordinary surplus, the top-up finds nothing, and only
    // the owner's timelocked assignSurplus places it (the route before this
    // upgrade).
    function test_TU12_aThirdPartyAbsorbOnlyDelays() public {
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        vm.prank(stranger);
        assertEq(vault2.absorbStake(DEPOSIT1), 500);
        assertEq(_surplus(), 500);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlementVault2.NothingToAbsorb.selector);
        topUp.topUp(NO1, next, 0);
        assertEq(vault2.capturedTotal(NO1), 0);
        vm.prank(owner);
        topUp.assignSurplus(NO1, next, 500);
        assertEq(vault2.capturedTotal(NO1), 500);
        assertEq(_surplus(), 0);
    }

    // TU-13: an absorb or assignment that does not move exactly the top-up
    // fails the whole call, and the stake stays on the deposit hotkey. vault2
    // refuses a runtime move that debits the source by more than it moves
    // (RuntimeAccountingMismatch); and should the escrow's live stake or its
    // accounted total ever not grow by exactly the absorbed amount (here a
    // mocked liveEscrowStake read), topUp itself refuses.
    function test_TU13_anAccountingMismatchRevertsEverything() public {
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        _give(DEPOSIT1, 500);
        uint256 next = _next(NO1);
        staking.setMoveStakeSourceResidue(1);
        vm.prank(depositSigner1);
        vm.expectRevert(ISTSettlementVault2.RuntimeAccountingMismatch.selector);
        topUp.topUp(NO1, next, 0);
        staking.setMoveStakeSourceResidue(0);

        vm.mockCall(
            address(vault2),
            abi.encodeCall(ISTSettlementVault2.liveEscrowStake, ()),
            abi.encode(uint256(1_000))
        );
        vm.prank(depositSigner1);
        vm.expectRevert(STSettlement2TopUp.TopUpAccountingMismatch.selector);
        topUp.topUp(NO1, next, 0);
        vm.clearMockedCalls();
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 500);
        assertEq(vault2.capturedTotal(NO1), 1_000);
        assertEq(vault2.escrowAccounted(), 1_000);

        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, 0), 500);
        assertEq(vault2.capturedTotal(NO1), 1_500);
    }

    // ------------------------------------------------------------------
    // TU-14: accounting, fuzzed
    // ------------------------------------------------------------------

    // TU-14: for any top-up and any other surplus, the escrow's live stake and
    // its accounted total grow by exactly the top-up, the surplus is
    // unchanged, the pool's funding grows by it, and the next close snapshots
    // the previous funding plus its capture plus the top-up.
    function testFuzz_TU14_theAccountingAddsExactlyTheTopUp(uint64 captured, uint64 other, uint64 amount)
        public
    {
        captured = SafeCast.toUint64(bound(captured, 1, 1e15));
        other = SafeCast.toUint64(bound(other, 0, 1e15));
        amount = SafeCast.toUint64(bound(amount, 1, 1e15));
        _accrueV2(V2_POOL1, captured);
        _closeV2(FIRST_EPOCH, NO1);
        if (other != 0) _otherSurplus(other);
        _give(DEPOSIT1, amount);
        uint256 live = vault2.liveEscrowStake();
        uint256 accounted = vault2.escrowAccounted();
        uint256 surplus = _surplus();
        uint256 next = _next(NO1);

        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, next, amount), amount);
        assertEq(vault2.liveEscrowStake(), live + amount);
        assertEq(vault2.escrowAccounted(), accounted + amount);
        assertEq(_surplus(), surplus);
        assertEq(vault2.capturedTotal(NO1), uint256(captured) + amount);
        assertEq(vault2.totalCaptured(), uint256(captured) + amount);

        _accrueV2(V2_POOL1, 77);
        _closeV2(next, NO1);
        assertEq(vault2.fundedThrough(NO1, next), uint256(captured) + 77 + amount);
        assertTrue(vault2.conservationHolds());
    }

    // ------------------------------------------------------------------
    // TU-15: the view
    // ------------------------------------------------------------------

    // TU-15: topUpTarget names the epoch a top-up funds now, the deposit
    // hotkey it absorbs and the signer that may send it; an unknown pool
    // reverts.
    function test_TU15_topUpTarget() public {
        (uint256 epoch, bytes32 hotkey, address signer) = topUp.topUpTarget(NO1);
        assertEq(epoch, FIRST_EPOCH);
        assertEq(hotkey, DEPOSIT1);
        assertEq(signer, depositSigner1);
        (epoch, hotkey, signer) = topUp.topUpTarget(NO2);
        assertEq(epoch, FIRST_EPOCH);
        assertEq(hotkey, DEPOSIT2);
        assertEq(signer, depositSigner2);
        _closeV2(FIRST_EPOCH, NO1);
        (epoch,,) = topUp.topUpTarget(NO1);
        assertEq(epoch, FIRST_EPOCH + 1);
        vm.expectRevert(ISTSettlement2.UnknownPool.selector);
        topUp.topUpTarget(99);
    }

    // ------------------------------------------------------------------
    // TU-16 to TU-19: the upgrade
    // ------------------------------------------------------------------

    // TU-16, S-9: an upgrade from phase C keeps every stored value, the v1
    // sweep record and a half-approved pending root included, and every phase
    // C call keeps working through the new implementation.
    function test_TU16_upgradeFromPhaseCKeepsEveryStoredValueAndCall() public {
        STSettlement2PhaseC phaseC = STSettlement2PhaseC(payable(address(settlement)));
        address phaseCImplementation = address(new STSettlement2PhaseC());
        vm.prank(owner);
        phaseC.upgradeToAndCall(phaseCImplementation, "");
        address auditor2 = makeAddr("auditor-2");
        address[] memory list = new address[](2);
        (list[0], list[1]) = (auditor1, auditor2);
        vm.prank(owner);
        phaseC.setAuditors(list, 2);
        V2TreeHelper.Node[][] memory levels = V2TreeHelper.build(_keys(ALICE, BOB), _values(600, 400));
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        _commitV2(FIRST_EPOCH, NO1, rootSigner1, levels, 2);
        _approveV2(NO1, auditor1);
        // phase C's sweep record, in its slot-50 mapping: the v1 root of the
        // same epoch, committed in the same window
        bytes32 sweepRoot = vault.payoutLeaf(V2_SELF, 10_000);
        vm.prank(rootSigner1);
        coordinator.commitOperatorRoot(FIRST_EPOCH, NO1, sweepRoot, keccak256("sweep"));
        vm.prank(owner);
        phaseC.recordV1Sweep(NO1, FIRST_EPOCH, keccak256("sweep"));
        bytes32[] memory before = new bytes32[](SWEEPS_SLOT + 1);
        for (uint256 i; i <= SWEEPS_SLOT; i++) {
            before[i] = vm.load(address(settlement), bytes32(i));
        }
        bytes32 sweepSlot = keccak256(abi.encode(NO1, SWEEPS_SLOT));
        bytes32[3] memory sweepWords = [
            vm.load(address(settlement), sweepSlot),
            vm.load(address(settlement), bytes32(uint256(sweepSlot) + 1)),
            vm.load(address(settlement), bytes32(uint256(sweepSlot) + 2))
        ];

        address next = _newTopUpImplementation();
        vm.expectEmit(true, true, true, true, address(settlement));
        emit IERC1967.Upgraded(next);
        vm.prank(owner);
        phaseC.upgradeToAndCall(next, "");

        assertEq(_implementation(), next);
        for (uint256 i; i <= SWEEPS_SLOT; i++) {
            assertEq(vm.load(address(settlement), bytes32(i)), before[i]);
        }
        for (uint256 i; i < 3; i++) {
            assertEq(vm.load(address(settlement), bytes32(uint256(sweepSlot) + i)), sweepWords[i]);
        }
        (uint64 sweepEpoch, bytes32 recordedRoot,) = topUp.v1Sweep(NO1);
        assertEq(sweepEpoch, FIRST_EPOCH);
        assertEq(recordedRoot, sweepRoot);
        assertEq(topUp.owner(), owner);
        assertEq(topUp.auditors(), list);
        assertEq(topUp.approvalCount(NO1), 1);
        assertTrue(topUp.hasApproved(NO1, auditor1));
        assertEq(vault2.coordinator(), address(settlement));

        _approveV2(NO1, auditor2);
        assertEq(_finalizeV2(NO1), 0);
        assertEq(vault2.finalizedTotal(NO1), 1_000);
        _give(DEPOSIT1, 25);
        uint256 nextEpoch = _next(NO1);
        vm.prank(depositSigner1);
        topUp.topUp(NO1, nextEpoch, 25);
        _accrueV2(V2_POOL1, 70);
        assertEq(_closeV2(FIRST_EPOCH + 1, NO1), 70);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH + 1), 1_095);
    }

    // TU-17: the mainnet route. The timelock owns the proxy; the Safe (here
    // `owner`) schedules upgradeToAndCall(topUp, 0x), anyone executes it after
    // 72 h, and nothing changes before. The timelock keeps every owner call.
    function test_TU17_theUpgradeGoesThroughTheTimelock() public {
        address phaseCLive = address(new STSettlement2PhaseC());
        vm.prank(owner);
        settlement.upgradeToAndCall(phaseCLive, "");
        address[] memory proposers = new address[](1);
        proposers[0] = owner;
        address[] memory executors = new address[](1);
        executors[0] = address(0);
        TimelockController timelock = new TimelockController(DELAY, proposers, executors, address(0));
        vm.prank(owner);
        settlement.transferOwnership(address(timelock));
        address phaseCImplementation = _implementation();

        address next = _newTopUpImplementation();
        bytes memory data = abi.encodeCall(settlement.upgradeToAndCall, (next, ""));
        vm.prank(owner);
        timelock.schedule(address(settlement), 0, data, bytes32(0), bytes32(0), DELAY);
        _give(DEPOSIT1, 500);
        vm.prank(depositSigner1);
        (bool ok,) = address(settlement).call(abi.encodeCall(STSettlement2TopUp.topUp, (NO1, FIRST_EPOCH, 0)));
        assertFalse(ok, "no top-up before the upgrade executes");
        vm.expectRevert();
        timelock.execute(address(settlement), 0, data, bytes32(0), bytes32(0));
        assertEq(_implementation(), phaseCImplementation);

        vm.warp(block.timestamp + DELAY);
        vm.prank(stranger);
        timelock.execute(address(settlement), 0, data, bytes32(0), bytes32(0));
        assertEq(_implementation(), next);
        assertEq(topUp.owner(), address(timelock));
        vm.prank(depositSigner1);
        assertEq(topUp.topUp(NO1, FIRST_EPOCH, 0), 500);
        // The owner calls stay the timelock's, and a top-up gives it no new one.
        vm.prank(owner);
        vm.expectRevert();
        topUp.assignSurplus(NO1, FIRST_EPOCH, 1);
        _expectUnauthorized(address(timelock), FIRST_EPOCH);
    }

    // TU-18, S-1: the implementation's initializers stay disabled, and the
    // upgraded proxy cannot be initialized again.
    function test_TU18_initializersStayDisabled() public {
        vm.expectEmit(
            true, true, true, true, vm.computeCreateAddress(address(this), vm.getNonce(address(this)))
        );
        emit Initializable.Initialized(type(uint64).max);
        STSettlement2TopUp implementation_ = STSettlement2TopUp(payable(_newTopUpImplementation()));
        address[] memory list = new address[](1);
        list[0] = auditor1;
        vm.expectRevert(Initializable.InvalidInitialization.selector);
        implementation_.initialize(owner, address(coordinator), address(vault2), list, 1);
        vm.expectRevert(Initializable.InvalidInitialization.selector);
        topUp.initialize(stranger, address(coordinator), address(vault2), list, 1);
        assertEq(topUp.owner(), owner);
    }

    // TU-19, S-SIZE: within EIP-170 and EIP-3860.
    function test_TU19_implementationFitsTheCodeSizeLimits() public {
        assertLt(_newTopUpImplementation().code.length, 24_576);
        assertLt(type(STSettlement2TopUp).creationCode.length, 49_152);
    }
}
