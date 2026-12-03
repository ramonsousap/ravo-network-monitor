# Histórico de versões

Todas as versões publicadas ficam em
`https://github.com/ramonsousap/ravo-network-monitor/releases`, cada uma com o
binário Linux AMD64 e o arquivo `.sha256` correspondente. O binário é sempre
gerado pela integração contínua a partir da tag — nunca versionado no
repositório — e o instalador confere o SHA256 antes de instalar.

## v1.1.0

Instalação profissional, automatizada e verificada.

- Instalação em um único comando (`deploy/bootstrap.sh` + `deploy/install.sh`),
  baixando o binário da Release com verificação de SHA256 — sem Git e sem
  compilação no servidor de destino.
- Verificação prévia do servidor: distribuição, arquitetura, memória, disco,
  privilégios e existência de instalação anterior; a instalação para quando há
  uma condição impeditiva.
- Configuração interativa da porta HTTP, com padrão **8081**: validação de
  faixa, recusa de portas reservadas e comprovação real de disponibilidade
  (sockets em `LISTEN` e tentativa de bind em IPv4 e IPv6), sem encerrar
  processos de terceiros.
- `deploy/lib.sh` com as funções compartilhadas de detecção, porta e firewall.
- Novo modo `-init` no binário: cria o banco e o administrador inicial e grava
  a senha real em arquivo protegido (`0600`); a senha do relatório é a mesma do
  primeiro acesso.
- Relatório final padronizado e testes automáticos após a instalação: binário,
  configuração, banco, serviço ativo, porta escutando, resposta HTTP local e
  os laços de coleta.
- Modo automatizado sem interação, pelas variáveis `RAVO_PORT`, `RAVO_VERSION`
  e `RAVO_NONINTERACTIVE`, com as mesmas validações e código de saída de erro.
- Porta padrão alterada de `8080` para `8081`.
- Reinstalações e atualizações preservam banco, histórico, usuários, senhas,
  configurações e a porta já configurada.

## v1.0.0

Primeira versão publicada.

- Monitoramento ICMP contínuo de destinos externos e do gateway, com cálculo de
  latência, jitter, perda e disponibilidade.
- Dashboard público (visões básico e avançado) e área administrativa.
- Registro e histórico de incidentes e verificação de serviços (HTTP, HTTPS,
  ICMP e TCP).
- Identificação do IP público e da operadora da conexão.
- Serviço systemd com privilégios reduzidos (`CAP_NET_RAW`), sem root.
- Publicação do binário Linux AMD64 pela integração contínua.
