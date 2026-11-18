#!/usr/bin/env bash
#
# Substitui o binário do RAVO NETWORK MONITOR e reinicia o serviço.
#
# Uso:
#   sudo ./update.sh [caminho-do-binario-linux-amd64]
#
# Faz uma cópia de segurança do banco antes de trocar a versão.

set -euo pipefail

SERVICE_NAME="ravo-monitor"
INSTALL_DIR="/opt/${SERVICE_NAME}"
DATA_DIR="/var/lib/${SERVICE_NAME}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BINARY_SRC="${1:-${SCRIPT_DIR}/${SERVICE_NAME}-linux-amd64}"

die() {
  echo "erro: $*" >&2
  exit 1
}

if [[ "${EUID}" -ne 0 ]]; then
  die "execute como root (sudo ./update.sh)"
fi

[[ -f "${BINARY_SRC}" ]] || die "binário não encontrado: ${BINARY_SRC}"
[[ -x "${INSTALL_DIR}/${SERVICE_NAME}" ]] ||
  die "serviço não instalado; rode ./install.sh primeiro"

echo "==> copiando segurança do banco"
"${SCRIPT_DIR}/backup.sh"

echo "==> parando o serviço"
systemctl stop "${SERVICE_NAME}.service"

echo "==> instalando a nova versão"
install -o root -g root -m 0755 "${BINARY_SRC}" "${INSTALL_DIR}/${SERVICE_NAME}"

echo "==> iniciando o serviço"
systemctl start "${SERVICE_NAME}.service"

sleep 2
if ! systemctl is-active --quiet "${SERVICE_NAME}.service"; then
  echo "o serviço não voltou a ficar ativo; últimas mensagens do log:" >&2
  journalctl -u "${SERVICE_NAME}.service" -n 30 --no-pager >&2
  exit 1
fi

echo "atualização concluída."
