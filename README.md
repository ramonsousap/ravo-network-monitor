# RAVO NETWORK MONITOR

Sistema próprio de monitoramento de rede e qualidade de internet.

Coleta medições ICMP contínuas contra destinos externos, calcula latência,
jitter e perda de pacotes, registra incidentes, verifica serviços web
específicos do cliente (sites, portais, sistemas internos) e identifica a
operadora da conexão. Roda como serviço systemd em um Dell Wyse 3040 com
Ubuntu Server 20.04 LTS, sem containers e sem dependências externas.

- **Dashboard público**: `http://<servidor>:8081/`
- **Área administrativa**: `http://<servidor>:8081/admin/`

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
- Dimensionamento: foi projetado para o Dell Wyse 3040 (Intel Atom x5-Z8350,
  2 GB de RAM, 8 GB de eMMC) descrito na visão geral; não exige servidor
  dedicado. Reserve alguns gigabytes para o histórico de medições.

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
tudo — binário, usuário, configuração, porta HTTP, serviço systemd e
inicialização automática. O instalador é interativo: pergunta a porta HTTP,
mostra o resumo do servidor e apresenta, no fim, o relatório com os endereços
de acesso e as credenciais administrativas.

```bash
curl -fsSL https://raw.githubusercontent.com/ramonsousap/ravo-network-monitor/main/deploy/bootstrap.sh | sudo bash
```

O comando instala **a versão mais recente publicada nas Releases**. O
executável é baixado dessa versão — nunca de um arquivo versionado no
repositório — e o SHA256 publicado é conferido antes de qualquer instalação.

O que o instalador faz, em ordem:

1. Verifica o servidor (distribuição, arquitetura, memória, disco, privilégios)
   e interrompe quando encontra uma condição impeditiva.
2. Pergunta a porta HTTP (padrão **8081**; ENTER usa o padrão) e comprova que
   ela pode ser usada de fato, com verificação dos sockets em LISTEN e
   tentativa real de bind em IPv4 e IPv6. Portas já ocupadas são recusadas,
   **sem encerrar nenhum processo**.
3. Baixa o binário da Release, confere o SHA256 e instala em `/opt/ravo-monitor/`.
4. Cria o usuário de sistema `ravo`, os diretórios e a unit systemd
   (`/etc/ravo-monitor/config.json` é preservado em reinstalações).
5. Cria o banco de dados e o usuário administrativo `admin`, com uma senha
   aleatória forte.
6. Sobe o serviço e executa testes reais: binário, configuração, banco,
   serviço ativo, porta escutando, resposta HTTP local e os laços de coleta.
7. Apresenta o relatório final com o status e orienta sobre o firewall.

#### Instalação automatizada (sem perguntas)

Para instalações em lote ou com valores predefinidos, use as variáveis de
ambiente. O modo automatizado aplica **exatamente as mesmas validações de
segurança** do modo interativo e termina com código diferente de zero em caso
de falha:

```bash
RAVO_PORT=9090 RAVO_VERSION=v1.1.0 RAVO_NONINTERACTIVE=1 bash bootstrap.sh
```

| Variável | Efeito |
| --- | --- |
| `RAVO_VERSION` | Versão (tag) a instalar; vazio usa a mais recente publicada. |
| `RAVO_PORT` | Porta HTTP desejada; vazio pergunta (ou preserva a existente). |
| `RAVO_NONINTERACTIVE` | `1` desativa todas as perguntas. |

Para instalar uma versão específica de forma interativa:

```bash
curl -fsSL https://raw.githubusercontent.com/ramonsousap/ravo-network-monitor/main/deploy/bootstrap.sh | sudo RAVO_VERSION=v1.1.0 bash
```

As versões publicadas, com o binário e o SHA256 de cada uma, ficam em
`https://github.com/ramonsousap/ravo-network-monitor/releases`.

### Instalação manual (a partir do repositório)

```bash
git clone https://github.com/ramonsousap/ravo-network-monitor.git
cd ravo-network-monitor
sudo ./deploy/install.sh
```

Como o repositório não versiona executáveis, o `install.sh` sem argumento
baixa o binário da versão publicada e confere o SHA256. Para instalar um
binário que você mesmo compilou, informe o caminho:

```bash
sudo ./deploy/install.sh /caminho/para/ravo-monitor-linux-amd64
```

O script é idempotente:

1. Verifica o servidor e pergunta a porta HTTP (ou usa `RAVO_PORT`).
2. Cria o usuário de sistema `ravo` (sem shell e sem home de login).
3. Cria os diretórios de instalação, configuração e dados.
4. Baixa o binário da versão publicada, confere o SHA256 e o instala em
   `/opt/ravo-monitor/` (quando um binário local é informado, usa esse).
5. Cria `/etc/ravo-monitor/config.json` a partir do exemplo, **apenas se ainda
   não existir** — reinstalações não sobrescrevem sua configuração.
6. Cria o banco de dados e o administrador inicial, salvando as credenciais.
7. Instala a unit systemd, habilita a inicialização automática, sobe o serviço
   e executa os testes pós-instalação.

