# RAVO NETWORK MONITOR

Sistema próprio de monitoramento de rede e qualidade de internet.

Coleta medições ICMP contínuas contra destinos externos, calcula latência,
jitter e perda de pacotes, registra incidentes, verifica serviços web
específicos do cliente (sites, portais, sistemas internos) e identifica a
operadora da conexão. Roda como serviço systemd em um Dell Wyse 3040 com
Ubuntu Server 20.04 LTS, sem containers e sem dependências externas.

- **Dashboard público**: `http://<servidor>:8080/`
- **Área administrativa**: `http://<servidor>:8080/admin/`

---

## 1. Visão geral da interface

### Dashboard

Possui duas visões, escolhidas pela chave **BÁSICO / AVANÇADO** no topo. A
escolha fica guardada no navegador.

| Visão | Conteúdo |
| --- | --- |
| **Básico** (padrão) | Semáforo geral com uma frase explicando a situação, cartões dos serviços monitorados e a operadora da conexão. |
| **Avançado** | Tudo do básico mais latência, jitter, perda, disponibilidade, gráficos históricos, destinos monitorados e histórico de incidentes. |

### Conceitos que não devem ser confundidos

- **Destinos monitorados** — endereços usados como referência para medir a
  qualidade do link (`1.1.1.1`, `8.8.8.8`, `9.9.9.9`). São eles que alimentam
  o cálculo da WAN e a abertura de incidentes.
- **Gateway LAN** — o pfSense (`192.168.90.1`). Serve apenas para saber se o
  servidor conversa com o firewall. **Não** representa a qualidade da internet.
- **Serviços monitorados** — ferramentas e sites que o cliente usa (Google,
  Microsoft 365, G1, portal da SEFAZ, sistemas internos). Respondem "esta
  ferramenta está funcionando agora?". **Não** entram no cálculo da qualidade
  do link nem no quórum de incidentes.
- **Operadora da conexão** — IP público e operadora da rota de saída, obtidos
  por consulta HTTPS externa. Acompanha a troca automática de WAN feita pelo
  firewall. O botão *Atualizar agora* força uma nova consulta, limitada a uma
  vez a cada 30 segundos.

---

## 2. Requisitos

**Servidor (produção)**

- Ubuntu Server 20.04 LTS, x86_64.
- systemd.
- Acesso de rede à internet e ao gateway LAN do pfSense.

**Máquina de desenvolvimento**

- Go 1.26 ou superior.
- Nenhuma dependência de CGO: o banco é `modernc.org/sqlite` (SQLite em Go
  puro), então a compilação cruzada para Linux funciona sem toolchain extra.

---

## 3. Compilação

Gere o binário estático para Linux amd64:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" \
  -o deploy/ravo-monitor-linux-amd64 ./cmd/ravo-monitor
