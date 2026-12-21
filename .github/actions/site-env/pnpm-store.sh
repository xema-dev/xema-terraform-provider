# GENERATED from tooling/ci/integration-pass/snippets/pnpm-store.sh
# source-sha256: 373ce1a69ff2ba9ae7500e0b65592081cda4fd1f23360f7ce65fc832876ee343
store="${XEMA_PNPM_STORE_DIR:-}"
if [ -z "${store}" ] && [ -n "${PNPM_STORE_DIR:-}" ]; then
  # @deprecated expand step: the repository variable PNPM_STORE_DIR holds one path for every host. Delete this branch (the contract step)
  # once every runner sets XEMA_PNPM_STORE_DIR in its own environment.
  store="${PNPM_STORE_DIR}"
fi
if [ -z "${store}" ]; then
  store="${RUNNER_TEMP}/pnpm-store"
  echo "::warning::XEMA_PNPM_STORE_DIR is not set on this runner and the repository has no PNPM_STORE_DIR: using the job-local store ${store} (cold every job)"
fi
mkdir -p "${store}"
echo "pnpm_config_store_dir=${store}" >> "${GITHUB_ENV}"
