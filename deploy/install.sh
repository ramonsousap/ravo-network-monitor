#!/usr/bin/env bash
#
# Instala o RAVO NETWORK MONITOR como serviço systemd no Ubuntu Server.
#
# Uso:
#   sudo ./install.sh [caminho-do-binario-linux-amd64]
#
# Sem argumento, usa ./ravo-monitor-linux-amd64 ao lado deste script.
# A operação é idempotente: rodar de novo apenas atualiza o binário e a unit.

set -euo pipefail

SERVICE_USER="ravo"
SERVICE_NAME="ravo-monitor"
INSTALL_DIR="/opt/${SERVICE_NAME}"
CONFIG_DIR="/etc/${SERVICE_NAME}"
DATA_DIR="/var/lib/${SERVICE_NAME}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BINARY_SRC="${1:-${SCRIPT_DIR}/${SERVICE_NAME}-linux-amd64}"
UNIT_SRC="${SCRIPT_DIR}/${SERVICE_NAME}.service"
CONFIG_SRC="${SCRIPT_DIR}/config.example.json"

die() {
  echo "erro: $*" >&2
  exit 1
}

if [[ "${EUID}" -ne 0 ]]; then
  die "execute como root (sudo ./install.sh)"
fi

command -v systemctl >/dev/null 2>&1 || die "systemd não encontrado neste sistema"
[[ -f "${UNIT_SRC}" ]] || die "arquivo systemd não encontrado: ${UNIT_SRC}"
[[ -f "${CONFIG_SRC}" ]] || die "configuração de exemplo não encontrada: ${CONFIG_SRC}"

# Sem um binário ao lado do script, a versão publicada é baixada da release e
# conferida pelo SHA256. É o caminho do instalador de uma linha, e garante que
# o executável venha do código-fonte da versão instalada.
TMP_DIR=""
cleanup() {
  [[ -n "${TMP_DIR}" ]] && rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

if [[ ! -f "${BINARY_SRC}" ]]; then
  [[ -f "${SCRIPT_DIR}/lib.sh" ]] || die "lib.sh não encontrado ao lado de install.sh"
  # shellcheck source=deploy/lib.sh
  source "${SCRIPT_DIR}/lib.sh"

  VERSION="$(ravo_resolve_version "${RAVO_VERSION:-}")"
  TMP_DIR="$(mktemp -d)"
  BINARY_SRC="${TMP_DIR}/${SERVICE_NAME}-linux-amd64"

  echo "==> baixando a versão ${VERSION} e conferindo o SHA256"
  ravo_download_binary "${VERSION}" "${BINARY_SRC}"
fi

[[ -f "${BINARY_SRC}" ]] || die "binário não encontrado: ${BINARY_SRC}"

echo "==> criando usuário de serviço ${SERVICE_USER}"
if ! id -u "${SERVICE_USER}" >/dev/null 2>&1; then
  useradd \
    --system \
    --no-create-home \
    --home-dir "${DATA_DIR}" \
    --shell /usr/sbin/nologin \
    --comment "RAVO NETWORK MONITOR" \
    "${SERVICE_USER}"
fi

echo "==> criando diretórios"
mkdir -p "${INSTALL_DIR}" "${CONFIG_DIR}" "${DATA_DIR}"

echo "==> instalando binário em ${INSTALL_DIR}/${SERVICE_NAME}"
install -o root -g root -m 0755 "${BINARY_SRC}" "${INSTALL_DIR}/${SERVICE_NAME}"

echo "==> instalando configuração em ${CONFIG_DIR}/config.json"
if [[ -f "${CONFIG_DIR}/config.json" ]]; then
  echo "    configuração existente preservada (não sobrescrita)"
else
  # O caminho do banco é fixado no diretório de dados para não depender do
  # diretório de trabalho do serviço.
  sed "s|\"database_path\": \"ravo.db\"|\"database_path\": \"${DATA_DIR}/ravo.db\"|" \
    "${CONFIG_SRC}" > "${CONFIG_DIR}/config.json"
fi
chown root:"${SERVICE_USER}" "${CONFIG_DIR}/config.json"
chmod 0640 "${CONFIG_DIR}/config.json"

echo "==> ajustando permissões do diretório de dados"
chown -R "${SERVICE_USER}:${SERVICE_USER}" "${DATA_DIR}"
chmod 0750 "${DATA_DIR}"

echo "==> instalando a unit systemd"
install -o root -g root -m 0644 "${UNIT_SRC}" "/etc/systemd/system/${SERVICE_NAME}.service"

echo "==> copiando a documentação"
if [[ -f "${SCRIPT_DIR}/../README.md" ]]; then
  install -o root -g root -m 0644 "${SCRIPT_DIR}/../README.md" "${INSTALL_DIR}/README.md"
fi

echo "==> recarregando o systemd e iniciando o serviço"
systemctl daemon-reload
systemctl enable "${SERVICE_NAME}.service" >/dev/null
systemctl restart "${SERVICE_NAME}.service"

sleep 2
if ! systemctl is-active --quiet "${SERVICE_NAME}.service"; then
  echo
  echo "o serviço não ficou ativo; últimas mensagens do log:" >&2
  journalctl -u "${SERVICE_NAME}.service" -n 30 --no-pager >&2
  exit 1
fi

INSTALLED_VERSION="$("${INSTALL_DIR}/${SERVICE_NAME}" -version 2>/dev/null || echo 'desconhecida')"

IP_LOCAL="$(hostname -I 2>/dev/null | awk '{print $1}')"
PORT="$(sed -n 's/.*"listen_addr"[[:space:]]*:[[:space:]]*"\(:[0-9]*\)".*/\1/p' "${CONFIG_DIR}/config.json")"
PORT="${PORT:-:8080}"

# A senha inicial é gerada na primeira execução e aparece uma única vez no log.
# Se o usuário administrativo já existia, nada é gerado e o campo fica vazio.
ADMIN_PASS="$(journalctl -u "${SERVICE_NAME}.service" --since "5 min ago" --no-pager 2>/dev/null \
  | sed -n 's/.*senha=\([^ "]*\).*/\1/p' | tail -n1)"

cat <<EOF

Instalação concluída.

  Dashboard : http://${IP_LOCAL:-<ip-do-servidor>}${PORT}/
  Admin     : http://${IP_LOCAL:-<ip-do-servidor>}${PORT}/admin/
  Dados     : ${DATA_DIR}
  Config    : ${CONFIG_DIR}/config.json
  Versão    : ${INSTALLED_VERSION}

  Login     : admin
  Senha     : ${ADMIN_PASS:-<já definida em instalação anterior>}
EOF

if [[ -z "${ADMIN_PASS}" ]]; then
  echo
  echo "Se esta é a primeira instalação, a senha foi gerada no log:"
  echo
  echo "  journalctl -u ${SERVICE_NAME}.service | grep -i 'usuário administrativo'"
fi

cat <<EOF

Altere a senha no painel administrativo assim que entrar.
EOF
