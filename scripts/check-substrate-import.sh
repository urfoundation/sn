#!/usr/bin/env bash
# Verify the original module bytes and the forward patch in a private copy.
set -euo pipefail
source_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/../third_party/go-substrate-rpc-client" && pwd -P)"
scratch="$(mktemp -d)"
trap 'rm -rf -- "$scratch"' EXIT
cp -R "$source_dir" "$scratch/import"
(
  cd "$scratch/import"
  # A temporary folder may itself be inside a checkout.
  export GIT_CEILING_DIRECTORIES="$(cd .. && pwd -P)"
  git apply --reverse UPSTREAM.patch
  if command -v sha256sum >/dev/null; then
    sha256sum --check --quiet UPSTREAM.sha256
  else
    shasum -a 256 --check --quiet UPSTREAM.sha256
  fi
  git apply UPSTREAM.patch
)
diff -qr "$source_dir" "$scratch/import"