```

No PowerShell (Windows), o equivalente:

```powershell
$env:CGO_ENABLED=0; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-s -w" -o deploy/ravo-monitor-linux-amd64.exe ./cmd/ravo-monitor
```

`-trimpath` remove caminhos locais do binário e `-s -w` descarta a tabela de
símbolos; juntos reduzem bastante o tamanho final.

Valide antes de publicar:

```bash
gofmt -l .
go vet ./...
go test ./...
```

---

## 4. Instalação

### Instalação em uma linha (recomendada)

Em um Ubuntu Server limpo, com acesso à internet, um único comando instala
tudo — binário, usuário, configuração, serviço systemd e inicialização
automática. Ao final ele imprime os endereços de acesso e os dados de login:

```bash
curl -fsSL https://raw.githubusercontent.com/ramonsousap/ravo-network-monitor/main/deploy/bootstrap.sh | sudo bash
```

### Instalação manual (a partir do repositório)

```bash
git clone https://github.com/ramonsousap/ravo-network-monitor.git
cd ravo-network-monitor
sudo ./deploy/install.sh
```

Ou copie a pasta `deploy/` (com o binário Linux dentro) para o servidor e rode:

```bash
sudo ./install.sh
```

O script é idempotente e faz o seguinte:

1. Cria o usuário de sistema `ravo` (sem shell e sem home de login).
2. Cria os diretórios de instalação, configuração e dados.
3. Instala o binário em `/opt/ravo-monitor/`.
4. Cria `/etc/ravo-monitor/config.json` a partir do exemplo, **apenas se
   ainda não existir** — reinstalações não sobrescrevem sua configuração.
5. Instala a unit systemd, habilita a inicialização automática e sobe o serviço.

Se preferir apontar para um binário em outro lugar:

```bash
sudo ./install.sh /caminho/para/ravo-monitor-linux-amd64
```

### Layout instalado

| Caminho | Conteúdo |
| --- | --- |
| `/opt/ravo-monitor/ravo-monitor` | Binário |
| `/opt/ravo-monitor/README.md` | Esta documentação |
| `/etc/ravo-monitor/config.json` | Configuração |
| `/var/lib/ravo-monitor/ravo.db` | Banco SQLite |
| `/etc/systemd/system/ravo-monitor.service` | Unit systemd |

### Primeiro acesso

Na primeira execução o sistema cria o usuário administrativo e **gera uma
senha aleatória**, que aparece uma única vez no log:

```bash
journalctl -u ravo-monitor | grep -i "usuário administrativo"
```

Para definir a senha você mesmo na primeira execução, adicione as opções no
`ExecStart` do arquivo systemd antes de subir o serviço:

```
ExecStart=/opt/ravo-monitor/ravo-monitor -config /etc/ravo-monitor/config.json -admin-user admin -admin-password "SuaSenhaForte"
```

Em qualquer caso, **altere a senha pelo painel administrativo** na primeira
sessão. A senha nunca é armazenada em texto puro: é guardada como hash
PBKDF2-HMAC-SHA256 com salt.

---

## 5. Configuração

O arquivo `/etc/ravo-monitor/config.json` é a semente do sistema. Campos
ausentes assumem os valores padrão. O interpretador **rejeita campos
desconhecidos**, ou seja, um nome escrito errado impede a inicialização — é
proposital, para não dar a falsa impressão de que um parâmetro foi aplicado.

### Valores padrão

Os valores iniciais do projeto correspondem aos exibidos na área administrativa:

| Parâmetro | Valor padrão |
| --- | --- |
| Intervalo entre medições | `3s` |
| Tempo limite por resposta | `2s` |
| Retenção das medições brutas | `1h` |
| Retenção dos incidentes | `720h` (30 dias) |
| Atualização dos indicadores | `3s` |
| Atualização dos gráficos | `15s` |
| Limiares de latência (excelente / bom / instável) | `50 / 100 / 180 ms` |
| Limiares de jitter (excelente / bom / instável) | `10 / 30 / 60 ms` |
| Limiares de perda (excelente / bom / instável) | `2 / 3 / 5 %` |
| Falhas para confirmar destino / quórum externo / sucessos para encerrar | `3 / 2 / 3` |

Esses padrões são usados em novas configurações e para campos ausentes. Uma
configuração de arquivo ou valores já salvos pela área administrativa em uma
instalação existente continuam prevalecendo; atualizar o binário não os
substitui.

### O que exige reinício

Definidos apenas no arquivo JSON:

| Parâmetro | Descrição |
| --- | --- |
| `listen_addr` | Porta de escuta da interface (padrão `:8080`). |
| `database_path` | Caminho do banco SQLite. |
| `live_window` | Janela mantida em memória com resolução total. |
| `write_batch_size`, `write_flush_interval` | Gravação em lote, para poupar o eMMC. |
| `prune_interval` | Frequência da limpeza de dados antigos. |
| `history_max_points` | Limite de pontos devolvidos pela API de histórico. |

Depois de alterar qualquer um deles:

```bash
sudo systemctl restart ravo-monitor
```

### O que é aplicado a quente

Alterados pelo painel administrativo e aplicados **sem reiniciar o serviço**:

- Nome da empresa, nome do portal e fuso horário.
- Intervalo entre medições e tempo limite por resposta.
- Retenção das medições brutas e dos incidentes.
- Limiares de latência, jitter e perda de pacotes.
- Política de incidentes (falhas para confirmar, quórum da WAN, sucessos para encerrar).
- Intervalos de atualização dos indicadores e dos gráficos.
- Destinos monitorados e serviços monitorados.

---

## 6. Operação

### Comandos do dia a dia

```bash
systemctl status ravo-monitor          # situação do serviço
sudo systemctl restart ravo-monitor    # reiniciar
sudo systemctl stop ravo-monitor       # parar
journalctl -u ravo-monitor -f          # acompanhar o log ao vivo
journalctl -u ravo-monitor --since today
```

### Logs e rotação

A aplicação escreve em `stdout`, e o systemd encaminha tudo para o journald.
A rotação e a compressão dos logs são responsabilidade do journald, conforme
os limites em `/etc/systemd/journald.conf` — não há arquivos de log próprios
para rotacionar. Para limitar o espaço usado:

```bash
sudo journalctl --vacuum-size=200M
```

### Backup

```bash
sudo ./deploy/backup.sh
```

O destino padrão é `/var/backups/ravo-monitor/`, e as 14 cópias mais
recentes são mantidas.

Com o pacote `sqlite3` instalado, a cópia é feita **a quente**, sem parar o
serviço. Sem ele, o script para o serviço por alguns instantes para copiar o
banco e os arquivos do modo WAL de forma consistente:

```bash
sudo apt-get install -y sqlite3
```

Para automatizar o backup diário às 3h, crie
`/etc/cron.d/ravo-backup`:

```
0 3 * * * root /opt/ravo-monitor/deploy/backup.sh >/dev/null 2>&1
```

### Atualização

```bash
sudo ./deploy/update.sh                       # usa ./ravo-monitor-linux-amd64 ao lado do script
sudo ./deploy/update.sh /caminho/para/binário
```

O script faz um backup, para o serviço, troca o binário e sobe de novo. Se o
serviço não voltar a ficar ativo, ele mostra as últimas linhas do log e
termina com erro.

### Desinstalação

```bash
sudo systemctl disable --now ravo-monitor
sudo rm /etc/systemd/system/ravo-monitor.service
sudo systemctl daemon-reload
sudo rm -rf /opt/ravo-monitor
# a configuração e o banco são preservados; remova manualmente se não precisar:
# sudo rm -rf /etc/ravo-monitor /var/lib/ravo-monitor
```

---

## 7. Segurança

### Permissão de ICMP sem root

O ping ICMP abre um socket cru (`ip4:icmp`), que no Linux exige a capability
`CAP_NET_RAW`. A unit concede essa permissão por **ambient capabilities**, com
o conjunto de privilégios reduzido a apenas ela:

```ini
AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
```

O serviço roda como o usuário sem privilégios `ravo`, e não como root.

`NoNewPrivileges=yes` **não** é definido na unit: a permissão chega ao processo
pelo conjunto ambiente, e o conjunto de capabilities já está reduzido ao
mínimo necessário.

> Se você trocar `listen_addr` para uma porta abaixo de 1024, será preciso
> acrescentar `CAP_NET_BIND_SERVICE` às duas linhas acima.

### Outras proteções aplicadas

- `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`,
  `PrivateDevices=yes` — sistema de arquivos somente leitura, sem acesso ao
  `/home` e com `/tmp` e `/dev` privativos.
- `ReadWritePaths=/var/lib/ravo-monitor` — o único caminho com escrita é o
  diretório de dados.
- `ProtectKernelTunables`, `ProtectKernelModules`, `ProtectControlGroups`,
  `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`,
  `LockPersonality`, `RemoveIPC`.
- `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX` — apenas as famílias de
  rede necessárias.
- `UMask=0027` — arquivos criados sem acesso para outros usuários.

> Endurecimento opcional, que deve ser testado no servidor antes de adotar em
> produção: `SystemCallFilter=@system-service`, `MemoryDenyWriteExecute=yes` e
> `ProtectClock=yes`. Como o monitoramento precisa funcionar de forma
> ininterrupta, essas diretivas ficaram fora da unit padrão.

### Proteções na aplicação

- Senhas administrativas com PBKDF2-HMAC-SHA256 e salt; nunca em texto puro.
- Sessões com token de 256 bits, cookie `HttpOnly` + `SameSite=Strict` e
  validade de 12 horas.
- Proteção CSRF por sessão em todas as rotas que alteram estado.
- Consultas SQL sempre parametrizadas.
- Cadastro de serviços restrito aos esquemas `http` e `https`, o que evita
  usar o cadastro para alcançar recursos internos do próprio servidor (SSRF).
- Nenhum comando é construído a partir de dados do frontend nem executado por
  shell.
- As configurações administrativas não são expostas pela API pública.

### Exposição de rede

O serviço escuta apenas na rede interna. **Não** publique a porta na internet:
a área administrativa não foi projetada para ficar exposta. Para acesso
remoto, use a VPN do pfSense.

---

## 8. Desempenho

O sistema foi desenhado para o eMMC e a pouca memória do Wyse 3040:

- **Gravação em lote** (`write_batch_size`, `write_flush_interval`): as
  medições de 1 Hz são acumuladas e gravadas em blocos, reduzindo muito o
  número de escritas no armazenamento.
- **Retenção automática**: as medições brutas e os incidentes antigos são
  removidos periodicamente (`prune_interval`), impedindo o crescimento
  indefinido do banco.
- **Janela em memória** (`live_window`): as consultas mais frequentes do
  dashboard não vão ao banco.
- **SQLite com WAL**, uma única conexão aberta e `busy_timeout`, para evitar
  disputa entre coletor e API.
- **Polling leve** no dashboard: os indicadores e os gráficos atualizam em
  intervalos independentes e configuráveis, sem SSE nem websockets.
- **Sem dependências de CDN**: HTML, CSS e JavaScript são embutidos no binário
  e a interface funciona mesmo sem internet.
- **Consulta da operadora a cada 5 minutos**, com cache em memória e limite de
  uma atualização manual a cada 30 segundos — o provedor externo não é
  sobrecarregado.

Para medir o consumo real no servidor:

```bash
systemctl status ravo-monitor        # memória e CPU do serviço
journalctl -u ravo-monitor --since "1 hour ago" | wc -l
du -h /var/lib/ravo-monitor/ravo.db
```

---

## 9. ICMP no Wyse versus dpinger no pfSense

Os dois mecanismos medem coisas diferentes e **não produzem métricas
idênticas**. Não trate um como substituto do outro.

| Aspecto | ICMP do Wyse (este sistema) | dpinger do pfSense |
| --- | --- | --- |
| Origem das medições | Servidor de monitoramento, atrás do firewall | O próprio firewall |
| O que mede | A experiência real de um host da rede interna | Latência e perda da interface WAN |
| Papel do gateway | Um destino separado, só para testar a comunicação com o pfSense | Ponto de saída medido para decidir failover |
| Janela de tempo | Série contínua de 1 Hz, com histórico e gráficos | Média móvel usada para decidir a troca de link |
| Finalidade | Diagnóstico e histórico da qualidade percebida | Detectar queda e acionar o failover |

Na prática: o dpinger decide quando trocar de link; este sistema mostra como a
internet se comportou para quem estava usando. Em uma troca automática de WAN,
as medições do Wyse passam a sair pela nova rota — e a operadora exibida no
painel acompanha essa mudança.

---

## 10. Solução de problemas

**O serviço não sobe**

```bash
journalctl -u ravo-monitor -n 50 --no-pager
```

Causas comuns: JSON com campo desconhecido (o interpretador recusa a
configuração), `listen_addr` já ocupada por outro processo, ou falta de
permissão de escrita no diretório de dados.

**O ping falha, mas os serviços HTTP funcionam**

Sinal de que a `CAP_NET_RAW` não chegou ao processo. Confira:

```bash
systemctl show ravo-monitor -p AmbientCapabilities -p CapabilityBoundingSet
```

As duas propriedades devem conter `CAP_NET_RAW`. Em seguida, verifique se a
unit em uso é a esperada:

```bash
systemctl cat ravo-monitor
```

**A porta não responde**

```bash
ss -lntp | grep 8080
sudo ufw status
```

Lembre-se de que o firewall que intermedeia o acesso é o próprio pfSense:
verifique as regras da interface LAN.

**A operadora aparece como "Não identificada"**

A identificação depende de uma consulta HTTPS a um serviço externo. Se a rede
bloqueia a saída ou o serviço está indisponível, o painel preserva a última
identificação válida e a marca como desatualizada. Use o botão *Atualizar
agora* (uma vez a cada 30 segundos) para tentar de novo.

**A senha administrativa foi perdida**

Não há recuperação: o hash fica no banco. Remova o usuário e deixe o sistema
recriá-lo na próxima inicialização com uma nova senha gerada. Faça um backup
antes.

---

## 11. Estrutura do projeto

```
cmd/ravo-monitor/     ponto de entrada e montagem do serviço
internal/api/             rotas HTTP, dashboard e área administrativa
internal/auth/            usuários, senhas e sessões
internal/config/          configuração, validação e parâmetros editáveis
internal/database/        SQLite, esquema, consultas e retenção
internal/icmp/            sonda ICMP (socket cru)
internal/incidents/       abertura e encerramento de incidentes
internal/metrics/         agregação de latência, jitter e perda
internal/monitor/         coletor contínuo e monitor de serviços
internal/service/         verificação HTTP, HTTPS, ICMP e TCP
internal/status/          classificação de qualidade e estado geral
internal/waninfo/         identificação do IP público e da operadora
web/                      dashboard e admin embutidos no binário
deploy/                   unit systemd, instalação, atualização e backup
```

---

## 12. Desenvolvimento

### Arquitetura

O binário é um único processo com três laços de trabalho e um servidor HTTP:

| Componente | Pacote | Responsabilidade |
| --- | --- | --- |
| Coletor ICMP | `internal/monitor` | Mede os destinos em 1 Hz e grava em lote |
| Monitor de serviços | `internal/monitor` | Verifica os serviços cadastrados (HTTP/HTTPS/ICMP/TCP) |
| Operadora | `internal/waninfo` | Consulta o IP público e a operadora a cada 5 min |
| API HTTP | `internal/api` | Rotas REST, dashboard e área administrativa |

Fluxo de dados: `monitor` → `metrics`/`database` → `status` (classificação de
qualidade) → `api`. Os parâmetros editáveis vivem em `internal/settings`, que
avisa os componentes via `Subscribe` quando o administrador altera algo — por
isso a maior parte da configuração é aplicada sem reiniciar o serviço.

### Como rodar localmente

```bash
go run ./cmd/ravo-monitor -config deploy/config.example.json
```

Abre em `http://localhost:8080/`. A senha inicial do administrador é impressa
no console e pode ser fixada com `-admin-password "SuaSenha"`.

### Testes e verificação

```bash
gofmt -l .        # formatação (deve sair vazio)
go vet ./...      # análise estática
go test ./...     # testes unitários
```

### Convenções

- Idioma: identificadores, comentários e mensagens em português.
- Sem CGO: o SQLite é `modernc.org/sqlite` (Go puro), o que permite compilação
  cruzada sem toolchain extra.
- Frontend sem dependências externas (sem CDN), embutido no binário com
  `//go:embed`.
- Cada pacote tem uma responsabilidade única; `config.Duration` serializa
  durações como texto (`"60s"`, `"15m"`).
- Rotas registradas no padrão do `net/http` (`GET /rota/{id}`), com o valor
  lido por `r.PathValue`.

### Compilação cruzada

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
  -o deploy/ravo-monitor-linux-amd64 ./cmd/ravo-monitor
```

O binário é estático e não precisa de runtime na máquina de destino. O instalador
de uma linha baixa exatamente esse arquivo do ramo `main`.
