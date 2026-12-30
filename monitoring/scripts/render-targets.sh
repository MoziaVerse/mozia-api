#!/usr/bin/env bash
set -euo pipefail

# Renders Prometheus file_sd_configs target JSON files from .env.monitoring so
# Plan A (separate monitoring host) and single-host testing share one prometheus.yml.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MON_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${1:-${MON_DIR}/.env.monitoring}"

if [[ -f "$ENV_FILE" ]]; then
  set -a
  # shellcheck disable=SC1090
  # Accept files checked out with CRLF on Windows. Process substitution keeps
  # the secret file on disk and only removes carriage returns while sourcing.
  source <(sed 's/\r$//' "$ENV_FILE")
  set +a
fi

TARGET_DIR="${MON_DIR}/prometheus/targets"
mkdir -p "$TARGET_DIR"
chmod 755 "$TARGET_DIR"

HOST_IP="${BUSINESS_HOST_IP:-172.16.10.110}"
ENV_NAME="${ALERT_ENV:-prod}"
PRIMARY_PORT="${MOZIA_PRIMARY_METRICS_PORT:-9091}"
REPLICA_PORT="${MOZIA_REPLICA_METRICS_PORT:-9092}"
NODE_PORT="${NODE_EXPORTER_PORT:-9100}"
CADVISOR_PORT="${CADVISOR_PORT:-8088}"
PG_PORT="${POSTGRES_EXPORTER_PORT:-9187}"
REDIS_PORT="${REDIS_EXPORTER_PORT:-9121}"

cat > "${TARGET_DIR}/mozia_api.json" <<EOF
[
  {
    "targets": ["${HOST_IP}:${PRIMARY_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "node_name": "mozia-api-primary",
      "role": "master"
    }
  },
  {
    "targets": ["${HOST_IP}:${REPLICA_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "node_name": "mozia-api-replica",
      "role": "slave"
    }
  }
]
EOF

cat > "${TARGET_DIR}/node_exporter.json" <<EOF
[
  {
    "targets": ["${HOST_IP}:${NODE_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "host": "mozia-api-host"
    }
  }
]
EOF

cat > "${TARGET_DIR}/cadvisor.json" <<EOF
[
  {
    "targets": ["${HOST_IP}:${CADVISOR_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "host": "mozia-api-host"
    }
  }
]
EOF

cat > "${TARGET_DIR}/postgres_exporter.json" <<EOF
[
  {
    "targets": ["${HOST_IP}:${PG_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "host": "mozia-api-host"
    }
  }
]
EOF

cat > "${TARGET_DIR}/redis_exporter.json" <<EOF
[
  {
    "targets": ["${HOST_IP}:${REDIS_PORT}"],
    "labels": {
      "env": "${ENV_NAME}",
      "host": "mozia-api-host"
    }
  }
]
EOF

# Always create metrics_token file (empty when METRICS_TOKEN is unset;
# Prometheus handles empty credentials_file cleanly, or switch off auth if needed).
umask 077
printf '%s' "${METRICS_TOKEN:-}" > "${TARGET_DIR}/metrics_token"

# If METRICS_TOKEN is empty, strip the authorization block from active runtime config
# by generating prometheus.runtime.yml so Prometheus never sends an empty "Bearer " header.
HAS_MOZIA_METRICS_TOKEN=0
if [[ -n "${METRICS_TOKEN:-}" ]]; then
  HAS_MOZIA_METRICS_TOKEN=1
fi
HAS_TOKENPOWER_METRICS_TOKEN=0
if [[ -n "${TOKENPOWER_METRICS_TOKEN:-}" ]]; then
  HAS_TOKENPOWER_METRICS_TOKEN=1
fi

awk -v has_mozia_token="${HAS_MOZIA_METRICS_TOKEN}" -v has_tokenpower_token="${HAS_TOKENPOWER_METRICS_TOKEN}" '
  /^  - job_name:/ { job=$0; skip=0; print; next }
  skip && /^      / { next }
  skip { skip=0 }
  job ~ /job_name: mozia_api/ && has_mozia_token == 0 && /^    authorization:$/ { skip=1; next }
  job ~ /job_name: tokenpower_newapi/ && has_tokenpower_token == 0 && /^    authorization:$/ { skip=1; next }
  { print }
' "${MON_DIR}/prometheus/prometheus.yml" > "${TARGET_DIR}/prometheus.runtime.yml"

