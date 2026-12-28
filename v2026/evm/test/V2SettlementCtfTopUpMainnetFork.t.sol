// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {Test} from "forge-std/Test.sol";
import {TimelockController} from "@openzeppelin/contracts/governance/TimelockController.sol";
import {UUPSUpgradeable} from "@openzeppelin/contracts-upgradeable/proxy/utils/UUPSUpgradeable.sol";
import {IERC1967} from "@openzeppelin/contracts/interfaces/IERC1967.sol";
import {ERC1967Utils} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Utils.sol";
import {SafeCast} from "@openzeppelin/contracts/utils/math/SafeCast.sol";

import {MockNeuron, MockStakingV2} from "./mocks/PrecompileMocks.sol";
import {STCoordinator} from "../src/STCoordinator.sol";
import {STSettlement2Ctf} from "../src/STSettlement2Ctf.sol";
import {STSettlement2CtfTopUp} from "../src/STSettlement2CtfTopUp.sol";
import {STSettlement2TopUp} from "../src/STSettlement2TopUp.sol";
import {ISTSettlementVault2} from "../src/interfaces/ISTSettlementVault2.sol";
import {ISTAKING_ADDRESS} from "../src/interfaces/stakingV2.sol";
import {INeuron_ADDRESS} from "../src/interfaces/neuron.sol";

/// @dev The Safe 1.4.1 calls the owner makes.
interface IForkSafe {
    function getOwners() external view returns (address[] memory);
    function getThreshold() external view returns (uint256);
    function execTransaction(
        address to,
        uint256 value,
        bytes calldata data,
        uint8 operation,
        uint256 safeTxGas,
        uint256 baseGas,
        uint256 gasPrice,
        address gasToken,
        address payable refundReceiver,
        bytes memory signatures
    ) external payable returns (bool success);
}

