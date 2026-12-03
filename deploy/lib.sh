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

# Porta HTTP padrão sugerida pelo instalador.
RAVO_DEFAULT_PORT="8081"

# ---------------------------------------------------------------------------
# Saída e mensagens
# ---------------------------------------------------------------------------

if [[ -t 1 ]] && [[ -z "${NO_COLOR:-}" ]]; then
  _ravo_c_reset=$'\033[0m'
  _ravo_c_bold=$'\033[1m'
  _ravo_c_red=$'\033[31m'
  _ravo_c_green=$'\033[32m'
  _ravo_c_yellow=$'\033[33m'
  _ravo_c_blue=$'\033[34m'
else
  _ravo_c_reset=""
  _ravo_c_bold=""
  _ravo_c_red=""
  _ravo_c_green=""
  _ravo_c_yellow=""
  _ravo_c_blue=""
fi

ravo_rule() {
  printf '%s\n' "=================================================="
}

# ravo_title <título>
ravo_title() {
  printf '\n%s%s%s\n' "${_ravo_c_bold}${_ravo_c_blue}" "$*" "${_ravo_c_reset}"
}

# ravo_section <título> — cabeçalho de etapa.
ravo_section() {
  printf '\n%s%s%s\n' "${_ravo_c_bold}${_ravo_c_blue}" "$*" "${_ravo_c_reset}"
  ravo_rule
}

ravo_info() { printf '  %s\n' "$*"; }
ravo_ok() { printf '  %s[OK]%s %s\n' "${_ravo_c_green}" "${_ravo_c_reset}" "$*"; }
ravo_warn() { printf '  %s[AVISO]%s %s\n' "${_ravo_c_yellow}" "${_ravo_c_reset}" "$*" >&2; }
ravo_err() { printf '  %s[ERRO]%s %s\n' "${_ravo_c_red}" "${_ravo_c_reset}" "$*" >&2; }

ravo_die() {
  ravo_err "$*"
  exit 1
}

# ---------------------------------------------------------------------------
# Entrada do usuário
# ---------------------------------------------------------------------------

# ravo_read_tty <prompt> — lê uma linha do terminal de controle.
#
# O instalador de uma linha é executado por "curl ... | sudo bash", então a
# entrada padrão é o próprio script; por isso a leitura é feita em /dev/tty.
ravo_read_tty() {
  local prompt="$1" resposta=""
  if [[ -r /dev/tty ]]; then
    read -r -p "${prompt}" resposta < /dev/tty || resposta=""
  else
    read -r -p "${prompt}" resposta || resposta=""
  fi
  printf '%s' "${resposta}"
}

# ravo_confirm <pergunta> [padrão] — devolve sucesso quando a resposta é sim.
ravo_confirm() {
  local prompt="$1" padrao="${2:-S}" resposta
  if [[ "${RAVO_NONINTERACTIVE:-0}" == "1" ]]; then
    return 0
  fi
  resposta="$(ravo_read_tty "${prompt} ")"
  resposta="${resposta:-${padrao}}"
  [[ "${resposta}" =~ ^[SsYy] ]]
}

# ravo_interactive — informa se é possível perguntar ao operador.
ravo_interactive() {
  [[ "${RAVO_NONINTERACTIVE:-0}" != "1" ]] && [[ -r /dev/tty ]]
}

# ---------------------------------------------------------------------------
# Geração de segredos
# ---------------------------------------------------------------------------

# ravo_generate_password — senha aleatória forte, sem caracteres problemáticos.
ravo_generate_password() {
  local senha="" bytes
  bytes="$(LC_ALL=C tr -dc 'A-Za-z0-9' < /dev/urandom 2>/dev/null | head -c 20 || true)"
  senha="${bytes}"
  if [[ "${#senha}" -lt 20 ]]; then
    if command -v openssl >/dev/null 2>&1; then
      senha="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 20)"
    fi
  fi
  printf '%s' "${senha}"
}

# ---------------------------------------------------------------------------
# Detecção do servidor
# ---------------------------------------------------------------------------

# ravo_detect_distro — devolve "Nome Versão" a partir do /etc/os-release.
ravo_detect_distro() {
  if [[ -r /etc/os-release ]]; then
    # shellcheck disable=SC1091
    . /etc/os-release
    printf '%s %s' "${NAME:-Linux}" "${VERSION_ID:-}"
  else
    printf 'Linux'
  fi
}

# ravo_detect_arch — arquitetura no formato do Go (ex.: amd64).
ravo_detect_arch() {
  local m
  m="$(uname -m)"
  case "${m}" in
  x86_64 | amd64) printf 'amd64' ;;
  aarch64 | arm64) printf 'arm64' ;;
  *) printf '%s' "${m}" ;;
  esac
}

# ravo_total_memory_mb — memória total em MB (0 quando indisponível).
ravo_total_memory_mb() {
  local kb
  kb="$(awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null)"
  if [[ -n "${kb}" ]]; then
    printf '%s' "$((kb / 1024))"
  else
    printf '0'
  fi
}

