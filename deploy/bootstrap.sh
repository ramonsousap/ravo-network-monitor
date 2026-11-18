#!/usr/bin/env bash
#
# Instalador automático do RAVO NETWORK MONITOR para Ubuntu Server.
#
# Uso (uma linha, em máquina limpa com acesso à internet):
#
#   curl -fsSL https://raw.githubusercontent.com/__GITHUB_OWNER__/ravo-network-monitor/main/deploy/bootstrap.sh | sudo bash
#
# O script baixa o projeto do GitHub, executa a instalação (deploy/install.sh)
# e, no final, imprime os endereços de acesso e os dados de login padrão.

set -euo pipefail

REPO_OWNER="ramonsousap"
REPO_NAME="ravo-network-monitor"
BRANCH="main"
TARBALL_URL="https://codeload.github.com/${REPO_OWNER}/${REPO_NAME}/tar.gz/refs/heads/${BRANCH}"

die() {
  echo "erro: $*" >&2
  exit 1
}

[[ "${EUID}" -eq 0 ]] || die "execute como root (use: ... | sudo bash)"
command -v curl >/dev/null 2>&1 || die "curl não encontrado; instale com: apt-get install -y curl"
command -v tar >/dev/null 2>&1 || die "tar não encontrado"

WORKDIR="$(mktemp -d)"
trap 'rm -rf "${WORKDIR}"' EXIT

echo "==> baixando o RAVO NETWORK MONITOR (branch ${BRANCH})"
curl -fsSL "${TARBALL_URL}" | tar -xz -C "${WORKDIR}"

SRC_DIR="$(find "${WORKDIR}" -maxdepth 1 -mindepth 1 -type d -name "${REPO_NAME}-*" | head -n1)"
[[ -n "${SRC_DIR}" ]] || die "não foi possível localizar os arquivos baixados"

echo "==> executando a instalação"
bash "${SRC_DIR}/deploy/install.sh"