/// @dev MF: the capture the flag upgrade end to end on a fork of mainnet's
///      Subtensor EVM (chain 964), from the implementation the proxy runs,
///      STSettlement2TopUp 0x0187474c, and the live governance: the timelock
///      that owns the proxy, its 72 h delay and roles, and the 1-of-1 Safe
///      that proposes, whose owner sends execTransaction itself.
///
///      Contracts run as forked; only the runtime's precompiles are not EVM
///      code a fork can run, so the staking (0x805) and neuron (0x804)
///      precompiles are etched with the suite's mocks before the operation,
///      the escrow's position seeded with what the node answers for vault2's
///      own reads at the fork block (vm.rpc), and the derived hotkey given a
///      UID as the runtime would. It runs only with SN_MAINNET_FORK_RPC set,
///      an operator-owned Subtensor EVM endpoint, at SN_MAINNET_FORK_BLOCK or
///      the endpoint's head; without it every test is skipped.
///
///      MF-1: the implementation is created through the deterministic
///      deployment proxy at its CREATE2 address; the Safe schedules
///      upgradeToAndCall(it, registerCtfPool(1, maxBurn, E)) with the burn
///      as its value, and the fallback for E + 1 under another salt and a
///      longer delay; anyone executes the first after 72 h: every slot from 0
///      to 51 and the ERC-7201 slots keep their words, vault2 holds pool
///      2^32 + 1 from E under the derived hotkey, the timelock keeps the value
///      less the burn, and the fallback can then only revert, so the Safe
///      cancels it. MF-2: pool 1's deposit signer then tops up the pool's
///      next unfunded epoch through the new implementation, exactly as
///      through the live one, the CTF pool cannot be topped up, and vault2's
///      conservation holds.
contract V2SettlementCtfTopUpMainnetForkTest is Test {
    // From sn files, never from transaction history: validator/mainnet-profile.json,
    // mainnet/evm_v2_timelock.go, mainnet/LAUNCH.md, mainnet/evm_v2_upgrade.go.
    address internal constant PROXY = 0xB5e3e23CD1A733410d769b0C95e1c4CA25e821b0;
    address internal constant TIMELOCK = 0x5529dfe070f73A96C14b5aFCf4fb3DdeA6122fAc;
    address internal constant SAFE = 0x56F4Dad575576CC0B679FEf52899630f9F605418;
    address internal constant FACTORY = 0x4e59b44847b379578588920cA78FbF26c0B4956C;
    // The operator top-up implementation the proxy runs since 2026-12-19.
    address internal constant LIVE = 0x0187474c997f7e7367EDcE1c2D282BaD2C188faE;
    bytes32 internal constant LIVE_CODEHASH =
        0xbda658190e322a611a037e686c2af0d201432a15c09570a86bc34333d8cbed6d;
    uint256 internal constant CHAIN_ID = 964;
    uint256 internal constant MIN_DELAY = 259_200;
    uint256 internal constant NO_ID = 1;
    uint256 internal constant CTF_POOL = (1 << 32) + 1;
    // The kit's ceiling: 0.02 TAO, 40 times the live 500,000-rao burn.
    uint64 internal constant MAX_BURN_RAO = 20_000_000;
    uint256 internal constant VALUE = uint256(MAX_BURN_RAO) * 1e9;
    bytes32 internal constant SALT_FALLBACK = keccak256("ctf fallback");
    bytes32 internal constant OWNABLE_SLOT =
        0x9016d09d72d40fdae2fd8ceac6b6234c7706214fd39c1cd1e609a0528c199300;
    bytes32 internal constant INITIALIZABLE_SLOT =
        0xf0c57e16840df040f15088dc2f81fe391c3923bec73e23a9662efc9c229c6a00;

    TimelockController internal timelock = TimelockController(payable(TIMELOCK));
    STSettlement2CtfTopUp internal settlement = STSettlement2CtfTopUp(payable(PROXY));
    ISTSettlementVault2 internal vault2;
    STCoordinator internal v1;
    MockStakingV2 internal staking = MockStakingV2(ISTAKING_ADDRESS);
    MockNeuron internal neuron = MockNeuron(INeuron_ADDRESS);
    address internal safeOwner;
    uint256 internal forkBlock;
    uint16 internal netuid;

    modifier forked() {
        string memory rpc = vm.envOr("SN_MAINNET_FORK_RPC", string(""));
        if (bytes(rpc).length == 0) {
            vm.skip(true);
            return;
        }
        uint256 pinned = vm.envOr("SN_MAINNET_FORK_BLOCK", uint256(0));
        if (pinned == 0) vm.createSelectFork(rpc);
        else vm.createSelectFork(rpc, pinned);
        forkBlock = block.number;
        _live();
        _etchRuntime();
        _;
    }

    // ------------------------------------------------------------------
    // The live state, read before anything changes
    // ------------------------------------------------------------------

    function _live() internal {
        assertEq(block.chainid, CHAIN_ID, "chain 964");
        assertEq(address(uint160(uint256(vm.load(PROXY, ERC1967Utils.IMPLEMENTATION_SLOT)))), LIVE);
        assertEq(LIVE.codehash, LIVE_CODEHASH);
        assertEq(STSettlement2TopUp(payable(PROXY)).owner(), TIMELOCK);
        assertEq(timelock.getMinDelay(), MIN_DELAY);
        assertTrue(timelock.hasRole(timelock.PROPOSER_ROLE(), SAFE));
        assertTrue(timelock.hasRole(timelock.CANCELLER_ROLE(), SAFE));
        assertTrue(timelock.hasRole(timelock.EXECUTOR_ROLE(), address(0)), "the executor is open");
        address[] memory owners = IForkSafe(SAFE).getOwners();
        assertEq(owners.length, 1);
        assertEq(IForkSafe(SAFE).getThreshold(), 1);
        safeOwner = owners[0];
        vault2 = ISTSettlementVault2(settlement.vault());
        v1 = STCoordinator(payable(settlement.v1Coordinator()));
        netuid = vault2.netuid();
        assertTrue(vault2.pools(NO_ID).registered, "pool 1 is a v2 pool");
        assertFalse(vault2.pools(CTF_POOL).registered, "no CTF pool yet");
        assertFalse(v1.paused());
        assertTrue(FACTORY.code.length != 0, "the deterministic deployment proxy");
        emit log_named_uint("fork block", forkBlock);
        emit log_named_uint("current epoch", v1.currentEpoch());
    }

    /// @dev The node's answer to an eth_call at the fork block.
    function _nodeCall(address to, bytes memory data) internal returns (bytes memory) {
        string memory params = string.concat(
            '[{"to":"', vm.toString(to), '","data":"', vm.toString(data), '"},"', _quantity(forkBlock), '"]'
        );
        return vm.rpc("eth_call", params);
    }

    function _quantity(uint256 value) internal pure returns (string memory) {
        bytes memory digits = "0123456789abcdef";
        if (value == 0) return "0x0";
        uint256 length;
        for (uint256 v = value; v != 0; v >>= 4) {
            length++;
        }
        bytes memory out = new bytes(length + 2);
        out[0] = "0";
        out[1] = "x";
        for (uint256 i = length; i != 0; i--) {
            out[i + 1] = digits[value & 15];
            value >>= 4;
        }
        return string(out);
    }

    /// @dev The staking and neuron precompiles as the suite's mocks, with
    ///      vault2's coldkey mapped and its escrow position and lock what the
    ///      node answers for them at the fork block.
    function _etchRuntime() internal {
        bytes32 escrow = vault2.escrowHotkey();
        bytes32 self = vault2.selfColdkey();
        uint256 escrowStake = abi.decode(
            _nodeCall(
                ISTAKING_ADDRESS,
                abi.encodeWithSignature("getStake(bytes32,bytes32,uint256)", escrow, self, uint256(netuid))
            ),
            (uint256)
        );
        uint256 live =
            abi.decode(_nodeCall(address(vault2), abi.encodeWithSignature("liveEscrowStake()")), (uint256));
        assertGe(escrowStake, live);
        assertGe(live, vault2.escrowAccounted(), "conservation holds on mainnet");
        emit log_named_uint("escrow stake (rao)", escrowStake);
        emit log_named_uint("escrow surplus (rao)", live - vault2.escrowAccounted());

        vm.etch(ISTAKING_ADDRESS, address(new MockStakingV2()).code);
        vm.etch(INeuron_ADDRESS, address(new MockNeuron()).code);
        // The mocks model the runtime's native debits with cheatcodes; a fork
        // admits cheatcodes only from accounts it was told to.
        vm.allowCheatcodes(ISTAKING_ADDRESS);
        vm.allowCheatcodes(INeuron_ADDRESS);
        staking.setColdkey(address(vault2), self);
        staking.setStake(escrow, self, escrowStake);
        staking.setCollateral(escrow, self, SafeCast.toUint64(escrowStake - live));
        assertEq(vault2.liveEscrowStake(), live);
        assertTrue(vault2.conservationHolds());
    }

    // ------------------------------------------------------------------
    // The owner's steps
    // ------------------------------------------------------------------

    function _ownerSafeCall(address to, bytes memory data) internal {
        bytes memory signature = abi.encodePacked(bytes32(uint256(uint160(safeOwner))), bytes32(0), uint8(1));
        vm.prank(safeOwner);
        assertTrue(
            IForkSafe(SAFE)
                .execTransaction(to, 0, data, 0, 0, 0, 0, address(0), payable(address(0)), signature)
        );
    }

    function _folded(address implementation, uint64 firstEpoch) internal pure returns (bytes memory) {
        return abi.encodeCall(
            UUPSUpgradeable.upgradeToAndCall,
            (
                implementation,
                abi.encodeCall(STSettlement2Ctf.registerCtfPool, (NO_ID, MAX_BURN_RAO, firstEpoch))
            )
        );
    }

    function _words() internal view returns (bytes32[] memory words) {
        words = new bytes32[](54);
        for (uint256 i; i < 52; i++) {
            words[i] = vm.load(PROXY, bytes32(i));
        }
        words[52] = vm.load(PROXY, OWNABLE_SLOT);
        words[53] = vm.load(PROXY, INITIALIZABLE_SLOT);
    }

    /// @dev Steps 1 to 4 of the kit for first epoch `first`: create, fund,
    ///      schedule beside its fallback, wait 72 h and execute. Returns the
    ///      implementation, the derived hotkey and the fallback's id.
    function _operation(uint64 first)
        internal
        returns (address implementation, bytes32 hotkey, bytes32 fallbackId)
    {
        bytes memory creation = type(STSettlement2CtfTopUp).creationCode;
        implementation = vm.computeCreate2Address(bytes32(0), keccak256(creation), FACTORY);
        assertEq(implementation.code.length, 0, "not created yet");
        (bool created, bytes memory returned) = FACTORY.call(abi.encodePacked(bytes32(0), creation));
        assertTrue(created);
        assertEq(address(bytes20(returned)), implementation);
        emit log_named_bytes32("creation keccak256", keccak256(creation));
        emit log_named_address("implementation", implementation);

        // Anyone funds the timelock with the value, in a plain transfer.
        address funder = makeAddr("funder");
        uint256 balanceBefore = TIMELOCK.balance;
        vm.deal(funder, VALUE);
        vm.prank(funder);
        (bool funded,) = TIMELOCK.call{value: VALUE}("");
        assertTrue(funded);

        // The Safe schedules the operation and, beside it, the fallback for
        // first + 1 under another salt, ready only days later.
        bytes memory data = _folded(implementation, first);
        bytes memory fallbackData = _folded(implementation, first + 1);
        bytes32 id = timelock.hashOperation(PROXY, VALUE, data, bytes32(0), bytes32(0));
        fallbackId = timelock.hashOperation(PROXY, VALUE, fallbackData, bytes32(0), SALT_FALLBACK);
        _ownerSafeCall(
            TIMELOCK,
            abi.encodeCall(
                TimelockController.schedule, (PROXY, VALUE, data, bytes32(0), bytes32(0), MIN_DELAY)
            )
        );
        _ownerSafeCall(
            TIMELOCK,
            abi.encodeCall(
                TimelockController.schedule,
                (PROXY, VALUE, fallbackData, bytes32(0), SALT_FALLBACK, MIN_DELAY + 7 days)
            )
        );
        assertTrue(timelock.isOperationPending(id));
        vm.expectRevert();
        timelock.execute(PROXY, VALUE, data, bytes32(0), bytes32(0));

        // 72 h later, at 12 s a block, anyone executes it, with no value.
        vm.warp(block.timestamp + MIN_DELAY);
        vm.roll(block.number + MIN_DELAY / 12);
        assertLt(v1.currentEpoch(), first, "the first epoch has not started");
        assertFalse(timelock.isOperationReady(fallbackId));
        vm.setBlockhash(block.number - 1, keccak256("fork execution parent"));
        hotkey = keccak256(abi.encode(PROXY, CTF_POOL, block.number, keccak256("fork execution parent")));
        neuron.setUid(netuid, hotkey, 255);
        neuron.setRegistrationBurn(500_000 * 1e9);
        bytes32[] memory before = _words();

        vm.expectEmit(true, true, true, true, PROXY);
        emit IERC1967.Upgraded(implementation);
        vm.expectEmit(true, true, true, true, address(vault2));
        emit ISTSettlementVault2.PoolRegistered(CTF_POOL, hotkey, 255, first);
        vm.prank(makeAddr("executor"));
        timelock.execute(PROXY, VALUE, data, bytes32(0), bytes32(0));
        emit log_named_uint("execute gas", vm.lastCallGas().gasTotalUsed);

        assertTrue(timelock.isOperationDone(id));
        assertEq(address(uint160(uint256(vm.load(PROXY, ERC1967Utils.IMPLEMENTATION_SLOT)))), implementation);
        bytes32[] memory upgraded = _words();
        for (uint256 i; i < before.length; i++) {
            assertEq(upgraded[i], before[i]);
        }
        assertEq(
            TIMELOCK.balance,
            balanceBefore + VALUE - 500_000 * 1e9,
            "the timelock keeps the value less the burn"
        );
        assertEq(neuron.lastRegistrant(), address(vault2));
        assertEq(neuron.lastLimitPrice(), MAX_BURN_RAO);
    }

    // MF-1: the operation from the live implementation and its fallback.
    function test_MF1_theOperationUpgradesFromTheLiveTopUpAndRegistersTheCtfPool() public forked {
        uint64 first = SafeCast.toUint64(v1.currentEpoch() + 2);
        (address implementation, bytes32 hotkey, bytes32 fallbackId) = _operation(first);

        assertEq(settlement.owner(), TIMELOCK);
        ISTSettlementVault2.Pool memory pool = vault2.pools(CTF_POOL);
        assertTrue(pool.registered);
        assertEq(pool.hotkey, hotkey);
        assertEq(pool.firstEpoch, first);
        (address v, bytes32 resolved, uint64 firstEpoch) = settlement.ctfSettlementAt(NO_ID, first);
        assertEq(v, address(vault2));
        assertEq(resolved, hotkey);
        assertEq(firstEpoch, first);
        assertEq(settlement.ctfPoolId(NO_ID), CTF_POOL);
        (address providerVault, bytes32 providerHotkey, uint8 version) = settlement.settlementAt(NO_ID, first);
        assertEq(providerVault, address(vault2));
        assertEq(providerHotkey, vault2.pools(NO_ID).hotkey);
        assertEq(version, 2);
        settlement.v1Sweep(NO_ID);
        settlement.auditors();

        // The fallback can now only revert, even with the timelock funded
        // again: vault2 already holds the CTF pool. The Safe cancels it.
        vm.warp(block.timestamp + 7 days);
        assertTrue(timelock.isOperationReady(fallbackId));
        vm.deal(TIMELOCK, TIMELOCK.balance + VALUE);
        bytes memory fallbackData = _folded(implementation, first + 1);
        vm.expectRevert(ISTSettlementVault2.InvalidConfiguration.selector);
        timelock.execute(PROXY, VALUE, fallbackData, bytes32(0), SALT_FALLBACK);
        _ownerSafeCall(TIMELOCK, abi.encodeCall(TimelockController.cancel, (fallbackId)));
        assertFalse(timelock.isOperation(fallbackId));
    }

    // MF-2: top-up keeps working through the new implementation.
    function test_MF2_theDepositSignerStillTopsUp() public forked {
        uint64 first = SafeCast.toUint64(v1.currentEpoch() + 2);
        _operation(first);

        STCoordinator.OperatorVersion memory op = v1.operatorAt(NO_ID, v1.currentEpoch());
        assertTrue(op.active);
        (uint256 epoch, bytes32 depositHotkey, address signer) = settlement.topUpTarget(NO_ID);
        assertEq(epoch, vault2.lastFundedEpoch(NO_ID) + 1);
        assertEq(depositHotkey, op.depositHotkey);
        assertEq(signer, op.depositSigner);

        // The operator's wallet has given vault2's coldkey 3 alpha on the
        // deposit hotkey.
        uint256 amount = 3_000_000_000;
        bytes32 self = vault2.selfColdkey();
        staking.setStake(depositHotkey, self, staking.stakes(depositHotkey, self) + amount);
        uint256 captured = vault2.capturedTotal(NO_ID);
        uint256 accounted = vault2.escrowAccounted();
        uint256 ctfCaptured = vault2.capturedTotal(CTF_POOL);

        address stranger = makeAddr("not the deposit signer");
        uint256 ctfNext = vault2.lastFundedEpoch(CTF_POOL) + 1;
        vm.prank(stranger);
        vm.expectRevert();
        settlement.topUp(NO_ID, epoch, amount);
        vm.prank(signer);
        vm.expectRevert(STSettlement2Ctf.NoIdOutOfRange.selector);
        settlement.topUp(CTF_POOL, ctfNext, 0);

        vm.expectEmit(address(vault2));
        emit ISTSettlementVault2.SurplusAssigned(NO_ID, epoch, amount);
        vm.expectEmit(PROXY);
        emit STSettlement2CtfTopUp.OperatorTopUp(NO_ID, epoch, depositHotkey, amount, signer);
        vm.prank(signer);
        assertEq(settlement.topUp(NO_ID, epoch, amount), amount);
        assertEq(vault2.capturedTotal(NO_ID), captured + amount);
        assertEq(vault2.escrowAccounted(), accounted + amount);
        assertEq(vault2.capturedTotal(CTF_POOL), ctfCaptured);
        assertEq(staking.stakes(depositHotkey, self), 0);
        assertTrue(vault2.conservationHolds());
    }
}