### Layout instalado

| Caminho | Conteúdo |
| --- | --- |
| `/opt/ravo-monitor/ravo-monitor` | Binário |
| `/opt/ravo-monitor/README.md` | Esta documentação |
| `/etc/ravo-monitor/config.json` | Configuração |
| `/var/lib/ravo-monitor/ravo.db` | Banco SQLite |
| `/etc/systemd/system/ravo-monitor.service` | Unit systemd |
| `/root/ravo-monitor-credentials.txt` | Credenciais iniciais (só em instalação nova) |

### Primeiro acesso e credenciais

Em uma **instalação nova**, o instalador cria o usuário administrativo `admin`
com uma senha aleatória forte. A senha exibida no relatório final é
**exatamente** a válida para o primeiro acesso: ela é gerada e gravada pelo
próprio binário (modo `-init`) e a mesma senha é usada para cadastrar o usuário.

As credenciais ficam em um arquivo protegido, com permissão `600` e dono
`root:root`:

```bash
sudo cat /root/ravo-monitor-credentials.txt
```

Para definir a senha você mesmo, use o modo `-init` do binário antes de subir
o serviço:

```bash
sudo -u ravo /opt/ravo-monitor/ravo-monitor -init \
  -config /etc/ravo-monitor/config.json -admin-password "SuaSenhaForte"
```

Em **reinstalações e atualizações** o administrador não é recriado e a senha
não é redefinida: banco, histórico, usuários, senhas, configurações e a porta
já configurada são preservados. Por esse motivo o relatório final não mostra a
senha novamente.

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
| `listen_addr` | Porta de escuta da interface (padrão `:8081`). |
| `database_path` | Caminho do banco SQLite. |
| `live_window` | Janela mantida em memória com resolução total. |
| `write_batch_size`, `write_flush_interval` | Gravação em lote, para poupar o eMMC. |
| `prune_interval` | Frequência da limpeza de dados antigos. |
| `history_max_points` | Limite de pontos devolvidos pela API de histórico. |

Depois de alterar qualquer um deles:

```bash
sudo systemctl restart ravo-monitor
```

### Configuração de porta

A porta da interface é definida por `listen_addr`, no
`/etc/ravo-monitor/config.json` (padrão `:8081`; o instalador grava no arquivo
a porta escolhida durante a instalação):

```json
{
  "listen_addr": ":8081"
}
```

O campo aceita o formato `host:porta` do Go: `:8081` escuta em todas as
interfaces, `127.0.0.1:8081` restringe ao próprio servidor. A mudança exige
reiniciar o serviço:

```bash
sudo systemctl restart ravo-monitor
```

Para **alterar a porta depois de instalado**, a forma segura é rodar o
instalador informando a nova porta; ele valida a disponibilidade, atualiza o
`config.json` (guardando uma cópia em `config.json.bak`) e reinicia o serviço:

```bash
sudo RAVO_PORT=9090 ./deploy/install.sh
```

Para confirmar em qual porta o serviço está escutando:

```bash
ss -lntp | grep ravo-monitor
```

> Portas abaixo de 1024 exigem `CAP_NET_BIND_SERVICE` na unit, conforme a
> seção de segurança.

### Diagnóstico do serviço

O próprio binário traz dois modos de verificação, que não abrem o banco nem
disputam o socket ICMP:

```bash
# versão instalada, plataforma e versão do Go
/opt/ravo-monitor/ravo-monitor -version

# valida a configuração e imprime o resumo dos blocos reconhecidos
/opt/ravo-monitor/ravo-monitor -check-config -config /etc/ravo-monitor/config.json
```

O `-check-config` termina com código `0` quando a configuração é aceita e
imprime os blocos `thresholds`, `quality`, `incident_policy` e `dashboard`; um
campo desconhecido no JSON faz a validação falhar com código `1` e a mensagem
`configuração inválida: ... unknown field "..."`. Use-o antes de reiniciar o
serviço para saber se o arquivo será aceito.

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

### Atualização de versão

```bash
# versão mais recente publicada nas Releases
sudo ./deploy/update.sh
# versão específica (o executável vem do código-fonte daquela tag)
sudo RAVO_VERSION=v1.1.0 ./deploy/update.sh
# binário que você mesmo compilou
sudo ./deploy/update.sh /caminho/para/ravo-monitor-linux-amd64
```

Sem um binário local, o `update.sh` resolve a tag desejada, baixa o executável
da release **daquela versão** e confere o SHA256 publicado antes de instalar —
o servidor nunca recebe um binário de uma publicação anterior por engano.
Quando um binário é informado no argumento, ele tem precedência.

A troca segue esta ordem:

1. Cópia de segurança do banco (`backup.sh`).
2. Preserva o binário atual em `/opt/ravo-monitor/ravo-monitor.previous`.
3. Para o serviço e instala o binário novo.
4. Confere se a versão nova **aceita a configuração em uso** (`-check-config`).
   Se não aceitar, o binário anterior volta ao lugar e o serviço sobe com ele.
