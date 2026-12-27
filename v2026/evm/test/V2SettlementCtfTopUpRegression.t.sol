// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {V2SettlementApprovalTest} from "./V2SettlementApproval.t.sol";
import {V2SettlementEpochsTest} from "./V2SettlementEpochs.t.sol";
import {V2SettlementGovernanceTest} from "./V2SettlementGovernance.t.sol";
import {V2SettlementStackTest} from "./V2SettlementStack.t.sol";
import {V2SettlementPhaseCTest} from "./V2SettlementPhaseC.t.sol";
import {V2SettlementTimelockTest} from "./V2SettlementTimelock.t.sol";
import {V2SettlementTopUpTest} from "./V2SettlementTopUp.t.sol";
import {V2SettlementCtfTest} from "./V2SettlementCtf.t.sol";
import {V2SettlementCtfTimelockTest} from "./V2SettlementCtfTimelock.t.sol";
import {V2CtfCarryTest} from "./V2CtfCarry.t.sol";
import {STSettlement2TopUp} from "../src/STSettlement2TopUp.sol";
import {STSettlement2CtfTopUp} from "../src/STSettlement2CtfTopUp.sol";

// STSettlement2CtfTopUp is STSettlement2Ctf plus STSettlement2TopUp's topUp
// and topUpTarget. So every suite of its two parents runs again, unchanged,
// with the proxy on it:
//
// - phase A's S-1 to S-9 and the phase C and timelock suites (SC-1 to SC-17,
//   TL-1 to TL-6), as both parents' regressions run them;
// - the top-up suite, TU-1 to TU-19: TU-16 and TU-17 upgrade phase C to this
//   implementation, TU-18 and TU-19 check its initializers and runtime size;
// - the capture the flag suites, CS-1 to CS-16, CT-1 to CT-6 and the carry's
//   CC suite, on mainnet's route: the proxy runs the operator top-up
//   implementation, mainnet's since 2026-12-19, before the capture the flag
//   upgrade, which CS-1 and the CT operations make to this implementation.
//
// A test that creates a phase A, phase C, top-up or STSettlement2Ctf
// implementation itself still uses that one, as the parents' regressions do;
// V2SettlementCtfTopUp.t.sol covers this implementation's own upgrade, layout,
// initializers, size and the CTF pool's refusal of topUp.

contract V2SettlementApprovalCtfTopUpTest is V2SettlementApprovalTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementEpochsCtfTopUpTest is V2SettlementEpochsTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementGovernanceCtfTopUpTest is V2SettlementGovernanceTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementStackCtfTopUpTest is V2SettlementStackTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementPhaseCCtfTopUpTest is V2SettlementPhaseCTest {
    function _newPhaseCImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementTimelockCtfTopUpTest is V2SettlementTimelockTest {
    function _newPhaseCImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementTopUpCtfTopUpTest is V2SettlementTopUpTest {
    function _newTopUpImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementCtfCtfTopUpTest is V2SettlementCtfTest {
    function _newLiveImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }

    function _newCtfImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2SettlementCtfTimelockCtfTopUpTest is V2SettlementCtfTimelockTest {
    function _newLiveImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }

    function _newCtfImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}

contract V2CtfCarryCtfTopUpTest is V2CtfCarryTest {
    function _newLiveImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }

    function _newCtfImplementation() internal override returns (address) {
        return address(new STSettlement2CtfTopUp());
    }
}
