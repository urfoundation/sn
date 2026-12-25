// SPDX-License-Identifier: MIT
pragma solidity 0.8.24;

import {Test} from "forge-std/Test.sol";
import {stdError} from "forge-std/StdError.sol";
import {stdJson} from "forge-std/StdJson.sol";
import {MerkleProof} from "@openzeppelin/contracts/utils/cryptography/MerkleProof.sol";

import {Blake2b} from "../src/lib/Blake2b.sol";
import {LedgerTree} from "../src/LedgerTree.sol";
import {STSettlementVault} from "../src/STSettlementVault.sol";
import {STSubnet} from "../src/STSubnet.sol";
import {LedgerTreeHarness} from "./utils/LedgerTreeHarness.sol";

/// @dev The contracts' own hashes and proof checks against corpora that vetted
///      Go implementations made, all in sn/merkle/testdata:
///
///        ledger_parity_corpus.json   go-ethereum's keccak256 and an independent
///                                    tree builder (merkle/parity_corpus_test.go)
///        merkle_parity_corpus.json   the same, with go-ethereum's ABI encoder
///        blake2b_parity_corpus.json  golang.org/x/crypto (tools/parityvectors)
///
///      ledger_parity_corpus.json has the layout of ledger_v2_vectors.json; see
///      V2LedgerTreeVectors.t.sol for how it is decoded. Its trees hold equal
///      accounts and a zero total, so the checks here are the corpus's own
///      cases. stabi/bytecode_parity_test.go replays the corpora against the
///      deployed bytecode, without forge.
///
///      Written on 2026-12-19 where forge was not installed, so not yet run.
contract ParityCorpusTest is Test {
    using stdJson for string;

    struct LeafHashVector {
        bytes32 coldkey;
        bytes32 hash;
        uint256 value;
    }

    struct NodeHashVector {
        bytes32 hash;
        bytes32 leftHash;
        uint256 leftSum;
        bytes32 rightHash;
        uint256 rightSum;
    }

    struct DepthVector {
        uint256 depth;
        uint256 leafCount;
    }

    struct TreeVector {
        LedgerTree.Account[] accounts;
        uint256 depth;
        uint256 leafCount;
        string name;
        LedgerTree.PathNode[][] paths;
        LedgerTree.ProofNode[][] proofs;
        bytes32 root;
        uint256 total;
    }

    struct ProofCase {
        LedgerTree.Account account;
        string error;
        uint256 leafCount;
        string name;
        LedgerTree.ProofNode[] proof;
        bytes32 root;
        uint256 total;
        bool valid;
    }

    struct FaultCase {
        LedgerTree.Account account;
        string error;
        uint8 fault;
        uint256 leafCount;
        uint256 level;
        string name;
        LedgerTree.PathNode[] path;
        bytes32 root;
        uint256 total;
    }

    struct MerkleCase {
        bytes32 leaf;
        string name;
        bytes32[] proof;
        bytes32 root;
        bool valid;
    }

    struct PayoutLeaf {
        bytes32 coldkey;
        uint256 value;
    }

    struct PayoutTree {
        string leafType;
        PayoutLeaf[] leaves;
        string name;
        bytes32[][] proofs;
        bytes32 root;
    }

    string internal constant ACCOUNT = "JsonAccount(uint256 index,bytes32 coldkey,uint256 cumulative)";
    string internal constant PATH_NODE =
        "JsonPathNode(bytes32 leftHash,uint256 leftSum,bytes32 rightHash,uint256 rightSum)";
    string internal constant PROOF_NODE = "JsonProofNode(bytes32 hash,uint256 sum)";

    LedgerTreeHarness internal tree;

    function setUp() public {
        tree = new LedgerTreeHarness();
    }

    function _corpus(string memory name) internal view returns (string memory) {
        return vm.readFile(string.concat(vm.projectRoot(), "/../merkle/testdata/", name));
    }

    function _is(string memory value, string memory want) internal pure returns (bool) {
        return keccak256(bytes(value)) == keccak256(bytes(want));
    }

    function test_ledgerHashesAndDepths() public {
        string memory json = _corpus("ledger_parity_corpus.json");
        LeafHashVector[] memory leaves = abi.decode(
            vm.parseJsonTypeArray(
                json, ".leafHashes", "JsonLeafHash(bytes32 coldkey,bytes32 hash,uint256 value)"
            ),
            (LeafHashVector[])
        );
        assertGe(leaves.length, 24);
        for (uint256 i; i < leaves.length; i++) {
            assertEq(tree.leafHash(leaves[i].coldkey, leaves[i].value), leaves[i].hash, "leafHash");
        }
        NodeHashVector[] memory nodes = abi.decode(
            vm.parseJsonTypeArray(
                json,
                ".nodeHashes",
                "JsonNodeHash(bytes32 hash,bytes32 leftHash,uint256 leftSum,bytes32 rightHash,uint256 rightSum)"
            ),
            (NodeHashVector[])
        );
        assertGe(nodes.length, 24);
        for (uint256 i; i < nodes.length; i++) {
            NodeHashVector memory v = nodes[i];
            assertEq(tree.nodeHash(v.leftHash, v.leftSum, v.rightHash, v.rightSum), v.hash, "nodeHash");
        }
        DepthVector[] memory depths = abi.decode(
            vm.parseJsonTypeArray(json, ".depths", "JsonDepth(uint256 depth,uint256 leafCount)"),
            (DepthVector[])
        );
        assertGe(depths.length, 19);
        for (uint256 i; i < depths.length; i++) {
            assertEq(tree.depth(depths[i].leafCount), depths[i].depth, "depth");
        }
        uint256[] memory invalid = json.readUintArray(".invalidLeafCounts");
        assertGe(invalid.length, 3);
        for (uint256 i; i < invalid.length; i++) {
            vm.expectRevert(LedgerTree.InvalidLeafCount.selector);
            tree.depth(invalid[i]);
        }
    }

    function test_ledgerTrees() public view {
        string memory description = string.concat(
            "JsonTree(JsonAccount[] accounts,uint256 depth,uint256 leafCount,string name,",
            "JsonPathNode[][] paths,JsonProofNode[][] proofs,bytes32 root,uint256 total)",
            ACCOUNT,
            PATH_NODE,
            PROOF_NODE
        );
        TreeVector[] memory trees = abi.decode(
            vm.parseJsonTypeArray(_corpus("ledger_parity_corpus.json"), ".trees", description), (TreeVector[])
        );
        assertGe(trees.length, 8);
        for (uint256 t; t < trees.length; t++) {
            TreeVector memory v = trees[t];
            for (uint256 i; i < v.accounts.length; i++) {
                assertTrue(tree.verifyLeaf(v.root, v.total, v.leafCount, v.accounts[i], v.proofs[i]), v.name);
                (LedgerTree.Fault fault, uint256 level) =
                    tree.walkPath(v.root, v.total, v.leafCount, v.accounts[i], v.paths[i]);
                assertEq(uint8(fault), uint8(LedgerTree.Fault.None), v.name);
                assertEq(level, 0, v.name);
            }
        }
    }

    function test_ledgerProofCases() public {
        ProofCase[] memory cases = abi.decode(
            vm.parseJsonTypeArray(
                _corpus("ledger_parity_corpus.json"),
                ".proofCases",
                string.concat(
                    "JsonProofCase(JsonAccount account,string error,uint256 leafCount,string name,",
                    "JsonProofNode[] proof,bytes32 root,uint256 total,bool valid)",
                    ACCOUNT,
                    PROOF_NODE
                )
            ),
            (ProofCase[])
        );
        assertGe(cases.length, 75);
        for (uint256 i; i < cases.length; i++) {
            ProofCase memory c = cases[i];
            if (_is(c.error, "InvalidLeafCount")) {
                vm.expectRevert(LedgerTree.InvalidLeafCount.selector);
            } else if (_is(c.error, "ArithmeticOverflow")) {
                vm.expectRevert(stdError.arithmeticError);
            } else {
                assertEq(c.error, "", c.name);
            }
            assertEq(tree.verifyLeaf(c.root, c.total, c.leafCount, c.account, c.proof), c.valid, c.name);
        }
    }

    function test_ledgerFaultCases() public {
        FaultCase[] memory cases = abi.decode(
            vm.parseJsonTypeArray(
                _corpus("ledger_parity_corpus.json"),
                ".faultCases",
                string.concat(
                    "JsonFaultCase(JsonAccount account,string error,uint8 fault,uint256 leafCount,uint256 level,",
                    "string name,JsonPathNode[] path,bytes32 root,uint256 total)",
                    ACCOUNT,
                    PATH_NODE
                )
            ),
            (FaultCase[])
        );
        assertGe(cases.length, 66);
        for (uint256 i; i < cases.length; i++) {
            FaultCase memory c = cases[i];
            if (_is(c.error, "MalformedPath")) {
                vm.expectRevert(LedgerTree.MalformedPath.selector);
            } else if (_is(c.error, "InvalidLeafCount")) {
                vm.expectRevert(LedgerTree.InvalidLeafCount.selector);
            } else {
                assertEq(c.error, "", c.name);
            }
            (LedgerTree.Fault fault, uint256 level) =
                tree.walkPath(c.root, c.total, c.leafCount, c.account, c.path);
            assertEq(uint8(fault), c.fault, c.name);
            assertEq(level, c.level, c.name);
        }
    }

    /// The payout leaves of both v1 contracts, under the corpus's roots, and
    /// OpenZeppelin's verifier on the corpus's valid and changed proofs.
    function test_payoutLeavesAndProofs() public {
        string memory json = _corpus("merkle_parity_corpus.json");
        STSettlementVault vault =
            new STSettlementVault(521, bytes32(uint256(1)), bytes32(uint256(2)), 1, 1, address(3));
        STSubnet subnet = new STSubnet();
        PayoutTree[] memory trees = abi.decode(
            vm.parseJsonTypeArray(
                json,
                ".trees",
                string.concat(
                    "JsonPayoutTree(string leafType,JsonPayoutLeaf[] leaves,string name,bytes32[][] proofs,",
                    "bytes32 root)JsonPayoutLeaf(bytes32 coldkey,uint256 value)"
                )
            ),
            (PayoutTree[])
        );
        assertGe(trees.length, 12);
        for (uint256 t; t < trees.length; t++) {
            PayoutTree memory v = trees[t];
            assertEq(v.leafType, "payout", v.name);
            for (uint256 i; i < v.leaves.length; i++) {
                bytes32 leaf = vault.payoutLeaf(v.leaves[i].coldkey, v.leaves[i].value);
                assertEq(subnet.minerLeafHash(v.leaves[i].coldkey, v.leaves[i].value), leaf, v.name);
                assertTrue(MerkleProof.verify(v.proofs[i], v.root, leaf), v.name);
            }
        }
        MerkleCase[] memory cases = abi.decode(
            vm.parseJsonTypeArray(
                json,
                ".proofCases",
                "JsonMerkleCase(bytes32 leaf,string name,bytes32[] proof,bytes32 root,bool valid)"
            ),
            (MerkleCase[])
        );
        assertGe(cases.length, 175);
        for (uint256 i; i < cases.length; i++) {
            MerkleCase memory c = cases[i];
            assertEq(MerkleProof.verify(c.proof, c.root, c.leaf), c.valid, c.name);
        }
    }

    /// The local EIP-152 reference at every length it takes, and the custody
    /// mapping of addresses computed with it.
    function test_blake2b256() public view {
        string memory json = _corpus("blake2b_parity_corpus.json");
        bytes32[] memory hashes = json.readBytes32Array(".blake2b256");
        assertEq(hashes.length, 129);
        for (uint256 length; length < hashes.length; length++) {
            bytes memory data = new bytes(length);
            for (uint256 i; i < length; i++) {
                data[i] = bytes1(uint8(i));
            }
            assertEq(Blake2b.hash256(data), hashes[length], "hash256");
        }
        address[] memory accounts = json.readAddressArray(".accounts");
        bytes32[] memory mirrors = json.readBytes32Array(".mirrors");
        assertEq(accounts.length, 32);
        for (uint256 i; i < accounts.length; i++) {
            assertEq(Blake2b.hash256(abi.encodePacked("evm:", accounts[i])), mirrors[i], "mirror");
        }
    }
}
