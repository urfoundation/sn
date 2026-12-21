// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {TimelockController} from "@openzeppelin/contracts/governance/TimelockController.sol";
import {Initializable} from "@openzeppelin/contracts-upgradeable/proxy/utils/Initializable.sol";
import {OwnableUpgradeable} from "@openzeppelin/contracts-upgradeable/access/OwnableUpgradeable.sol";
import {UUPSUpgradeable} from "@openzeppelin/contracts-upgradeable/proxy/utils/UUPSUpgradeable.sol";
import {IERC1967} from "@openzeppelin/contracts/interfaces/IERC1967.sol";
import {ERC1967Utils} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Utils.sol";
import {SafeCast} from "@openzeppelin/contracts/utils/math/SafeCast.sol";

import {V2CtfBase} from "./utils/V2CtfBase.sol";
import {V2TreeHelper} from "./utils/V2TreeHelper.sol";
import {STSettlement2TopUp} from "../src/STSettlement2TopUp.sol";
import {STSettlement2Ctf} from "../src/STSettlement2Ctf.sol";
import {STSettlement2CtfTopUp} from "../src/STSettlement2CtfTopUp.sol";
import {ISTSettlement2} from "../src/interfaces/ISTSettlement2.sol";
import {ISTSettlementVault2} from "../src/interfaces/ISTSettlementVault2.sol";