5. Sobe o serviço e confirma que ficou ativo.

Se o serviço não voltar a ficar ativo, o script mostra as últimas linhas do
log, aponta o binário anterior e termina com erro — nada é publicado antes de
passar por essas checagens.

### Recuperação de backup

O `backup.sh` grava cópias em `/var/backups/ravo-monitor/ravo-AAAAMMDD-HHMMSS.db`
(mantendo as 14 mais recentes). Para restaurar:

```bash
sudo systemctl stop ravo-monitor
sudo cp /var/backups/ravo-monitor/ravo-20261203-030000.db /var/lib/ravo-monitor/ravo.db
sudo rm -f /var/lib/ravo-monitor/ravo.db-wal /var/lib/ravo-monitor/ravo.db-shm
sudo chown ravo:ravo /var/lib/ravo-monitor/ravo.db
sudo systemctl start ravo-monitor
```

A cópia substitui medições, incidentes, usuários e configurações salvas. O
arquivo de configuração `/etc/ravo-monitor/config.json` **não** faz parte do
backup do banco: guarde-o separadamente.

### Procedimento de rollback

Voltar para a versão anterior instalada (a que ficou em `ravo-monitor.previous`):

```bash
sudo systemctl stop ravo-monitor
sudo install -o root -g root -m 0755 \
  /opt/ravo-monitor/ravo-monitor.previous /opt/ravo-monitor/ravo-monitor
sudo systemctl start ravo-monitor
/opt/ravo-monitor/ravo-monitor -version
```

Para voltar a uma versão publicada específica, reinstale-a:

```bash
sudo RAVO_VERSION=v1.1.0 ./deploy/update.sh
```

Se for necessário retroceder o próprio banco, restaure a cópia de segurança
feita pelo `update.sh` conforme a seção **Recuperação de backup** acima.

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
ss -lntp | grep 8081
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

Primeiro confira o arquivo de credenciais da instalação:

```bash
sudo cat /root/ravo-monitor-credentials.txt
```

Esse arquivo existe apenas em instalações novas. Se não existir (ou se a senha
já tiver sido alterada no painel), o hash no banco não permite recuperá-la. Para
gerar uma senha nova, remova o usuário administrativo e use o modo `-init` do
binário, que recria o administrador e grava a nova senha (faça um backup antes):

```bash
sudo systemctl stop ravo-monitor
sudo sqlite3 /var/lib/ravo-monitor/ravo.db "DELETE FROM admin_users; DELETE FROM admin_sessions;"
sudo -u ravo /opt/ravo-monitor/ravo-monitor -init \
  -config /etc/ravo-monitor/config.json \
  -credentials-file /var/lib/ravo-monitor/.init-credentials
sudo install -o root -g root -m 0600 \
  /var/lib/ravo-monitor/.init-credentials /root/ravo-monitor-credentials.txt
sudo rm -f /var/lib/ravo-monitor/.init-credentials
sudo systemctl start ravo-monitor
```

O comando `sqlite3` vem do pacote de mesmo nome (`sudo apt-get install -y sqlite3`).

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
deploy/                   instalação, atualização, backup e unit systemd
  bootstrap.sh            instalador de um comando (baixa a versão e executa)
  install.sh              instalação e reinstalação
  lib.sh                  funções compartilhadas dos scripts
  update.sh               atualização de versão
  backup.sh               cópia de segurança do banco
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

Abre em `http://localhost:8081/`. A senha inicial do administrador é impressa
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

O binário é estático e não precisa de runtime na máquina de destino. Ele **não
é versionado no repositório**: é gerado pelo GitHub Actions a partir da tag
publicada, e o instalador baixa o executável da release daquela versão, com o
SHA256 conferido. Assim o binário distribuído sempre corresponde ao
código-fonte da versão instalada.

### Publicação de uma versão

O binário distribuído é produzido pela integração contínua, nunca pela máquina
de quem publica. Ao criar uma tag `vX.Y.Z` e enviá-la, o workflow
`.github/workflows/release.yml`:

1. roda `gofmt`, `go vet` e `go test ./...`;
2. compila o binário Linux AMD64 com `-X main.version=<tag>`;
3. executa `-version` e valida `deploy/config.example.json` com `-check-config`;
4. calcula o SHA256 e publica a Release com o binário e o arquivo `.sha256`.

O workflow `.github/workflows/ci.yml` roda as mesmas verificações em cada push
para `main` e em cada pull request, incluindo o carregamento do
`config.example.json` pelo binário compilado — exatamente a checagem que
detecta uma divergência entre a configuração de exemplo e o código.

Para publicar:

```bash
git tag -a v1.1.0 -m "RAVO NETWORK MONITOR v1.1.0"
git push origin v1.1.0
```

A execução do workflow pode ser acompanhada na aba *Actions*; ao terminar, a
release fica disponível em
`https://github.com/ramonsousap/ravo-network-monitor/releases`.

O histórico de versões é mantido em [`CHANGELOG.md`](CHANGELOG.md).