# ravo_free_disk_mb <caminho> — espaço livre em MB no caminho informado.
ravo_free_disk_mb() {
  df -Pm "$1" 2>/dev/null | awk 'NR==2 {print $4}'
}

# ravo_server_ip — primeiro endereço IPv4 do servidor.
ravo_server_ip() {
  local ip
  ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
  if [[ -z "${ip}" ]]; then
    ip="$(ip -4 route get 1.1.1.1 2>/dev/null |
      sed -n 's/.*src \([0-9.]*\).*/\1/p' | head -n1)"
  fi
  printf '%s' "${ip}"
}

# ravo_detect_firewall — lista os firewalls ativos detectados, separados por espaço.
ravo_detect_firewall() {
  local ativos=""
  if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | head -n1 | grep -qi active; then
    ativos="ufw"
  fi
  if command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    ativos="${ativos:+${ativos} }firewalld"
  fi
  printf '%s' "${ativos}"
}

# ---------------------------------------------------------------------------
# Porta HTTP: validação e verificação real de disponibilidade
# ---------------------------------------------------------------------------

# ravo_validate_port <porta> — devolve 0 quando válida; senão imprime o motivo.
ravo_validate_port() {
  local p="$1"
  if [[ -z "${p}" ]]; then
    printf 'informe uma porta'
    return 1
  fi
  if ! [[ "${p}" =~ ^[0-9]+$ ]]; then
    printf 'use somente números inteiros'
    return 1
  fi
  if ((p < 1 || p > 65535)); then
    printf 'a porta deve estar entre 1 e 65535'
    return 1
  fi
  if ((p < 1024)); then
    printf 'as portas abaixo de 1024 são reservadas ao sistema; escolha entre 1024 e 65535'
    return 1
  fi
  return 0
}

# ravo_port_listeners <porta> — linhas de sockets TCP em LISTEN na porta.
ravo_port_listeners() {
  local p="$1"
  if command -v ss >/dev/null 2>&1; then
    ss -H -ltn 2>/dev/null | awk -v pat=":${p}\$" '$4 ~ pat'
  elif command -v netstat >/dev/null 2>&1; then
    netstat -ltn 2>/dev/null | awk -v pat=":${p}\$" '$4 ~ pat'
  fi
}

# ravo_port_in_use <porta> — devolve 0 quando já existe quem escute na porta.
ravo_port_in_use() {
  [[ -n "$(ravo_port_listeners "$1")" ]]
}

# ravo_port_owner <porta> — descreve o processo que ocupa a porta, se possível.
ravo_port_owner() {
  local p="$1" linha proc pid
  if command -v ss >/dev/null 2>&1; then
    linha="$(ss -H -ltnp 2>/dev/null | awk -v pat=":${p}\$" '$4 ~ pat' | head -n1)"
  fi
  [[ -n "${linha:-}" ]] || return 0
  proc="$(sed -n 's/.*users:((\"\([^\"]*\)\".*/\1/p' <<<"${linha}")"
  pid="$(sed -n 's/.*pid=\([0-9]*\).*/\1/p' <<<"${linha}")"
  printf 'Nome: %s\nPID: %s\n' "${proc:-desconhecido}" "${pid:-desconhecido}"
}

# ravo_bind_test <porta> — tentativa real de bind TCP em IPv4 e IPv6.
#
# Devolve 0 quando o bind foi possível, 1 quando a porta está ocupada e 2
# quando não há um interpretador para executar a prova (o chamador decide).
ravo_bind_test() {
  local p="$1"
  if ! command -v python3 >/dev/null 2>&1; then
    return 2
  fi
  python3 - "${p}" <<'PY' 2>/dev/null
import socket
import sys

port = int(sys.argv[1])
for family, address in ((socket.AF_INET, "0.0.0.0"), (socket.AF_INET6, "::")):
    s = socket.socket(family, socket.SOCK_STREAM)
    try:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        if family == socket.AF_INET6:
            s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 1)
        s.bind((address, port))
    except OSError:
        sys.exit(1)
    finally:
        s.close()
sys.exit(0)
PY
  return $?
}

# ravo_check_port_available <porta> — devolve 0 quando a porta está livre.
ravo_check_port_available() {
  local p="$1" rc=0
  if ravo_port_in_use "${p}"; then
    return 1
  fi
  ravo_bind_test "${p}" || rc=$?
  if [[ "${rc}" -eq 1 ]]; then
    return 1
  fi
  return 0
}

# ---------------------------------------------------------------------------
# Verificação HTTP local
# ---------------------------------------------------------------------------

# ravo_http_ok <url> — devolve 0 quando a URL responde com sucesso.
ravo_http_ok() {
  local url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 5 -o /dev/null "${url}"
    return $?
  fi
  if command -v wget >/dev/null 2>&1; then
    wget -q --timeout=5 -O /dev/null "${url}"
    return $?
  fi
  return 2
}

# ---------------------------------------------------------------------------
# Download verificado da release
# ---------------------------------------------------------------------------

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
    ravo_die "nenhuma versão publicada foi encontrada; informe a versão desejada (RAVO_VERSION=v1.1.0)"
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
