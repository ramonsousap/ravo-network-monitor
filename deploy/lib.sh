#!/usr/bin/env bash
#
# Funções compartilhadas pelos scripts de instalação e de atualização do
# RAVO NETWORK MONITOR.
#
# Este arquivo não é executado diretamente; ele é carregado com:
#
#   source "${SCRIPT_DIR}/lib.sh"
#
# O binário é sempre obtido de uma versão publicada nas Releases, junto do
# SHA256 correspondente. O repositório não versiona executáveis, justamente
# para que o binário instalado corresponda ao código-fonte da versão.

RAVO_REPO_OWNER="ramonsousap"
RAVO_REPO_NAME="ravo-network-monitor"
RAVO_ASSET="ravo-monitor-linux-amd64"

ravo_die() {
  echo "erro: $*" >&2
  exit 1
}

# ravo_curl executa o curl e, quando RAVO_TOKEN está definido, acrescenta o
# token — o que permite usar um espelho privado do projeto.
ravo_curl() {
  if [[ -n "${RAVO_TOKEN:-}" ]]; then
    curl -fsSL -H "Authorization: Bearer ${RAVO_TOKEN}" "$@"
  else
    curl -fsSL "$@"
  fi
}

# ravo_resolve_version [versão]
#
# Devolve a tag a ser instalada: a informada no argumento ou, quando vazia, a
# versão mais recente publicada. Uma versão explícita nunca é substituída
# silenciosamente por outra.
ravo_resolve_version() {
  local pedida="${1:-}"
  if [[ -n "${pedida}" ]]; then
    printf '%s' "${pedida}"
    return 0
  fi

  local api tag
  api="https://api.github.com/repos/${RAVO_REPO_OWNER}/${RAVO_REPO_NAME}/releases/latest"
  tag="$(ravo_curl "${api}" |
    sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
  [[ -n "${tag}" ]] ||
    ravo_die "nenhuma versão publicada foi encontrada; informe a versão desejada (RAVO_VERSION=v1.0.0)"
  printf '%s' "${tag}"
}

# ravo_download_binary <versão> <destino>
#
# Baixa o binário da versão informada e só o entrega ao destino depois de
# conferir o SHA256 publicado na release. Um arquivo corrompido ou trocado é
# recusado antes de qualquer instalação.
ravo_download_binary() {
  local versao="$1" destino="$2"
  local base="https://github.com/${RAVO_REPO_OWNER}/${RAVO_REPO_NAME}/releases/download/${versao}"
  local dir
  dir="$(mktemp -d)"

  if ! ravo_curl -o "${dir}/${RAVO_ASSET}" "${base}/${RAVO_ASSET}"; then
    rm -rf "${dir}"
    ravo_die "não foi possível baixar o binário da versão ${versao}"
  fi
  if ! ravo_curl -o "${dir}/${RAVO_ASSET}.sha256" "${base}/${RAVO_ASSET}.sha256"; then
    rm -rf "${dir}"
    ravo_die "não foi possível baixar o SHA256 da versão ${versao}"
  fi

  if ! command -v sha256sum >/dev/null 2>&1; then
    rm -rf "${dir}"
    ravo_die "sha256sum não encontrado; instale o pacote coreutils"
  fi
  if ! (cd "${dir}" && sha256sum -c "${RAVO_ASSET}.sha256" >/dev/null); then
    rm -rf "${dir}"
    ravo_die "o SHA256 do binário da versão ${versao} não confere; download recusado"
  fi

  install -m 0755 "${dir}/${RAVO_ASSET}" "${destino}"
  rm -rf "${dir}"
}
