#!/usr/bin/env bash
# Regenerate the STSubnet Go bindings from the exported forge ABI.
#
# Source of truth: sn/evm (Foundry). Pipeline:
#   cd evm && forge build
#   jq .abi out/STSubnet.sol/STSubnet.json > abi/STSubnet.abi.json
#   ./stabi/generate.sh          (write generated files)
#   ./stabi/generate.sh --check  (verify without modifying the checkout)
#
# Requires the exact abigen release matching go.mod:
#   go install github.com/ethereum/go-ethereum/cmd/abigen@v1.17.0
set -euo pipefail

cd "$(dirname "$0")"

mode="${1:---write}"
if [[ $# -gt 0 ]]; then shift; fi
if [[ "$mode" != "--write" && "$mode" != "--check" && "$mode" != "--preflight" ]]; then
    echo "usage: $0 [--write|--check|--preflight] [--artifacts /absolute/forge/out]" >&2
    exit 2
fi

# A gate checks only its own completed full compilation graph. An explicit
# missing input cannot fall back to another invocation's canonical out tree.
artifact_root="../evm/out"
if [[ $# -ne 0 ]]; then
    if [[ $# -ne 2 || "$1" != "--artifacts" || "$mode" != "--check" ]]; then
        echo "--artifacts requires --check and one absolute directory" >&2
        exit 2
    fi
    artifact_root="$2"
    if [[ "$artifact_root" != /* || ! -d "$artifact_root" || -L "$artifact_root" ]] ||
        [[ "$(cd -- "$artifact_root" && pwd -P)" != "$artifact_root" ]]; then
        echo "explicit artifact directory is not an absolute physical directory: $artifact_root" >&2
        exit 1
    fi
fi

expected_go_ethereum_version="v1.17.0"
expected_abigen_output="abigen version 1.17.0-stable"
expected_abigen_release_output="abigen version 1.17.0-stable-0cf3d3ba"
go_ethereum_version=""
while read -r first second third _; do
    if [[ "$first" == "github.com/ethereum/go-ethereum" ]]; then
        go_ethereum_version="$second"
    elif [[ "$first" == "require" && "$second" == "github.com/ethereum/go-ethereum" ]]; then
        go_ethereum_version="$third"
    fi
done < ../go.mod
if [[ "$go_ethereum_version" != "$expected_go_ethereum_version" ]]; then
    echo "go.mod requires go-ethereum ${go_ethereum_version:-<missing>}; stabi generation requires $expected_go_ethereum_version" >&2
    echo "update the pinned generator version and regenerate the bindings together" >&2
    exit 1
fi

abigen=""
if [[ -n "${ABIGEN:-}" ]]; then
    if ! abigen="$(command -v "$ABIGEN" 2>/dev/null)"; then
        echo "ABIGEN does not name an executable: $ABIGEN" >&2
        exit 1
    fi
elif abigen="$(command -v abigen 2>/dev/null)"; then
    :
elif command -v go >/dev/null 2>&1; then
    go_bin="$(go env GOBIN)"
    if [[ -n "$go_bin" && -x "$go_bin/abigen" ]]; then
        abigen="$go_bin/abigen"
    else
        go_path="$(go env GOPATH)"
        first_go_path="${go_path%%:*}"
        if [[ -n "$first_go_path" && -x "$first_go_path/bin/abigen" ]]; then
            abigen="$first_go_path/bin/abigen"
        fi
    fi
fi
if [[ -z "$abigen" ]]; then
    echo "required tool '$expected_abigen_output' was not found in ABIGEN, PATH, GOBIN, or the first GOPATH/bin" >&2
    echo "install it with: go install github.com/ethereum/go-ethereum/cmd/abigen@$expected_go_ethereum_version" >&2
    exit 1
fi

if ! actual_abigen_output="$("$abigen" --version 2>&1)"; then
    echo "could not read abigen version from $abigen: $actual_abigen_output" >&2
    exit 1
fi
if [[ "$actual_abigen_output" != "$expected_abigen_output" && "$actual_abigen_output" != "$expected_abigen_release_output" ]]; then
    echo "wrong abigen version at $abigen: got '$actual_abigen_output', want '$expected_abigen_output' or '$expected_abigen_release_output'" >&2
    echo "install it with: go install github.com/ethereum/go-ethereum/cmd/abigen@$expected_go_ethereum_version" >&2
    exit 1
fi
if [[ "$mode" == "--preflight" ]]; then
    printf '%s\n' "$actual_abigen_output"
    exit 0
fi

temporary_dir="$(mktemp -d)"
trap 'rm -rf -- "$temporary_dir"' EXIT

jq -c .abi "$artifact_root/STSubnet.sol/STSubnet.json" > "$temporary_dir/STSubnet.abi.json"
jq -c .abi "$artifact_root/STCoordinator.sol/STCoordinator.json" > "$temporary_dir/STCoordinator.abi.json"
jq -c .abi "$artifact_root/STSettlementVault.sol/STSettlementVault.json" > "$temporary_dir/STSettlementVault.abi.json"
jq -c .abi "$artifact_root/STReserveSink.sol/STReserveSink.json" > "$temporary_dir/STReserveSink.abi.json"
jq -c .abi "$artifact_root/STValidatorEvidence.sol/STValidatorEvidence.json" > "$temporary_dir/STValidatorEvidence.abi.json"
jq -c .abi "$artifact_root/STSettlementVault2.sol/STSettlementVault2.json" > "$temporary_dir/STSettlementVault2.abi.json"
# The STSettlement2 proxy's binding is its newest implementation's ABI,
# STSettlement2Ctf (CAPTURETHEFLAG.md §3.1), which keeps every phase A and
# phase C function, event and error and adds the capture the flag calls.
jq -c .abi "$artifact_root/STSettlement2Ctf.sol/STSettlement2Ctf.json" > "$temporary_dir/STSettlement2.abi.json"
# The operator top-up implementation (evm/src/STSettlement2TopUp.sol) is
# built on phase C and not yet scheduled. Only what it adds to the proxy's
# surface above (topUp, topUpTarget, OperatorTopUp and their errors) is bound,
# as a type of its own: the rest is phase C's, which that binding holds, and
# abigen v2 would declare its multi-value outputs a second time.
jq -c --slurpfile base "$temporary_dir/STSettlement2.abi.json" '.abi - $base[0]' \
    "$artifact_root/STSettlement2TopUp.sol/STSettlement2TopUp.json" > "$temporary_dir/STSettlement2TopUp.abi.json"
jq -c .abi "$artifact_root/STClaimBatcher.sol/STClaimBatcher.json" > "$temporary_dir/STClaimBatcher.abi.json"
jq -c .abi "$artifact_root/STCtfCarry.sol/STCtfCarry.json" > "$temporary_dir/STCtfCarry.abi.json"
# The settlement v2 contracts, the top-up implementation, the claim batcher
# and the CTF carry contract share struct types, so one combined pass binds
# all five without duplicate type declarations.
jq -n --slurpfile settlement "$temporary_dir/STSettlement2.abi.json" --slurpfile vault "$temporary_dir/STSettlementVault2.abi.json" \
    --slurpfile batcher "$temporary_dir/STClaimBatcher.abi.json" --slurpfile carry "$temporary_dir/STCtfCarry.abi.json" \
    --slurpfile topup "$temporary_dir/STSettlement2TopUp.abi.json" \
    '{contracts: {"STSettlement2.sol:STSettlement2": {abi: $settlement[0]}, "STSettlementVault2.sol:STSettlementVault2": {abi: $vault[0]}, "STClaimBatcher.sol:STClaimBatcher": {abi: $batcher[0]}, "STCtfCarry.sol:STCtfCarry": {abi: $carry[0]}, "STSettlement2TopUp.sol:STSettlement2TopUp": {abi: $topup[0]}}}' \
    > "$temporary_dir/stsettlement2.combined.json"

"$abigen" --v2 \
    --abi "$temporary_dir/STSubnet.abi.json" \
    --pkg stabi \
    --type STSubnet \
    --out "$temporary_dir/stsubnet.go"

"$abigen" --v2 \
    --abi "$temporary_dir/STCoordinator.abi.json" \
    --pkg stabi \
    --type STCoordinator \
    --out "$temporary_dir/stcoordinator.go"

"$abigen" --v2 \
    --abi "$temporary_dir/STSettlementVault.abi.json" \
    --pkg stabi \
    --type STSettlementVault \
    --out "$temporary_dir/stsettlementvault.go"

"$abigen" --v2 \
    --abi "$temporary_dir/STReserveSink.abi.json" \
    --pkg stabi \
    --type STReserveSink \
    --out "$temporary_dir/streservesink.go"

"$abigen" --v2 \
    --abi "$temporary_dir/STValidatorEvidence.abi.json" \
    --pkg stabi \
    --type STValidatorEvidence \
    --out "$temporary_dir/stvalidatorevidence.go"

"$abigen" --v2 \
    --combined-json "$temporary_dir/stsettlement2.combined.json" \
    --pkg stabi \
    --out "$temporary_dir/stsettlement2.go"

generated=(
    "STSubnet.abi.json:../evm/abi/STSubnet.abi.json"
    "STCoordinator.abi.json:../evm/abi/STCoordinator.abi.json"
    "STSettlementVault.abi.json:../evm/abi/STSettlementVault.abi.json"
    "STReserveSink.abi.json:../evm/abi/STReserveSink.abi.json"
    "STValidatorEvidence.abi.json:../evm/abi/STValidatorEvidence.abi.json"
    "STSettlementVault2.abi.json:../evm/abi/STSettlementVault2.abi.json"
    "STSettlement2.abi.json:../evm/abi/STSettlement2.abi.json"
    "STClaimBatcher.abi.json:../evm/abi/STClaimBatcher.abi.json"
    "STCtfCarry.abi.json:../evm/abi/STCtfCarry.abi.json"
    "STSettlement2TopUp.abi.json:../evm/abi/STSettlement2TopUp.abi.json"
    "stsubnet.go:stsubnet.go"
    "stcoordinator.go:stcoordinator.go"
    "stsettlementvault.go:stsettlementvault.go"
    "streservesink.go:streservesink.go"
    "stvalidatorevidence.go:stvalidatorevidence.go"
    "stsettlement2.go:stsettlement2.go"
    "STSubnet.abi.json:../stctl/st_abi.json"
)

for entry in "${generated[@]}"; do
    source_name="${entry%%:*}"
    destination="${entry#*:}"
    if [[ "$mode" == "--check" ]]; then
        if ! cmp -s "$temporary_dir/$source_name" "$destination"; then
            echo "generated binding/ABI is stale: $destination; run ./stabi/generate.sh" >&2
            exit 1
        fi
        if [[ "$(stat -c '%a' "$destination")" != "644" ]]; then
            echo "generated binding/ABI has non-portable mode: $destination; run ./stabi/generate.sh" >&2
            exit 1
        fi
    else
        install -m 0644 "$temporary_dir/$source_name" "$destination"
    fi
done

# stctl is a quarantined pre-1.0 monolith diagnostic. Keep its packaged ABI
# coherent with the legacy STSubnet binding; release clients use the other
# generated bindings above and sim-testnet embeds the reviewed bytecode.
