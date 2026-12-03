#!/usr/bin/env bash
#
# Instalador do RAVO NETWORK MONITOR para Ubuntu Server (Linux AMD64).
#
# Uso interativo (padrão):
#   sudo ./install.sh [caminho-do-binário-linux-amd64]
#
# Uso automatizado (sem perguntas):
#   sudo RAVO_PORT=9090 RAVO_VERSION=v1.1.0 RAVO_NONINTERACTIVE=1 ./install.sh
#
# Sem um binário informado, o executável é baixado da Release da versão (a
# mais recente ou a indicada em RAVO_VERSION) e conferido pelo SHA256.
#
# O script é idempotente: em uma instalação existente ele preserva banco,
# usuários, senhas e configurações, e só troca o binário e a unit.

set -euo pipefail

SERVICE_USER="ravo"
SERVICE_NAME="ravo-monitor"
INSTALL_DIR="/opt/${SERVICE_NAME}"
CONFIG_DIR="/etc/${SERVICE_NAME}"
DATA_DIR="/var/lib/${SERVICE_NAME}"
CONFIG_FILE="${CONFIG_DIR}/config.json"
DB_FILE="${DATA_DIR}/ravo.db"
CREDENTIALS_FILE="/root/ravo-monitor-credentials.txt"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BINARY_SRC="${1:-${SCRIPT_DIR}/${SERVICE_NAME}-linux-amd64}"
UNIT_SRC="${SCRIPT_DIR}/${SERVICE_NAME}.service"
CONFIG_SRC="${SCRIPT_DIR}/config.example.json"

# shellcheck source=deploy/lib.sh
source "${SCRIPT_DIR}/lib.sh"