chmod 644 "${TARGET_DIR}"/*.json "${TARGET_DIR}/prometheus.runtime.yml" "${TARGET_DIR}/metrics_token"

# TokenPower is optional. When TOKENPOWER_BUSINESS_HOST_IP is unset, remove
# previously rendered TokenPower targets so a disabled integration cannot keep
# scraping stale addresses.
TOKENPOWER_HOST_IP="${TOKENPOWER_BUSINESS_HOST_IP:-}"
umask 077
printf '%s' "${TOKENPOWER_METRICS_TOKEN:-}" > "${TARGET_DIR}/tokenpower_metrics_token"
if [[ -n "${TOKENPOWER_HOST_IP}" ]]; then
  if [[ -z "${TOKENPOWER_METRICS_TOKEN:-}" ]]; then
    echo "TOKENPOWER_METRICS_TOKEN is required when TOKENPOWER_BUSINESS_HOST_IP is set" >&2
    exit 1
  fi
  TOKENPOWER_ENV_NAME="${TOKENPOWER_ENV_NAME:-${ENV_NAME}}"
  TOKENPOWER_METRICS_PORT="${TOKENPOWER_METRICS_PORT:-9091}"
  TOKENPOWER_NODE_PORT="${TOKENPOWER_NODE_EXPORTER_PORT:-9100}"
  TOKENPOWER_CADVISOR_PORT="${TOKENPOWER_CADVISOR_PORT:-8088}"
  TOKENPOWER_NEWAPI_PG_PORT="${TOKENPOWER_NEWAPI_POSTGRES_EXPORTER_PORT:-9187}"
  TOKENPOWER_SUB2API_PG_PORT="${TOKENPOWER_SUB2API_POSTGRES_EXPORTER_PORT:-9188}"
  TOKENPOWER_NEWAPI_REDIS_PORT="${TOKENPOWER_NEWAPI_REDIS_EXPORTER_PORT:-9121}"
  TOKENPOWER_SUB2API_REDIS_PORT="${TOKENPOWER_SUB2API_REDIS_EXPORTER_PORT:-9122}"
  TOKENPOWER_SUB2API_HEALTH_URL="${TOKENPOWER_SUB2API_HEALTH_URL:-https://sub.tokenpower.link/health}"

  cat > "${TARGET_DIR}/tokenpower_newapi.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_METRICS_PORT}"],
    "labels": {
      "env": "${TOKENPOWER_ENV_NAME}",
      "service": "tokenpower",
      "node_name": "tokenpower-newapi",
      "role": "gateway"
    }
  }
]
EOF

  cat > "${TARGET_DIR}/tokenpower_node.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_NODE_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "host": "tokenpower-host"}
  }
]
EOF

  cat > "${TARGET_DIR}/tokenpower_cadvisor.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_CADVISOR_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "host": "tokenpower-host"}
  }
]
EOF

  cat > "${TARGET_DIR}/tokenpower_postgres.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_NEWAPI_PG_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "database": "newapi"}
  },
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_SUB2API_PG_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "database": "sub2api"}
  }
]
EOF

  cat > "${TARGET_DIR}/tokenpower_redis.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_NEWAPI_REDIS_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "database": "newapi"}
  },
  {
    "targets": ["${TOKENPOWER_HOST_IP}:${TOKENPOWER_SUB2API_REDIS_PORT}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "database": "sub2api"}
  }
]
EOF

  cat > "${TARGET_DIR}/tokenpower_blackbox.json" <<EOF
[
  {
    "targets": ["${TOKENPOWER_SUB2API_HEALTH_URL}"],
    "labels": {"env": "${TOKENPOWER_ENV_NAME}", "service": "tokenpower", "component": "sub2api"}
  }
]
EOF
  chmod 644 "${TARGET_DIR}/tokenpower_newapi.json" "${TARGET_DIR}/tokenpower_node.json" "${TARGET_DIR}/tokenpower_cadvisor.json" "${TARGET_DIR}/tokenpower_postgres.json" "${TARGET_DIR}/tokenpower_redis.json" "${TARGET_DIR}/tokenpower_blackbox.json" "${TARGET_DIR}/tokenpower_metrics_token"
else
  rm -f "${TARGET_DIR}/tokenpower_newapi.json" "${TARGET_DIR}/tokenpower_node.json" "${TARGET_DIR}/tokenpower_cadvisor.json" "${TARGET_DIR}/tokenpower_postgres.json" "${TARGET_DIR}/tokenpower_redis.json" "${TARGET_DIR}/tokenpower_blackbox.json"
fi

echo "[render-targets] Rendered Prometheus targets for ${HOST_IP} (env=${ENV_NAME}) into ${TARGET_DIR}"
