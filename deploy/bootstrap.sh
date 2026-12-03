#!/usr/bin/env bash
#
# Instalador automático do RAVO NETWORK MONITOR para Ubuntu Server.
#
# Uso (uma linha, em máquina limpa com acesso à internet):
#
#   curl -fsSL https://raw.githubusercontent.com/ramonsousap/ravo-network-monitor/main/deploy/bootstrap.sh | sudo bash
#
# Para instalar uma versão específica, em vez da mais recente:
#
#   curl -fsSL https://raw.githubusercontent.com/ramonsousap/ravo-network-monitor/main/deploy/bootstrap.sh | sudo RAVO_VERSION=v1.1.0 bash
#
# Instalação automatizada, sem perguntas (mesmas validações de segurança):
#
#   RAVO_PORT=9090 RAVO_VERSION=v1.1.0 RAVO_NONINTERACTIVE=1 bash bootstrap.sh
#
# Variáveis reconhecidas (repassadas ao install.sh):
#
#   RAVO_VERSION        tag a instalar; vazio usa a versão estável mais recente
#   RAVO_PORT           porta HTTP; vazio pergunta (ou preserva a existente)
#   RAVO_NONINTERACTIVE 1 desativa todas as perguntas
#
# O script descobre a versão publicada, baixa os arquivos dessa mesma tag
# (scripts, unit systemd e configuração de exemplo) e executa a instalação.
# O executável vem da release da versão, com o SHA256 conferido pelo
# install.sh — nunca de um arquivo versionado no repositório.

set -euo pipefail

REPO_OWNER="ramonsousap"
REPO_NAME="ravo-network-monitor"

die() {
  echo "erro: $*" >&2
  exit 1
}

[[ "${EUID}" -eq 0 ]] || die "execute como root (use: ... | sudo bash)"
command -v curl >/dev/null 2>&1 || die "curl não encontrado; instale com: apt-get install -y curl"
command -v tar >/dev/null 2>&1 || die "tar não encontrado"

VERSION="${RAVO_VERSION:-}"
if [[ -z "${VERSION}" ]]; then
  echo "==> consultando a versão mais recente publicada"
  VERSION="$(curl -fsSL "https://api.github.com/repos/${REPO_OWNER}/${REPO_NAME}/releases/latest" |
    sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
  [[ -n "${VERSION}" ]] || die "nenhuma versão publicada foi encontrada; informe RAVO_VERSION=vX.Y.Z"
fi

TARBALL_URL="https://codeload.github.com/${REPO_OWNER}/${REPO_NAME}/tar.gz/refs/tags/${VERSION}"

WORKDIR="$(mktemp -d)"
trap 'rm -rf "${WORKDIR}"' EXIT

echo "==> baixando os arquivos da versão ${VERSION}"
curl -fsSL "${TARBALL_URL}" | tar -xz -C "${WORKDIR}" ||
  die "não foi possível baixar a versão ${VERSION}"

SRC_DIR="$(find "${WORKDIR}" -maxdepth 1 -mindepth 1 -type d -name "${REPO_NAME}-*" | head -n1)"
[[ -n "${SRC_DIR}" ]] || die "não foi possível localizar os arquivos baixados"

echo "==> executando a instalação da versão ${VERSION}"
RAVO_VERSION="${VERSION}" \
RAVO_PORT="${RAVO_PORT:-}" \
RAVO_NONINTERACTIVE="${RAVO_NONINTERACTIVE:-0}" \
  bash "${SRC_DIR}/deploy/install.sh"