TMP_DIR=""
cleanup() {
  [[ -n "${TMP_DIR}" ]] && rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

# ravo_as_user <usuário> <comando...> — executa como o usuário de serviço.
ravo_as_user() {
  local usuario="$1"
  shift
  if command -v runuser >/dev/null 2>&1; then
    runuser -u "${usuario}" -- "$@"
  else
    su -s /bin/sh -c "$(printf '%q ' "$@")" "${usuario}"
  fi
}

[[ "${EUID}" -eq 0 ]] || ravo_die "execute como root (sudo ./install.sh)"
command -v systemctl >/dev/null 2>&1 || ravo_die "systemd não encontrado neste sistema"
[[ -f "${UNIT_SRC}" ]] || ravo_die "arquivo systemd não encontrado: ${UNIT_SRC}"
[[ -f "${CONFIG_SRC}" ]] || ravo_die "configuração de exemplo não encontrada: ${CONFIG_SRC}"

# ---------------------------------------------------------------------------
# 1. Detecção e verificação do servidor
# ---------------------------------------------------------------------------

printf '\n'
ravo_rule
printf '          RAVO NETWORK MONITOR\n'
printf '               INSTALACAO\n'
ravo_rule

ravo_section "VERIFICANDO O SERVIDOR"

DISTRO="$(ravo_detect_distro)"
ARCH="$(ravo_detect_arch)"
MEM_MB="$(ravo_total_memory_mb)"
DISK_MB="$(ravo_free_disk_mb /)"
IP_LOCAL="$(ravo_server_ip)"
HOSTNAME_SRV="$(hostname 2>/dev/null || echo servidor)"

ravo_info "Servidor     : ${HOSTNAME_SRV}"
ravo_info "Distribuição : ${DISTRO:-desconhecida}"
ravo_info "Arquitetura  : ${ARCH}"
ravo_info "Memória      : ${MEM_MB} MB"
ravo_info "Disco livre  : ${DISK_MB:-?} MB em /"
ravo_info "Endereço IP  : ${IP_LOCAL:-<não detectado>}"

[[ "${ARCH}" == "amd64" ]] ||
  ravo_die "esta distribuição existe apenas para Linux AMD64 (detectado: ${ARCH})"

if [[ "${MEM_MB}" =~ ^[0-9]+$ ]] && ((MEM_MB > 0 && MEM_MB < 512)); then
  ravo_warn "pouca memória (${MEM_MB} MB); o serviço pode ficar instável"
fi
if [[ "${DISK_MB}" =~ ^[0-9]+$ ]] && ((DISK_MB < 512)); then
  ravo_die "disco insuficiente: ${DISK_MB} MB livres em / (mínimo 512 MB)"
fi

EXISTING=0
if [[ -f "${CONFIG_FILE}" || -f "${DB_FILE}" || -f "${INSTALL_DIR}/${SERVICE_NAME}" ]]; then
  EXISTING=1
  ravo_ok "instalação existente detectada; banco, usuários e configurações serão preservados"
else
  ravo_info "nenhuma instalação anterior encontrada; será uma instalação nova"
fi

# ---------------------------------------------------------------------------
# 2. Configuração interativa da porta HTTP
# ---------------------------------------------------------------------------

CURRENT_PORT=""
if [[ -f "${CONFIG_FILE}" ]]; then
  CURRENT_PORT="$(sed -n 's/.*"listen_addr"[[:space:]]*:[[:space:]]*"[^":]*:\([0-9]*\)".*/\1/p' \
    "${CONFIG_FILE}" | head -n1)"
fi

PORT=""
PORT_CHANGED=0
if [[ -n "${RAVO_PORT:-}" ]]; then
  # A porta informada (interativa ou automatizada) nunca é aceita sem
  # validação: os mesmos critérios valem para os dois modos.
  if ! MOTIVO="$(ravo_validate_port "${RAVO_PORT}")"; then
    ravo_die "porta inválida em RAVO_PORT: ${MOTIVO}"
  fi
  PORT="${RAVO_PORT}"
  [[ "${PORT}" != "${CURRENT_PORT}" ]] && PORT_CHANGED=1
elif [[ "${EXISTING}" -eq 1 && -n "${CURRENT_PORT}" ]]; then
  PORT="${CURRENT_PORT}"
fi

if [[ -z "${PORT}" ]]; then
  ravo_section "CONFIGURACAO DA PORTA HTTP"
  printf '\n'
  ravo_info "Qual porta HTTP deseja utilizar?"
  printf '\n'
  ravo_info "Porta padrão: ${RAVO_DEFAULT_PORT}"
  printf '\n'
  ravo_info "Digite a porta desejada ou pressione ENTER para usar a porta padrão."
  printf '\n'

  if ravo_interactive; then
    while true; do
      RESPOSTA="$(ravo_read_tty "Porta [${RAVO_DEFAULT_PORT}]: ")"
      RESPOSTA="${RESPOSTA:-${RAVO_DEFAULT_PORT}}"
      if MOTIVO="$(ravo_validate_port "${RESPOSTA}")"; then
        PORT="${RESPOSTA}"
        break
      fi
      ravo_err "${MOTIVO}"
    done
  else
    PORT="${RAVO_DEFAULT_PORT}"
  fi
else
  ravo_section "PORTA HTTP"
  if [[ "${EXISTING}" -eq 1 && "${PORT_CHANGED}" -eq 0 ]]; then
    ravo_info "mantendo a porta já configurada: ${PORT}"
  fi
fi

# Verificação real de disponibilidade, com nova pergunta em caso de conflito.
while true; do
  if ravo_check_port_available "${PORT}"; then
    ravo_ok "Porta ${PORT} disponível."
    break
  fi

  ravo_err "A PORTA ${PORT} JÁ ESTÁ EM USO!"
  OWNER="$(ravo_port_owner "${PORT}")"
  if [[ -n "${OWNER}" ]]; then
    ravo_info "Processo identificado:"
    printf '%s\n' "${OWNER}" | sed 's/^/    /'
  fi
  ravo_info "A porta escolhida não pode ser utilizada."

  if ravo_interactive; then
    RESPOSTA="$(ravo_read_tty "Informe outra porta [${RAVO_DEFAULT_PORT}]: ")"
    RESPOSTA="${RESPOSTA:-${RAVO_DEFAULT_PORT}}"
    if MOTIVO="$(ravo_validate_port "${RESPOSTA}")"; then
      PORT="${RESPOSTA}"
    else
      ravo_err "${MOTIVO}"
    fi
  else
    ravo_die "a porta ${PORT} está em uso e o modo não interativo não pode escolher outra"
  fi
done

ravo_section "RESUMO DA CONFIGURACAO"
ravo_info "Servidor   : ${HOSTNAME_SRV}"
ravo_info "Porta HTTP : ${PORT}"
ravo_info "Dashboard  : http://${IP_LOCAL:-<ip-do-servidor>}:${PORT}/"
ravo_info "Admin      : http://${IP_LOCAL:-<ip-do-servidor>}:${PORT}/admin/"
printf '\n'

if ! ravo_confirm "Deseja continuar com esta configuração? [S/n]:"; then
  ravo_die "instalação cancelada pelo operador"
fi

# ---------------------------------------------------------------------------
# 3. Binário (Release verificada por SHA256)
# ---------------------------------------------------------------------------

ravo_section "OBTENDO O BINARIO"

if [[ -f "${BINARY_SRC}" ]]; then
  ravo_ok "usando o binário local ${BINARY_SRC}"
else
  VERSION="$(ravo_resolve_version "${RAVO_VERSION:-}")"
  TMP_DIR="$(mktemp -d)"
  BINARY_SRC="${TMP_DIR}/${SERVICE_NAME}-linux-amd64"
  ravo_info "baixando a versão ${VERSION} e conferindo o SHA256"
  ravo_download_binary "${VERSION}" "${BINARY_SRC}"
  ravo_ok "binário da versão ${VERSION} verificado"
fi

# ---------------------------------------------------------------------------
# 4. Instalação e configuração
# ---------------------------------------------------------------------------

ravo_section "INSTALANDO COMPONENTES"

if id -u "${SERVICE_USER}" >/dev/null 2>&1; then
  ravo_ok "usuário de serviço ${SERVICE_USER} já existe"
else
  useradd \
    --system \
    --no-create-home \
    --home-dir "${DATA_DIR}" \
    --shell /usr/sbin/nologin \
    --comment "RAVO NETWORK MONITOR" \
    "${SERVICE_USER}"
  ravo_ok "usuário de serviço ${SERVICE_USER} criado"
fi

mkdir -p "${INSTALL_DIR}" "${CONFIG_DIR}" "${DATA_DIR}"

install -o root -g root -m 0755 "${BINARY_SRC}" "${INSTALL_DIR}/${SERVICE_NAME}"
ravo_ok "binário instalado em ${INSTALL_DIR}/${SERVICE_NAME}"

if [[ -f "${CONFIG_FILE}" ]]; then
  if [[ "${PORT_CHANGED}" -eq 1 ]]; then
    cp -a "${CONFIG_FILE}" "${CONFIG_FILE}.bak"
    sed -i "s|\"listen_addr\"[[:space:]]*:[[:space:]]*\"[^\"]*\"|\"listen_addr\": \":${PORT}\"|" \
      "${CONFIG_FILE}"
    ravo_ok "porta atualizada para ${PORT} (cópia anterior em config.json.bak)"
  else
    ravo_ok "configuração existente preservada"
  fi
else
  sed -e "s|\"listen_addr\"[[:space:]]*:[[:space:]]*\"[^\"]*\"|\"listen_addr\": \":${PORT}\"|" \
    -e "s|\"database_path\": \"ravo.db\"|\"database_path\": \"${DATA_DIR}/ravo.db\"|" \
    "${CONFIG_SRC}" > "${CONFIG_FILE}"
  ravo_ok "configuração criada em ${CONFIG_FILE}"
fi
chown root:"${SERVICE_USER}" "${CONFIG_FILE}"
chmod 0640 "${CONFIG_FILE}"

chown -R "${SERVICE_USER}:${SERVICE_USER}" "${DATA_DIR}"
chmod 0750 "${DATA_DIR}"

install -o root -g root -m 0644 "${UNIT_SRC}" "/etc/systemd/system/${SERVICE_NAME}.service"
ravo_ok "unit systemd instalada"

if [[ -f "${SCRIPT_DIR}/../README.md" ]]; then
  install -o root -g root -m 0644 "${SCRIPT_DIR}/../README.md" "${INSTALL_DIR}/README.md"
fi

# ---------------------------------------------------------------------------
# 5. Banco de dados e credenciais administrativas
# ---------------------------------------------------------------------------

ravo_section "PREPARANDO O BANCO E AS CREDENCIAIS"

INIT_CREDS="${DATA_DIR}/.init-credentials"
rm -f "${INIT_CREDS}"

if ravo_as_user "${SERVICE_USER}" \
  "${INSTALL_DIR}/${SERVICE_NAME}" -init \
  -config "${CONFIG_FILE}" -credentials-file "${INIT_CREDS}"; then
  ravo_ok "banco de dados pronto"
else
  ravo_die "falha ao preparar o banco de dados"
fi

ADMIN_USER="admin"
ADMIN_PASS=""
NEW_CREDENTIALS=0
if [[ -f "${INIT_CREDS}" ]]; then
  ADMIN_USER="$(sed -n 's/^usuario=//p' "${INIT_CREDS}" | head -n1)"
  ADMIN_PASS="$(sed -n 's/^senha=//p' "${INIT_CREDS}" | head -n1)"
  rm -f "${INIT_CREDS}"
  [[ -n "${ADMIN_PASS}" ]] && NEW_CREDENTIALS=1
fi
ADMIN_USER="${ADMIN_USER:-admin}"

if [[ "${NEW_CREDENTIALS}" -eq 1 ]]; then
  cat >"${CREDENTIALS_FILE}" <<EOF
RAVO NETWORK MONITOR — credenciais de acesso
Gerado em: $(date '+%Y-%m-%d %H:%M:%S')

Usuário : ${ADMIN_USER}
Senha   : ${ADMIN_PASS}

Dashboard     : http://${IP_LOCAL:-<ip-do-servidor>}:${PORT}/
Administração : http://${IP_LOCAL:-<ip-do-servidor>}:${PORT}/admin/

Altere a senha no primeiro acesso.
EOF
  chown root:root "${CREDENTIALS_FILE}"
  chmod 600 "${CREDENTIALS_FILE}"
  ravo_ok "usuário ${ADMIN_USER} criado; credenciais em ${CREDENTIALS_FILE}"
else
  ravo_ok "usuário administrativo já existia; nenhuma senha foi alterada"
fi

# ---------------------------------------------------------------------------
# 6. Início do serviço (com revalidação da porta)
# ---------------------------------------------------------------------------

ravo_section "INICIANDO O SERVICO"

if ravo_port_in_use "${PORT}"; then
  ravo_err "a porta ${PORT} passou a estar em uso antes de o serviço iniciar"
  ravo_port_owner "${PORT}" | sed 's/^/    /'
  ravo_die "instalação interrompida; nenhum processo existente foi encerrado"
fi

systemctl daemon-reload
systemctl enable "${SERVICE_NAME}.service" >/dev/null
systemctl restart "${SERVICE_NAME}.service"

# Aguarda o serviço ficar pronto antes de testar.
PRONTO=0
for _ in $(seq 1 30); do
  if systemctl is-active --quiet "${SERVICE_NAME}.service" &&
    ravo_http_ok "http://127.0.0.1:${PORT}/"; then
    PRONTO=1
    break
  fi
  sleep 1
done

# ---------------------------------------------------------------------------
# 7. Testes automáticos após a instalação
# ---------------------------------------------------------------------------

ravo_section "TESTES DA INSTALACAO"

FAIL=0
INSTALLED_VERSION="$("${INSTALL_DIR}/${SERVICE_NAME}" -version 2>/dev/null || echo 'desconhecida')"

if [[ -x "${INSTALL_DIR}/${SERVICE_NAME}" ]]; then
  ravo_ok "Binário instalado"
else
  ravo_err "Binário instalado"
  FAIL=1
fi

if "${INSTALL_DIR}/${SERVICE_NAME}" -check-config -config "${CONFIG_FILE}" >/dev/null 2>&1; then
  ravo_ok "Configuração carregada"
else
  ravo_err "Configuração carregada"
  FAIL=1
fi

if [[ -s "${DB_FILE}" ]]; then
  ravo_ok "Banco de dados acessível"
else
  ravo_err "Banco de dados acessível"
  FAIL=1
fi

if systemctl is-active --quiet "${SERVICE_NAME}.service"; then
  ravo_ok "Serviço ativo"
else
  ravo_err "Serviço ativo"
  FAIL=1
fi

if pgrep -f "${INSTALL_DIR}/${SERVICE_NAME}" >/dev/null 2>&1; then
  ravo_ok "Processo em execução"
else
  ravo_err "Processo em execução"
  FAIL=1
fi

if ravo_port_in_use "${PORT}"; then
  ravo_ok "Porta HTTP ${PORT} escutando"
else
  ravo_err "Porta HTTP ${PORT} escutando"
  FAIL=1
fi

if ravo_http_ok "http://127.0.0.1:${PORT}/"; then
  ravo_ok "Resposta HTTP recebida"
else
  ravo_err "Resposta HTTP recebida"
  FAIL=1
fi

LOG_SERVICO="$(journalctl -u "${SERVICE_NAME}.service" --since "5 min ago" --no-pager 2>/dev/null || true)"
if grep -q "coletor iniciado" <<<"${LOG_SERVICO}"; then
  ravo_ok "Coletor de monitoramento iniciado"
else
  ravo_err "Coletor de monitoramento iniciado"
  FAIL=1
fi

if grep -q "monitor de serviços iniciado" <<<"${LOG_SERVICO}"; then
  ravo_ok "Monitor de serviços iniciado"
else
  ravo_err "Monitor de serviços iniciado"
  FAIL=1
fi

# ---------------------------------------------------------------------------
# 8. Firewall e acesso externo
# ---------------------------------------------------------------------------

ravo_section "FIREWALL E ACESSO EXTERNO"

FIREWALL="$(ravo_detect_firewall)"
if [[ -n "${FIREWALL}" ]]; then
  ravo_warn "firewall ativo detectado: ${FIREWALL}"
  ravo_info "o instalador não altera regras de firewall."
  ravo_info "para acesso externo, libere a porta ${PORT}/tcp:"
  if [[ "${FIREWALL}" == *ufw* ]]; then
    ravo_info "    sudo ufw allow ${PORT}/tcp"
  fi
  if [[ "${FIREWALL}" == *firewalld* ]]; then
    ravo_info "    sudo firewall-cmd --permanent --add-port=${PORT}/tcp && sudo firewall-cmd --reload"
  fi
  if [[ "${PRONTO}" -eq 1 ]]; then
    ravo_info "o serviço responde localmente; se não responder pela rede, verifique o firewall."
  fi
else
  ravo_info "nenhum firewall ativo detectado"
  ravo_info "a porta ${PORT}/tcp está livre para uso local; verifique regras de rede para acesso externo."
fi

# ---------------------------------------------------------------------------
# 9. Relatório final
# ---------------------------------------------------------------------------

if [[ "${FAIL}" -ne 0 ]]; then
  printf '\n'
  ravo_rule
  printf '          RAVO NETWORK MONITOR\n'
  printf '           FALHA NA INSTALACAO\n'
  ravo_rule
  ravo_err "uma ou mais verificações críticas falharam"
  printf '\n'
  ravo_info "últimas mensagens do serviço:"
  journalctl -u "${SERVICE_NAME}.service" -n 40 --no-pager >&2 || true
  printf '\n'
  ravo_info "diagnostique com:"
  ravo_info "    ${INSTALL_DIR}/${SERVICE_NAME} -check-config -config ${CONFIG_FILE}"
  ravo_info "    journalctl -u ${SERVICE_NAME}.service -e"
  if [[ "${NEW_CREDENTIALS}" -eq 1 ]]; then
    ravo_info "as credenciais geradas estão em ${CREDENTIALS_FILE}"
  fi
  ravo_info "os dados e a configuração existentes foram preservados"
  exit 1
fi

STATUS_SERVICO="$(systemctl is-active "${SERVICE_NAME}.service" 2>/dev/null || echo desconhecido)"

printf '\n'
ravo_rule
printf '          RAVO NETWORK MONITOR\n'
printf '           INSTALACAO FINALIZADA\n'
ravo_rule
printf '\n'
printf 'STATUS GERAL: OPERACIONAL\n\n'
printf 'VERSAO:\n%s\n\n' "${INSTALLED_VERSION}"
printf 'SERVIDOR:\n%s\n\n' "${HOSTNAME_SRV}"
printf 'PORTA HTTP:\n%s\n\n' "${PORT}"
printf 'DASHBOARD:\nhttp://%s:%s/\n\n' "${IP_LOCAL:-<ip-do-servidor>}" "${PORT}"
printf 'ADMINISTRACAO:\nhttp://%s:%s/admin/\n\n' "${IP_LOCAL:-<ip-do-servidor>}" "${PORT}"
printf 'USUARIO:\n%s\n\n' "${ADMIN_USER}"
if [[ "${NEW_CREDENTIALS}" -eq 1 ]]; then
  printf 'SENHA:\n%s\n\n' "${ADMIN_PASS}"
else
  printf 'SENHA:\n(já definida em instalação anterior)\n\n'
fi
printf 'BANCO DE DADOS:\n%s\n\n' "${DB_FILE}"
printf 'SERVICO SYSTEMD:\n%s\n\n' "${SERVICE_NAME}"
printf 'STATUS:\n%s\n\n' "${STATUS_SERVICO}"

if [[ "${NEW_CREDENTIALS}" -eq 1 ]]; then
  printf 'CREDENCIAIS SALVAS EM:\n%s\n\n' "${CREDENTIALS_FILE}"
fi

ravo_rule
printf '       RAVO NETWORK MONITOR PRONTO!\n'
ravo_rule
printf '\n'
printf 'IMPORTANTE: altere a senha no primeiro acesso.\n'
