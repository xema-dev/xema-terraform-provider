#!/usr/bin/env bash
# GENERATED from tooling/ci/ci-steps/gitleaks-scan-tree.sh
# source-sha256: b2113b433ffa53c5f9f3ba5a1d7825dbe6004f8801aad672b8606f0123634bd0
# Builds the tree the gitleaks action scans and prints the config to scan it with (XEMA-9737).
#   gitleaks-scan-tree.sh <empty-dest-dir>      run from inside the repository
#   TRUSTED_CONFIG_DIR=<dir> gitleaks-scan-tree.sh <empty-dest-dir>
#                                               the config and the exemptions come from <dir> (a checkout of the landing branch), never from the tree under scan:
#                                               the tree's own .gitleaks.toml, .gitleaksignore and the base rules the config extends (.github/gitleaks-base.toml,
#                                               tooling/ci/ci-steps/gitleaks-base.toml) are replaced by <dir>'s (absent there: removed), so a unit cannot allowlist
#                                               itself, exempt a finding or empty the rules; its edit to them applies after it lands.
# The tree holds EVERY file `git ls-files` lists at HEAD, whatever .gitattributes says: `git archive` honours `export-ignore`, so a
# commit could drop a tracked file from the scan; checkout-index from a temporary index of HEAD does not. Untracked and ignored
# leftovers on a self-hosted runner never enter it. The config (printed, relative to <dest>) is the repository's own .gitleaks.toml
# when tracked, whose [extend] table (comments ignored) must set `useDefault = true` or `path` to the stamped base
# (else the default rules would be lost);
# otherwise .github/gitleaks-base.toml.
set -euo pipefail
dest="${1:?usage: gitleaks-scan-tree.sh <empty-dest-dir>}"
mkdir -p "${dest}"
[ -z "$(ls -A "${dest}")" ] || { echo "::error::${dest} is not empty" >&2; exit 1; }
dest="$(cd "${dest}" && pwd)"
index="$(mktemp)"
trap 'rm -f "${index}"' EXIT
GIT_INDEX_FILE="${index}" git read-tree HEAD
GIT_INDEX_FILE="${index}" git checkout-index -a --prefix="${dest}/"
if [ -n "${TRUSTED_CONFIG_DIR:-}" ]; then
  for config_file in .gitleaks.toml .gitleaksignore .github/gitleaks-base.toml tooling/ci/ci-steps/gitleaks-base.toml; do
    rm -f "${dest}/${config_file}"
    if [ -f "${TRUSTED_CONFIG_DIR}/${config_file}" ]; then
      mkdir -p "${dest}/$(dirname "${config_file}")"
      cp "${TRUSTED_CONFIG_DIR}/${config_file}" "${dest}/${config_file}"
    fi
  done
fi
if [ -f "${dest}/.gitleaks.toml" ]; then
  # Comments are dropped, then only the lines inside the [extend] table count (any other table header ends it): the config is
  # accepted when it sets useDefault = true there, or a path equal to the stamped base (the aggregator's own copy included).
  if ! sed -E 's/[[:space:]]*#.*$//' "${dest}/.gitleaks.toml" | awk '
      /^[[:space:]]*\[/ { in_extend = ($0 ~ /^[[:space:]]*\[extend\][[:space:]]*$/); next }
      in_extend && /^[[:space:]]*useDefault[[:space:]]*=[[:space:]]*true[[:space:]]*$/ { ok = 1 }
      in_extend && /^[[:space:]]*path[[:space:]]*=[[:space:]]*["\047](\.github|tooling\/ci\/ci-steps)\/gitleaks-base\.toml["\047][[:space:]]*$/ { ok = 1 }
      END { exit ok ? 0 : 1 }'; then
    echo "::error::.gitleaks.toml's [extend] table sets neither useDefault = true nor path = \".github/gitleaks-base.toml\": the default token rules would be lost" >&2
    exit 1
  fi
  echo .gitleaks.toml
elif [ -f "${dest}/.github/gitleaks-base.toml" ]; then
  echo .github/gitleaks-base.toml
else
  echo "::error::neither .gitleaks.toml nor .github/gitleaks-base.toml is tracked at HEAD" >&2
  exit 1
fi
