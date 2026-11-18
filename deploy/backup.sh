#!/usr/bin/env bash
#
# Faz uma cópia de segurança do banco do RAVO NETWORK MONITOR.
#
# Uso:
#   sudo ./backup.sh [diretório-de-destino]
#
# Com o utilitário sqlite3 instalado, a cópia é feita a quente (sem parar o
# serviço). Sem ele, o serviço é parado por alguns instantes para copiar o
# banco e os arquivos do modo WAL de forma consistente.

set -euo pipefail

SERVICE_NAME="ravo-monitor"
CONFIG_FILE="/etc/${SERVICE_NAME}/config.json"
DATA_DIR="/var/lib/${SERVICE_NAME}"
BACKUP_DIR="${1:-/var/backups/${SERVICE_NAME}}"
KEEP=14

die() {
  echo "erro: $*" >&2
  exit 1
}

if [[ "${EUID}" -ne 0 ]]; then
  die "execute como root (sudo ./backup.sh)"
fi

DB_PATH="${DATA_DIR}/ravo.db"
if [[ -f "${CONFIG_FILE}" ]]; then
  PARSED="$(sed -n 's/.*"database_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "${CONFIG_FILE}")"
  if [[ -n "${PARSED}" ]]; then
    DB_PATH="${PARSED}"
  fi
fi

[[ -f "${DB_PATH}" ]] || die "banco não encontrado: ${DB_PATH}"

mkdir -p "${BACKUP_DIR}"
STAMP="$(date +%Y%m%d-%H%M%S)"
TARGET="${BACKUP_DIR}/ravo-${STAMP}.db"

# Quando o sqlite3 não está disponível, o serviço é parado por alguns
# instantes. O trap garante que ele volte a subir mesmo se a cópia falhar.
WAS_RUNNING=0
restore_service() {
  if [[ "${WAS_RUNNING}" -eq 1 ]] && ! systemctl is-active --quiet "${SERVICE_NAME}.service"; then
    echo "==> subindo o serviço novamente" >&2
    systemctl start "${SERVICE_NAME}.service" || true
  fi
}
trap restore_service EXIT

if command -v sqlite3 >/dev/null 2>&1; then
  echo "==> cópia a quente com sqlite3 (o serviço continua rodando)"
  sqlite3 "${DB_PATH}" ".backup '${TARGET}'"
else
  echo "==> sqlite3 não instalado; parando o serviço para copiar com segurança"
  echo "    (instale o pacote sqlite3 para fazer backup sem interrupção)"
  if systemctl is-active --quiet "${SERVICE_NAME}.service"; then
    WAS_RUNNING=1
    systemctl stop "${SERVICE_NAME}.service"
  fi

  cp -p "${DB_PATH}" "${TARGET}"
  if [[ -f "${DB_PATH}-wal" ]]; then
    cp -p "${DB_PATH}-wal" "${TARGET}-wal"
  fi
  if [[ -f "${DB_PATH}-shm" ]]; then
    cp -p "${DB_PATH}-shm" "${TARGET}-shm"
  fi

  if [[ "${WAS_RUNNING}" -eq 1 ]]; then
    systemctl start "${SERVICE_NAME}.service"
    WAS_RUNNING=0
  fi
fi

gzip -f "${TARGET}" 2>/dev/null || true
echo "==> cópia criada: ${TARGET}.gz"

echo "==> removendo cópias mais antigas (mantendo as ${KEEP} últimas)"
ls -1t "${BACKUP_DIR}"/ravo-*.db.gz 2>/dev/null | tail -n "+$((KEEP + 1))" | while read -r old; do
  rm -f "${old}"
  echo "    removida: ${old}"
done

echo "backup concluído."
