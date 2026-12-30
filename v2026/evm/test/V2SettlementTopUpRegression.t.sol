// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {V2SettlementApprovalTest} from "./V2SettlementApproval.t.sol";
import {V2SettlementEpochsTest} from "./V2SettlementEpochs.t.sol";
import {V2SettlementGovernanceTest} from "./V2SettlementGovernance.t.sol";
import {V2SettlementStackTest} from "./V2SettlementStack.t.sol";
import {V2SettlementPhaseCTest} from "./V2SettlementPhaseC.t.sol";
import {V2SettlementTimelockTest} from "./V2SettlementTimelock.t.sol";
import {STSettlement2TopUp} from "../src/STSettlement2TopUp.sol";

// STSettlement2TopUp inherits STSettlement2PhaseC and adds only topUp and its
// view. So the phase A suites (S-1 to S-9) and the phase C and timelock
// suites (SC-1 to SC-17, TL-1 to TL-6) run again, unchanged, with the proxy
// on the top-up implementation, which must keep each of those functions,
// events and errors exactly. A test that creates a phase A or phase C
// implementation itself still uses that one: in a rerun it upgrades the
// top-up proxy to it, or back, and V2SettlementTopUp.t.sol's TU-16 to TU-19
// cover the top-up implementation's own upgrade, initializers and size.

contract V2SettlementApprovalTopUpTest is V2SettlementApprovalTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}

contract V2SettlementEpochsTopUpTest is V2SettlementEpochsTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}

contract V2SettlementGovernanceTopUpTest is V2SettlementGovernanceTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}

contract V2SettlementStackTopUpTest is V2SettlementStackTest {
    function _newSettlementImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}

contract V2SettlementPhaseCTopUpTest is V2SettlementPhaseCTest {
    function _newPhaseCImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}

contract V2SettlementTimelockTopUpTest is V2SettlementTimelockTest {
    function _newPhaseCImplementation() internal override returns (address) {
        return address(new STSettlement2TopUp());
    }
}