/// @dev STSettlement2CtfTopUp, the capture the flag upgrade for a proxy on
///      the operator top-up implementation, on the whole stack along mainnet's
///      route: phase A, then the top-up implementation (held as
///      phaseCImplementation, the live one), then this one. CTU-1 and CTU-2
///      cover the upgrade from the live implementation and the layout slot by
///      slot, CTU-3 the initializers, upgrades and size, CTU-4 the folded
///      timelock operation from the live implementation with a top-up after it,
///      CTU-5 and CTU-6 the CTF pool's refusal of topUp and a top-up's
///      separation from it, and CTU-7 re-entry during a top-up and a
///      registration. V2SettlementCtfTopUpRegression.t.sol reruns every suite of
///      both parents on this implementation.
contract V2SettlementCtfTopUpTest is V2CtfBase {
    uint256 internal constant DELAY = 72 hours;
    // STSettlement2's slots 0 to 49, phase C's mapping at 50, the census at 51.
    uint256 internal constant SWEEPS_SLOT = 50;
    uint256 internal constant CENSUS_SLOT = 51;
    // OpenZeppelin's ERC-7201 slots, kept by every implementation.
    bytes32 internal constant OWNABLE_SLOT =
        0x9016d09d72d40fdae2fd8ceac6b6234c7706214fd39c1cd1e609a0528c199300;
    bytes32 internal constant INITIALIZABLE_SLOT =
        0xf0c57e16840df040f15088dc2f81fe391c3923bec73e23a9662efc9c229c6a00;
    bytes32 internal constant CENSUS = keccak256("ctf census header");
    bytes32 internal constant ARTIFACT = keccak256("v1 sweep record");
    bytes32 internal constant WALLET_COLDKEY = keccak256("operator-1-alpha-wallet-coldkey");

    address internal wallet = makeAddr("operator-1-alpha-wallet");
    STSettlement2CtfTopUp internal ctfTopUp;

    function setUp() public override {
        super.setUp();
        ctfTopUp = STSettlement2CtfTopUp(payable(address(settlement)));
        staking.setColdkey(wallet, WALLET_COLDKEY);
    }

    function _newLiveImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }

    function _newCtfImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }

    // ------------------------------------------------------------------
    // Helpers
    // ------------------------------------------------------------------

    /// @dev The operator's alpha wallet holds `amount` on deposit hotkey
    ///      `hotkey` and gives it to vault2's coldkey there.
    function _give(bytes32 hotkey, uint256 amount) internal {
        staking.setStake(hotkey, WALLET_COLDKEY, staking.stakes(hotkey, WALLET_COLDKEY) + amount);
        vm.prank(wallet);
        staking.transferStake(V2_SELF, hotkey, NETUID, NETUID, amount);
    }

    function _next(uint256 noId) internal view returns (uint256) {
        return vault2.lastFundedEpoch(noId) + 1;
    }

    /// @dev Every word an upgrade must keep: slots 0 to 51, the sweep and
    ///      census entries of NO1 for `epoch_`, an auditor array element and the
    ///      ERC-7201 Ownable and Initializable slots.
    function _words(uint256 epoch_) internal view returns (bytes32[] memory words) {
        bytes32 sweep = keccak256(abi.encode(NO1, SWEEPS_SLOT));
        bytes32 census = keccak256(abi.encode(epoch_, keccak256(abi.encode(NO1, CENSUS_SLOT))));
        words = new bytes32[](CENSUS_SLOT + 1 + 8);
        for (uint256 i; i <= CENSUS_SLOT; i++) {
            words[i] = vm.load(address(settlement), bytes32(i));
        }
        words[CENSUS_SLOT + 1] = vm.load(address(settlement), sweep);
        words[CENSUS_SLOT + 2] = vm.load(address(settlement), bytes32(uint256(sweep) + 1));
        words[CENSUS_SLOT + 3] = vm.load(address(settlement), bytes32(uint256(sweep) + 2));
        words[CENSUS_SLOT + 4] = vm.load(address(settlement), census);
        words[CENSUS_SLOT + 5] = vm.load(address(settlement), bytes32(uint256(census) + 1));
        words[CENSUS_SLOT + 6] = vm.load(address(settlement), keccak256(abi.encode(uint256(2))));
        words[CENSUS_SLOT + 7] = vm.load(address(settlement), OWNABLE_SLOT);
        words[CENSUS_SLOT + 8] = vm.load(address(settlement), INITIALIZABLE_SLOT);
    }

    // ------------------------------------------------------------------
    // CTU-1 and CTU-2: the upgrade from the live implementation, the layout
    // ------------------------------------------------------------------

    // CTU-1, S-9: the upgrade from the operator top-up implementation, the one
    // mainnet runs, keeps every stored value: the auditor set, a pending root's
    // approvals, the v1 sweep record, the owner and the initializer version,
    // and a top-up made before it. Every phase A, phase C and top-up call
    // works through the new implementation, a top-up after the CTF pool's
    // registration included, and only slot 51's census entries are new.
    function test_CTU1_upgradeFromTheLiveTopUpKeepsEveryStoredValueAndCall() public {
        STSettlement2TopUp live = STSettlement2TopUp(payable(address(settlement)));
        vm.prank(owner);
        ctfTopUp.upgradeToAndCall(phaseCImplementation, "");
        assertEq(_implementation(), phaseCImplementation);
        address auditor2 = makeAddr("auditor-2");
        address[] memory list = new address[](2);
        (list[0], list[1]) = (auditor1, auditor2);
        vm.prank(owner);
        live.setAuditors(list, 2);
        bytes32 sweepLeaf = vault.payoutLeaf(V2_SELF, 10_000);
        vm.roll(_end(FIRST_EPOCH));
        vm.prank(rootSigner1);
        coordinator.commitOperatorRoot(FIRST_EPOCH, NO1, sweepLeaf, ARTIFACT);
        vm.prank(owner);
        live.recordV1Sweep(NO1, FIRST_EPOCH, ARTIFACT);
        V2TreeHelper.Node[][] memory levels = V2TreeHelper.build(_keys(ALICE, BOB), _values(600, 400));
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        uint64 seq = _commitV2(FIRST_EPOCH, NO1, rootSigner1, levels, 2);
        _approveV2(NO1, auditor1);
        // A top-up through the live implementation, for the next epoch.
        _give(DEPOSIT1, 40);
        vm.prank(depositSigner1);
        assertEq(live.topUp(NO1, FIRST_EPOCH + 1, 40), 40);
        uint64 first = SafeCast.toUint64(coordinator.currentEpoch() + 1);
        bytes32[] memory before = _words(first);
        assertEq(uint256(before[CENSUS_SLOT + 8]), 1, "initialized once, at version 1");

        address next = address(new STSettlement2CtfTopUp());
        vm.expectEmit(true, true, true, true, address(settlement));
        emit IERC1967.Upgraded(next);
        vm.prank(owner);
        live.upgradeToAndCall(next, "");

        assertEq(_implementation(), next);
        bytes32[] memory upgraded = _words(first);
        for (uint256 i; i < before.length; i++) {
            assertEq(upgraded[i], before[i]);
        }
        assertEq(ctfTopUp.owner(), owner);
        assertEq(ctfTopUp.v1Coordinator(), address(coordinator));
        assertEq(ctfTopUp.vault(), address(vault2));
        assertEq(ctfTopUp.auditors(), list);
        assertEq(ctfTopUp.quorum(), 2);
        assertEq(ctfTopUp.auditorSetVersion(), 2);
        assertEq(ctfTopUp.approvalCount(NO1), 1);
        assertTrue(ctfTopUp.hasApproved(NO1, auditor1));
        (uint64 sweepEpoch, bytes32 sweepRoot, bytes32 sweepArtifact) = ctfTopUp.v1Sweep(NO1);
        assertEq(sweepEpoch, FIRST_EPOCH);
        assertEq(sweepRoot, sweepLeaf);
        assertEq(sweepArtifact, ARTIFACT);

        // The pending root finalizes; the topped-up epoch closes with its
        // top-up; a second top-up and the CTF pool follow.
        _approveV2(NO1, auditor2);
        assertEq(_finalizeV2(NO1), 0);
        assertEq(vault2.commitSeq(NO1), seq);
        _accrueV2(V2_POOL1, 70);
        assertEq(_closeV2(FIRST_EPOCH + 1, NO1), 70);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH + 1), 1_110);
        first = SafeCast.toUint64(coordinator.currentEpoch() + 1);
        bytes32 hotkey = _registerCtf(NO1, first, CTF1_UID);
        assertEq(vault2.pools(CTF1).hotkey, hotkey);
        _give(DEPOSIT1, 30);
        uint256 nextEpoch = _next(NO1);
        vm.expectEmit(address(settlement));
        emit STSettlement2CtfTopUp.OperatorTopUp(NO1, nextEpoch, DEPOSIT1, 30, depositSigner1);
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, nextEpoch, 30), 30);
        (uint256 targetEpoch, bytes32 targetHotkey, address signer) = ctfTopUp.topUpTarget(NO1);
        assertEq(targetEpoch, nextEpoch);
        assertEq(targetHotkey, DEPOSIT1);
        assertEq(signer, depositSigner1);

        // The census lands at slot 51; nothing else moved.
        _commitCensus(first, CENSUS, _end(first));
        bytes32 entry = keccak256(abi.encode(uint256(first), keccak256(abi.encode(NO1, CENSUS_SLOT))));
        assertEq(vm.load(address(settlement), entry), CENSUS);
        assertEq(uint256(vm.load(address(settlement), bytes32(uint256(entry) + 1))), _end(first));
        for (uint256 i; i <= CENSUS_SLOT; i++) {
            assertEq(vm.load(address(settlement), bytes32(i)), before[i]);
        }
    }

    // CTU-2, S-9: the layout read slot by slot through the proxy, as the live
    // implementation wrote it: v1Coordinator at 0, vault at 1, the auditor
    // array at 2 with its element at keccak256(2), quorum at 3,
    // auditorSetVersion at 4, the approval mappings at 5 and 6, the gap 7 to 49
    // empty, phase C's sweeps at 50, the census at 51, the owner and the
    // initializer version in their ERC-7201 slots. Matches
    // evm/layout/STSettlement2CtfTopUp.json.
    function test_CTU2_theLayoutSlotBySlot() public {
        assertEq(
            address(uint160(uint256(vm.load(address(settlement), bytes32(uint256(0)))))), address(coordinator)
        );
        assertEq(
            address(uint160(uint256(vm.load(address(settlement), bytes32(uint256(1)))))), address(vault2)
        );
        assertEq(uint256(vm.load(address(settlement), bytes32(uint256(2)))), 1);
        assertEq(
            address(uint160(uint256(vm.load(address(settlement), keccak256(abi.encode(uint256(2))))))),
            auditor1
        );
        assertEq(uint256(vm.load(address(settlement), bytes32(uint256(3)))), 1);
        assertEq(uint256(vm.load(address(settlement), bytes32(uint256(4)))), 1);
        for (uint256 i = 7; i < SWEEPS_SLOT; i++) {
            assertEq(vm.load(address(settlement), bytes32(i)), bytes32(0), "the gap stays empty");
        }
        assertEq(address(uint160(uint256(vm.load(address(settlement), OWNABLE_SLOT)))), owner);
        assertEq(uint256(vm.load(address(settlement), INITIALIZABLE_SLOT)), 1);

        // A pending root's approval at 5 and 6: noId, seq, version (, auditor).
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        uint64 seq = _commitV2(
            FIRST_EPOCH, NO1, rootSigner1, V2TreeHelper.build(_keys(ALICE, BOB), _values(600, 400)), 2
        );
        _approveV2(NO1, auditor1);
        bytes32 count = keccak256(
            abi.encode(
                uint256(1), keccak256(abi.encode(uint256(seq), keccak256(abi.encode(NO1, uint256(5)))))
            )
        );
        assertEq(uint256(vm.load(address(settlement), count)), 1);
        bytes32 approved = keccak256(
            abi.encode(
                auditor1,
                keccak256(
                    abi.encode(
                        uint256(1),
                        keccak256(abi.encode(uint256(seq), keccak256(abi.encode(NO1, uint256(6)))))
                    )
                )
            )
        );
        assertEq(uint256(vm.load(address(settlement), approved)), 1);

        // Phase C's sweep at 50: epoch, payout root, artifact.
        bytes32 sweepLeaf = vault.payoutLeaf(V2_SELF, 10_000);
        vm.prank(rootSigner1);
        coordinator.commitOperatorRoot(FIRST_EPOCH, NO1, sweepLeaf, ARTIFACT);
        vm.prank(owner);
        ctfTopUp.recordV1Sweep(NO1, FIRST_EPOCH, ARTIFACT);
        bytes32 sweep = keccak256(abi.encode(NO1, SWEEPS_SLOT));
        assertEq(uint256(vm.load(address(settlement), sweep)), FIRST_EPOCH);
        assertEq(vm.load(address(settlement), bytes32(uint256(sweep) + 1)), sweepLeaf);
        assertEq(vm.load(address(settlement), bytes32(uint256(sweep) + 2)), ARTIFACT);

        // The census at 51: hash, block. A top-up writes no proxy storage.
        uint64 first = SafeCast.toUint64(coordinator.currentEpoch() + 1);
        _registerCtf(NO1, first, CTF1_UID);
        _commitCensus(first, CENSUS, _end(first));
        bytes32 census = keccak256(abi.encode(uint256(first), keccak256(abi.encode(NO1, CENSUS_SLOT))));
        assertEq(vm.load(address(settlement), census), CENSUS);
        assertEq(uint256(vm.load(address(settlement), bytes32(uint256(census) + 1))), _end(first));
        _give(DEPOSIT1, 10);
        uint256 nextEpoch = _next(NO1);
        vm.record();
        vm.prank(depositSigner1);
        ctfTopUp.topUp(NO1, nextEpoch, 10);
        (, bytes32[] memory writes) = vm.accesses(address(settlement));
        assertEq(writes.length, 0, "topUp writes no proxy storage");
    }

    // ------------------------------------------------------------------
    // CTU-3: initializers, upgrades and size
    // ------------------------------------------------------------------

    // CTU-3, S-1, S-SIZE: the implementation's initializers are disabled and
    // the proxy cannot be initialized again; only the owner upgrades, and only
    // to a UUPS implementation; it fits EIP-170 and EIP-3860.
    function test_CTU3_initializersUpgradesAndSize() public {
        vm.expectEmit(
            true, true, true, true, vm.computeCreateAddress(address(this), vm.getNonce(address(this)))
        );
        emit Initializable.Initialized(type(uint64).max);
        STSettlement2CtfTopUp implementation_ = new STSettlement2CtfTopUp();
        address[] memory list = new address[](1);
        list[0] = auditor1;
        vm.expectRevert(Initializable.InvalidInitialization.selector);
        implementation_.initialize(owner, address(coordinator), address(vault2), list, 1);
        vm.expectRevert(Initializable.InvalidInitialization.selector);
        ctfTopUp.initialize(stranger, address(coordinator), address(vault2), list, 1);

        vm.prank(stranger);
        vm.expectRevert(
            abi.encodeWithSelector(OwnableUpgradeable.OwnableUnauthorizedAccount.selector, stranger)
        );
        ctfTopUp.upgradeToAndCall(address(implementation_), "");
        vm.prank(owner);
        vm.expectRevert(
            abi.encodeWithSelector(ERC1967Utils.ERC1967InvalidImplementation.selector, address(vault2))
        );
        ctfTopUp.upgradeToAndCall(address(vault2), "");
        assertEq(_implementation(), ctfImplementation);
        assertEq(ctfTopUp.owner(), owner);

        uint256 runtime = address(implementation_).code.length;
        uint256 creation = type(STSettlement2CtfTopUp).creationCode.length;
        assertLt(runtime, 24_576);
        assertLt(creation, 49_152);
        emit log_named_uint("STSettlement2CtfTopUp runtime bytes", runtime);
        emit log_named_uint("STSettlement2CtfTopUp runtime margin", 24_576 - runtime);
        emit log_named_uint("STSettlement2CtfTopUp creation bytes", creation);
    }

    // ------------------------------------------------------------------
    // CTU-4: the folded operation from the live implementation
    // ------------------------------------------------------------------

    // CTU-4, CAPTURETHEFLAG.md §3.1: mainnet's operation. The timelock owns
    // the proxy, which runs the top-up implementation; the Safe (`owner`)
    // schedules upgradeToAndCall(STSettlement2CtfTopUp, registerCtfPool(1,
    // maxBurn, E)) with the burn as its value; nothing changes for 72 h, and a
    // top-up still goes through the live implementation meanwhile; then anyone
    // executes it. The proxy runs the new implementation, vault2 holds the CTF
    // pool under the derived hotkey, and the deposit signer's next top-up goes
    // through with the CTF pool's funding untouched.
    function test_CTU4_theFoldedOperationFromTheLiveTopUpThenATopUp() public {
        vm.prank(owner);
        ctfTopUp.upgradeToAndCall(phaseCImplementation, "");
        address[] memory proposers = new address[](1);
        proposers[0] = owner;
        address[] memory executors = new address[](1);
        executors[0] = address(0);
        TimelockController timelock = new TimelockController(DELAY, proposers, executors, address(0));
        vm.prank(owner);
        ctfTopUp.transferOwnership(address(timelock));
        vm.deal(address(timelock), BURN_WEI);

        bytes memory data = abi.encodeCall(
            UUPSUpgradeable.upgradeToAndCall,
            (
                ctfImplementation,
                abi.encodeCall(STSettlement2Ctf.registerCtfPool, (NO1, V2_BURN_LIMIT, CTF_FIRST_EPOCH))
            )
        );
        bytes32 id = timelock.hashOperation(address(settlement), BURN_WEI, data, bytes32(0), bytes32(0));
        vm.prank(owner);
        timelock.schedule(address(settlement), BURN_WEI, data, bytes32(0), bytes32(0), DELAY);

        // While it waits, the live implementation tops up as before.
        _give(DEPOSIT1, 500);
        vm.prank(depositSigner1);
        assertEq(STSettlement2TopUp(payable(address(settlement))).topUp(NO1, FIRST_EPOCH, 500), 500);
        vm.expectRevert();
        timelock.execute(address(settlement), BURN_WEI, data, bytes32(0), bytes32(0));
        assertEq(_implementation(), phaseCImplementation);

        vm.warp(block.timestamp + DELAY);
        vm.roll(block.number + 1);
        vm.setBlockhash(block.number - 1, keccak256("execution parent"));
        bytes32 hotkey = _ctfHotkey(NO1);
        neuron.setUid(NETUID, hotkey, CTF1_UID);
        neuron.setRegistrationBurn(BURN_WEI / 4);
        vm.expectEmit(true, true, true, true, address(settlement));
        emit IERC1967.Upgraded(ctfImplementation);
        vm.expectEmit(true, true, true, true, address(vault2));
        emit ISTSettlementVault2.PoolRegistered(CTF1, hotkey, CTF1_UID, CTF_FIRST_EPOCH);
        vm.prank(stranger);
        timelock.execute(address(settlement), BURN_WEI, data, bytes32(0), bytes32(0));
        assertTrue(timelock.isOperationDone(id));
        assertEq(_implementation(), ctfImplementation);
        assertEq(ctfTopUp.owner(), address(timelock));
        assertEq(address(timelock).balance, BURN_WEI - BURN_WEI / 4, "the surplus returns to the timelock");
        (address v, bytes32 resolved, uint64 firstEpoch) = ctfTopUp.ctfSettlementAt(NO1, CTF_FIRST_EPOCH);
        assertEq(v, address(vault2));
        assertEq(resolved, hotkey);
        assertEq(firstEpoch, CTF_FIRST_EPOCH);

        // The epoch topped up before the upgrade closes with its top-up, and
        // the deposit signer tops up the next one through the new
        // implementation; the CTF pool's funding is untouched.
        _accrueV2(V2_POOL1, 1_000);
        assertEq(_closeV2(FIRST_EPOCH, NO1), 1_000);
        assertEq(vault2.fundedThrough(NO1, FIRST_EPOCH), 1_500);
        _give(DEPOSIT1, 250);
        vm.expectEmit(address(vault2));
        emit ISTSettlementVault2.SurplusAssigned(NO1, FIRST_EPOCH + 1, 250);
        vm.expectEmit(address(settlement));
        emit STSettlement2CtfTopUp.OperatorTopUp(NO1, FIRST_EPOCH + 1, DEPOSIT1, 250, depositSigner1);
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, FIRST_EPOCH + 1, 250), 250);
        assertEq(vault2.capturedTotal(NO1), 1_750);
        assertEq(vault2.capturedTotal(CTF1), 0);
        assertEq(vault2.lastFundedEpoch(CTF1), CTF_FIRST_EPOCH - 1);
        // The owner calls are the timelock's alone, and a top-up gives no one a new one.
        vm.prank(owner);
        vm.expectRevert(abi.encodeWithSelector(OwnableUpgradeable.OwnableUnauthorizedAccount.selector, owner));
        ctfTopUp.assignSurplus(NO1, FIRST_EPOCH + 1, 1);
        vm.prank(address(timelock));
        vm.expectRevert(ISTSettlement2.Unauthorized.selector);
        ctfTopUp.topUp(NO1, FIRST_EPOCH + 1, 0);
    }

    // ------------------------------------------------------------------
    // CTU-5 and CTU-6: the CTF pool and top-ups
    // ------------------------------------------------------------------

    // CTU-5: a CTF pool is never topped up: topUp and topUpTarget refuse
    // every id from 2^32 (NoIdOutOfRange), before the CTF pool exists and
    // after, from any caller, NO1's deposit signer included; the stake given
    // stays where it was. Every provider id keeps the top-up's own refusals.
    function test_CTU5_aCtfPoolIsNeverToppedUp() public {
        _give(DEPOSIT1, 100);
        vm.prank(depositSigner1);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUp(CTF1, CTF_FIRST_EPOCH, 0);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUpTarget(CTF1);

        _registerCtf(NO1, CTF_FIRST_EPOCH, CTF1_UID);
        assertTrue(vault2.pools(CTF1).registered);
        uint256 ctfNext = _next(CTF1);
        vm.prank(depositSigner1);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUp(CTF1, ctfNext, 0);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUpTarget(CTF1);
        assertEq(staking.stakes(DEPOSIT1, V2_SELF), 100);
        assertEq(vault2.capturedTotal(CTF1), 0);

        // The provider pools keep the top-up's refusals: an unknown pool, NO2
        // without a v2 pool, is UnknownPool, as is pool 0.
        vm.expectRevert(ISTSettlement2.UnknownPool.selector);
        ctfTopUp.topUpTarget(NO2);
        vm.expectRevert(ISTSettlement2.UnknownPool.selector);
        ctfTopUp.topUpTarget(0);
        uint256 next = _next(NO1);
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, next, 100), 100);
    }

    // CTU-5 fuzzed over every id from 2^32 and any caller.
    function testFuzz_CTU5_noIdFromTwoToTheThirtyTwoIsRefused(uint256 noId, address caller, uint256 epoch_)
        public
    {
        noId = bound(noId, CTF_BASE, type(uint256).max);
        vm.assume(caller.code.length == 0 && caller != address(vm));
        _registerCtf(NO1, CTF_FIRST_EPOCH, CTF1_UID);
        vm.prank(caller);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUp(noId, epoch_, 0);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        ctfTopUp.topUpTarget(noId);
    }

    // CTU-6: a top-up of the provider pool leaves the CTF pool alone: its
    // funding, its next epoch, its census and its close, which captures only
    // its own hotkey's emission.
    function test_CTU6_aTopUpLeavesTheCtfPoolAndItsCensusUntouched() public {
        bytes32 hotkey = _registerCtf(NO1, CTF_FIRST_EPOCH, CTF1_UID);
        _accrueV2(V2_POOL1, 1_000);
        _closeV2(FIRST_EPOCH, NO1);
        _accrueV2(hotkey, 300);
        _give(DEPOSIT1, 200);
        uint256 ctfNext = _next(CTF1);
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, FIRST_EPOCH + 1, 200), 200);
        assertEq(_next(CTF1), ctfNext);
        assertEq(vault2.capturedTotal(CTF1), 0);
        assertEq(vault2.capturedTotal(NO1), 1_200);

        assertEq(_closeV2(CTF_FIRST_EPOCH, CTF1), 300);
        assertEq(vault2.fundedThrough(CTF1, CTF_FIRST_EPOCH), 300);
        _commitCensus(CTF_FIRST_EPOCH, CENSUS, _end(CTF_FIRST_EPOCH));
        (bytes32 censusHash, uint64 blockNumber) = ctfTopUp.ctfCensus(NO1, CTF_FIRST_EPOCH);
        assertEq(censusHash, CENSUS);
        assertEq(blockNumber, _end(CTF_FIRST_EPOCH));
        assertEq(vault2.escrowAccounted(), 1_500);
        assertTrue(vault2.conservationHolds());
    }

    // ------------------------------------------------------------------
    // CTU-7: re-entry
    // ------------------------------------------------------------------

    // CTU-7: the proxy has no guard of its own; vault2's does the work. A
    // runtime call made inside a top-up's absorb cannot re-enter a close of
    // the epoch being topped up (vault2 Reentrancy) or a second top-up
    // (Unauthorized: the runtime is no deposit signer), and one made inside
    // the CTF pool's registration cannot re-enter a close either. Each outer
    // call still completes exactly once.
    function test_CTU7_reentryDuringATopUpOrARegistrationIsRefused() public {
        _give(DEPOSIT1, 100);
        vm.roll(_end(FIRST_EPOCH));
        staking.setReentry(
            address(settlement), abi.encodeCall(ISTSettlement2.closeOperatorEpoch, (FIRST_EPOCH, NO1))
        );
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, FIRST_EPOCH, 100), 100);
        assertFalse(staking.reentrySucceeded());
        assertEq(staking.reentryFailureSelector(), ISTSettlementVault2.Reentrancy.selector);
        assertEq(vault2.lastFundedEpoch(NO1), FIRST_EPOCH - 1);
        // The hook would fire in _give's own transfer, outside any vault2 call.
        staking.clearReentry();

        _give(DEPOSIT1, 50);
        staking.setReentry(
            address(settlement), abi.encodeCall(STSettlement2CtfTopUp.topUp, (NO1, FIRST_EPOCH, 0))
        );
        vm.prank(depositSigner1);
        assertEq(ctfTopUp.topUp(NO1, FIRST_EPOCH, 50), 50);
        assertFalse(staking.reentrySucceeded());
        assertEq(staking.reentryFailureSelector(), ISTSettlement2.Unauthorized.selector);
        staking.clearReentry();
        assertEq(vault2.capturedTotal(NO1), 150);

        // At end(FIRST_EPOCH) the current epoch is CTF_FIRST_EPOCH, so the
        // registration takes the one after it.
        neuron.setReentry(
            address(settlement), abi.encodeCall(ISTSettlement2.closeOperatorEpoch, (FIRST_EPOCH, NO1))
        );
        _registerCtf(NO1, CTF_FIRST_EPOCH + 1, CTF1_UID);
        assertFalse(neuron.reentrySucceeded());
        assertEq(neuron.reentryFailureSelector(), ISTSettlementVault2.Reentrancy.selector);
        assertTrue(vault2.pools(CTF1).registered);
        assertEq(vault2.lastFundedEpoch(NO1), FIRST_EPOCH - 1);
    }
}
