#!/usr/bin/env bash
#
# Substitui o binário do RAVO NETWORK MONITOR e reinicia o serviço.
#
# Uso:
#   sudo ./update.sh                        # instala a versão mais recente publicada
#   sudo RAVO_VERSION=v1.0.0 ./update.sh    # instala uma versão específica
#   sudo ./update.sh /caminho/do/binário    # instala um binário local
#
# Faz uma cópia de segurança do banco antes de trocar a versão, confere se a
# versão nova aceita a configuração em uso e preserva o binário anterior em
# ravo-monitor.previous, para permitir voltar atrás.

set -euo pipefail

SERVICE_NAME="ravo-monitor"
INSTALL_DIR="/opt/${SERVICE_NAME}"
DATA_DIR="/var/lib/${SERVICE_NAME}"
CONFIG_FILE="/etc/${SERVICE_NAME}/config.json"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BINARY_SRC="${1:-}"

die() {
  echo "erro: $*" >&2
  exit 1
}

if [[ "${EUID}" -ne 0 ]]; then
  die "execute como root (sudo ./update.sh)"
fi

[[ -x "${INSTALL_DIR}/${SERVICE_NAME}" ]] ||
  die "serviço não instalado; rode ./install.sh primeiro"

# Um binário local tem precedência; sem ele, a versão publicada é baixada e
# conferida pelo SHA256.
if [[ -z "${BINARY_SRC}" && -f "${SCRIPT_DIR}/${SERVICE_NAME}-linux-amd64" ]]; then
  BINARY_SRC="${SCRIPT_DIR}/${SERVICE_NAME}-linux-amd64"
fi

TMP_DIR=""
cleanup() {
  [[ -n "${TMP_DIR}" ]] && rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

if [[ -z "${BINARY_SRC}" ]]; then
  [[ -f "${SCRIPT_DIR}/lib.sh" ]] || die "lib.sh não encontrado ao lado de update.sh"
  # shellcheck source=deploy/lib.sh
  source "${SCRIPT_DIR}/lib.sh"

  VERSION="$(ravo_resolve_version "${RAVO_VERSION:-}")"
  TMP_DIR="$(mktemp -d)"
  BINARY_SRC="${TMP_DIR}/${SERVICE_NAME}-linux-amd64"

  echo "==> baixando a versão ${VERSION} e conferindo o SHA256"
  ravo_download_binary "${VERSION}" "${BINARY_SRC}"
fi

[[ -f "${BINARY_SRC}" ]] || die "binário não encontrado: ${BINARY_SRC}"

echo "==> copiando segurança do banco"
"${SCRIPT_DIR}/backup.sh"

PREVIOUS="${INSTALL_DIR}/${SERVICE_NAME}.previous"
echo "==> preservando o binário atual em ${PREVIOUS}"
cp -p "${INSTALL_DIR}/${SERVICE_NAME}" "${PREVIOUS}"

echo "==> parando o serviço"
systemctl stop "${SERVICE_NAME}.service"

echo "==> instalando a nova versão"
install -o root -g root -m 0755 "${BINARY_SRC}" "${INSTALL_DIR}/${SERVICE_NAME}"

# A configuração em uso é conferida pelo binário novo antes de subir o
# serviço. Se a versão nova não aceitar o arquivo, o binário anterior volta ao
# lugar e o serviço sobe com ele: nenhum servidor fica fora do ar por causa de
# uma configuração incompatível.
if [[ -f "${CONFIG_FILE}" ]] &&
  ! "${INSTALL_DIR}/${SERVICE_NAME}" -check-config -config "${CONFIG_FILE}"; then
  echo "a nova versão não aceitou a configuração atual; restaurando o binário anterior" >&2
  install -o root -g root -m 0755 "${PREVIOUS}" "${INSTALL_DIR}/${SERVICE_NAME}"
  systemctl start "${SERVICE_NAME}.service"
  die "atualização cancelada; a versão anterior continua instalada"
fi

echo "==> iniciando o serviço"
systemctl start "${SERVICE_NAME}.service"

sleep 2
if ! systemctl is-active --quiet "${SERVICE_NAME}.service"; then
  echo "o serviço não voltou a ficar ativo; últimas mensagens do log:" >&2
  journalctl -u "${SERVICE_NAME}.service" -n 30 --no-pager >&2
  echo "o binário anterior está em ${PREVIOUS}; veja a seção de rollback no README." >&2
  exit 1
fi

echo "atualização concluída: $("${INSTALL_DIR}/${SERVICE_NAME}" -version)"
