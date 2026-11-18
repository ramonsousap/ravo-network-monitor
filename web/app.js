'use strict';

/**
 * Dashboard do RAVO NETWORK MONITOR.
 *
 * Conversa apenas com a API local por polling e desenha os gráficos em SVG
 * nativo, sem bibliotecas externas e sem acesso à internet.
 */

const RANGES = ['15m', '1h', '6h', '24h', '7d'];

const LEVEL_LABELS = {
  excellent: 'excelente',
  good: 'boa',
  unstable: 'instável',
  bad: 'ruim',
  offline: 'offline',
  no_data: 'sem dados',
};

const STATE_DETAIL = {
  ONLINE: 'link operacional',
  INSTABILIDADE: 'qualidade degradada',
  OFFLINE: 'internet indisponível',
  'SEM DADOS': 'aguardando medições',
};

const numberFmt = new Intl.NumberFormat('pt-BR', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});
const intFmt = new Intl.NumberFormat('pt-BR');

/* Rótulos das modalidades de verificação de serviço. */
const KIND_LABELS = {
  http: 'HTTP',
  https: 'HTTPS',
  icmp: 'Ping (ICMP)',
  tcp: 'Porta TCP',
};

/* Quantidade de batidas (mini-gráfico) exibida em cada serviço. */
const BEATS = 30;

/* Chave onde o navegador guarda o modo escolhido (básico ou avançado). */
const MODE_STORAGE_KEY = 'ravo-mode';

/* Intervalo mínimo entre atualizações manuais da operadora (segundos). */
const WAN_REFRESH_COOLDOWN = 30;

/* Chave onde o navegador guarda o fim do intervalo entre atualizações. */
const WAN_REFRESH_KEY = 'ravo-wan-refresh';

let currentRange = '1h';
let currentMode = 'basic';
let cardsTimer = null;
let chartsTimer = null;
let historyPoints = [];
let lastCurrent = null;
let currentServices = [];
let wanRefreshTimer = null;
let wanRefreshBusy = false;
const beatsCache = new Map();
const palette = {};

const byId = (id) => document.getElementById(id);

function readPalette() {
  const cs = getComputedStyle(document.documentElement);
  ['--green', '--amber', '--red', '--teal', '--gray', '--border', '--text-muted', '--surface-alt', '--text'].forEach(
    (key) => {
      palette[key] = cs.getPropertyValue(key).trim();
    },
  );
}

/* ------------------------------ formatação ------------------------------ */

function fmt1(value) {
  return value === null || value === undefined || !isFinite(value) ? '—' : numberFmt.format(value);
}

function fmtInt(value) {
  return value === null || value === undefined || !isFinite(value) ? '—' : intFmt.format(value);
}

function fmtMs(value) {
  return value === null || value === undefined || !isFinite(value) ? '—' : numberFmt.format(value);
}

function fmtPercent(value) {
  return value === null || value === undefined || !isFinite(value) ? '—' : numberFmt.format(value);
}

function fmtDuration(totalSeconds) {
  if (totalSeconds === null || totalSeconds === undefined || !isFinite(totalSeconds)) {
    return '—';
  }
  let sec = Math.max(0, Math.floor(totalSeconds));
  const days = Math.floor(sec / 86400);
  sec -= days * 86400;
  const hours = Math.floor(sec / 3600);
  sec -= hours * 3600;
  const minutes = Math.floor(sec / 60);
  sec -= minutes * 60;

  if (days > 0) return `${days}d ${hours}h ${minutes}m`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${sec}s`;
  return `${sec}s`;
}

function fmtClock(value) {
  const date = new Date(value);
  if (isNaN(date.getTime())) return '—';
  return date.toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

function fmtDateTime(value) {
  const date = new Date(value);
  if (isNaN(date.getTime())) return '—';
  return date.toLocaleString('pt-BR', {
    day: '2-digit',
    month: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function fmtShortTime(value, withDate) {
  const date = new Date(value);
  if (isNaN(date.getTime())) return '—';
  const options = withDate
    ? { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' }
    : { hour: '2-digit', minute: '2-digit' };
  return date.toLocaleString('pt-BR', options);
}

function levelLabel(level) {
  return LEVEL_LABELS[level] || 'sem dados';
}

/* ------------------------------ requisições ------------------------------ */

async function fetchJSON(url) {
  const response = await fetch(url, { headers: { Accept: 'application/json' }, cache: 'no-store' });
  if (!response.ok) {
    let detail = '';
    try {
      const body = await response.json();
      detail = body.error ? `: ${body.error}` : '';
    } catch (_) {
      /* corpo não é JSON */
    }
    throw new Error(`HTTP ${response.status}${detail}`);
  }
  return response.json();
}

/* ------------------------------ estado geral ------------------------------ */

function setConnectionProblem(message) {
  const meta = byId('last-update');
  meta.textContent = message;
  meta.parentElement.classList.add('stale');
}

function renderCurrent(data) {
  lastCurrent = data;

  if (data.portal) {
    byId('portal-name').textContent = data.portal;
    document.title = `${data.portal}${data.company ? ` — ${data.company}` : ''}`;
  }
  if (data.company) byId('company-name').textContent = data.company;
  if (data.portal || data.company) {
    byId('footer-text').textContent = `${data.company || ''} · ${data.portal || ''}`.replace(/^\s*·\s*/, '');
  }
  renderWANOrigin(data.wan_origin);

  const meta = byId('last-update');
  meta.textContent = fmtClock(data.now);
  meta.parentElement.classList.remove('stale');

  const availability = data.availability || {};
  const state = data.state || 'SEM DADOS';
  const panel = byId('status-panel');
  panel.dataset.state = state;
  byId('state-label').textContent = state;

  let detail = STATE_DETAIL[state] || '';
  if (availability.wan_down && availability.current_outage_seconds !== undefined) {
    detail = `interrupção em curso há ${fmtDuration(availability.current_outage_seconds)}`;
  }
  byId('state-detail').textContent = detail;

  byId('uptime').textContent = fmtDuration(data.uptime_seconds);
  byId('since-outage').textContent = sinceOutageText(availability);
  byId('availability').textContent =
    data.external_summary && data.external_summary.has_data
      ? `${fmtPercent(availability.availability_percent)} %`
      : '—';

  renderCards(data);
  renderTargets(data.targets || []);
}

function renderWANOrigin(origin) {
  const status = byId('wan-origin-status');
  const checkedAt = origin && origin.checked_at ? fmtClock(origin.checked_at) : '—';

  byId('wan-origin-ip').textContent = `IP público: ${(origin && origin.ip) || '—'}`;
  byId('wan-origin-org').textContent = (origin && origin.organization) || '—';
  byId('wan-origin-asn').textContent = origin && origin.asn ? `AS${origin.asn}` : '—';
  byId('wan-origin-checked').textContent = checkedAt;

  if (!origin || !origin.available) {
    byId('wan-origin-isp').textContent = 'Operadora não identificada';
    status.textContent = 'Aguardando consulta';
    status.dataset.level = 'no_data';
    byId('wan-origin-note').textContent =
      'A consulta externa ainda não retornou dados; uma nova tentativa ocorrerá em até 5 minutos.';
    return;
  }

  byId('wan-origin-isp').textContent =
    origin.isp || origin.organization || 'Operadora não informada';
  status.textContent = origin.stale ? 'Dados desatualizados' : `Atualizado às ${checkedAt}`;
  status.dataset.level = origin.stale ? 'unstable' : 'excellent';
  byId('wan-origin-note').textContent = origin.stale
    ? 'Não foi possível atualizar a consulta; exibindo a última identificação disponível.'
    : 'Identificação aproximada pelo IP público da rota de saída. O nome pode corresponder à organização responsável pela rede.';
}

/* ---------- Atualização manual da operadora ---------- */

/** Segundos restantes do intervalo mínimo entre atualizações manuais. */
function wanRefreshRemaining() {
  try {
    const deadline = Number(sessionStorage.getItem(WAN_REFRESH_KEY) || 0);
    return Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
  } catch (_) {
    // Armazenamento indisponível: o servidor ainda limita as atualizações.
    return 0;
  }
}

/** Reflete o estado do intervalo no botão de atualização. */
function renderWanRefreshButton() {
  const button = byId('wan-origin-refresh');
  if (!button) return;

  if (wanRefreshBusy) {
    button.disabled = true;
    button.textContent = 'Atualizando...';
    return;
  }

  const remaining = wanRefreshRemaining();
  button.disabled = remaining > 0;
  button.textContent = remaining > 0 ? `Aguarde ${remaining}s` : 'Atualizar agora';
}

/** Inicia a contagem regressiva que libera o botão novamente. */
function startWanRefreshCooldown(seconds) {
  const wait = Math.max(1, Math.ceil(Number(seconds) || WAN_REFRESH_COOLDOWN));
  try {
    sessionStorage.setItem(WAN_REFRESH_KEY, String(Date.now() + wait * 1000));
  } catch (_) {
    // Sem armazenamento, a contagem vale apenas para esta página.
  }

  if (wanRefreshTimer) clearInterval(wanRefreshTimer);
  wanRefreshTimer = setInterval(() => {
    renderWanRefreshButton();
    if (wanRefreshRemaining() <= 0) {
      clearInterval(wanRefreshTimer);
      wanRefreshTimer = null;
    }
  }, 1000);
  renderWanRefreshButton();
}

/** Pede ao servidor uma nova identificação da operadora. */
async function refreshWANOrigin() {
  if (wanRefreshBusy || wanRefreshRemaining() > 0) return;

  wanRefreshBusy = true;
  renderWanRefreshButton();
  try {
    const response = await fetch('/api/wan-origin/refresh', {
      method: 'POST',
      headers: { Accept: 'application/json' },
      cache: 'no-store',
    });
    const data = await response.json().catch(() => null);

    if (!response.ok) {
      startWanRefreshCooldown(data && data.retry_after_seconds);
      byId('wan-origin-note').textContent = (data && data.error) || 'Não foi possível atualizar agora.';
      return;
    }

    renderWANOrigin(data);
    startWanRefreshCooldown(WAN_REFRESH_COOLDOWN);
  } catch (error) {
    byId('wan-origin-note').textContent = `Falha ao atualizar a operadora (${error.message}).`;
  } finally {
    wanRefreshBusy = false;
    renderWanRefreshButton();
  }
}

/** Liga o botão de atualização e retoma um intervalo em andamento. */
function bindWANRefresh() {
  const button = byId('wan-origin-refresh');
  if (!button) return;

  button.addEventListener('click', refreshWANOrigin);

  const remaining = wanRefreshRemaining();
  if (remaining > 0) {
    startWanRefreshCooldown(remaining);
  } else {
    renderWanRefreshButton();
  }
}

function sinceOutageText(availability) {
  if (availability.wan_down) {
    return 'em interrupção';
  }
  if (availability.since_last_outage_seconds === undefined || availability.since_last_outage_seconds === null) {
    return '—';
  }
  return fmtDuration(availability.since_last_outage_seconds);
}

function setBadge(id, level) {
  const badge = byId(id);
  badge.dataset.level = level || 'no_data';
  badge.textContent = levelLabel(level);
}

function renderCards(data) {
  // Os indicadores de latência, jitter e perda usam a janela móvel de
  // avaliação (quality_window); a disponibilidade usa a janela em memória.
  const qualityWindow = data.quality_window || {};
  const quality = data.quality || {};
  const availability = data.availability || {};
  const hasQuality = !!qualityWindow.has_data;
  const hasAvailability = !!(data.external_summary && data.external_summary.has_data);

  const currentLatency = averageCurrentLatency(data.targets || []);
  byId('latency-value').textContent = hasQuality ? fmtMs(qualityWindow.avg_ms) : '—';
  byId('latency-current').textContent = currentLatency === null ? '—' : `${fmtMs(currentLatency)} ms`;
  byId('latency-min').textContent = hasQuality ? `${fmtMs(qualityWindow.min_ms)} ms` : '—';
  byId('latency-max').textContent = hasQuality ? `${fmtMs(qualityWindow.max_ms)} ms` : '—';
  setBadge('badge-latency', quality.latency);

  byId('jitter-value').textContent =
    hasQuality && qualityWindow.received >= 2 ? fmtMs(qualityWindow.jitter_ms) : '—';
  setBadge('badge-jitter', quality.jitter);

  byId('loss-value').textContent = hasQuality ? fmtPercent(qualityWindow.loss_percent) : '—';
  byId('loss-sent').textContent = hasQuality ? fmtInt(qualityWindow.sent) : '—';
  byId('loss-received').textContent = hasQuality ? fmtInt(qualityWindow.received) : '—';
  byId('loss-lost').textContent = hasQuality ? fmtInt(qualityWindow.lost) : '—';
  setBadge('badge-loss', quality.loss);

  const availabilityLevel = availabilityLevelFor(availability, hasAvailability);
  byId('availability-value').textContent = hasAvailability
    ? fmtPercent(availability.availability_percent)
    : '—';
  setBadge('badge-availability', availabilityLevel);
  byId('availability-note').textContent = hasAvailability
    ? 'Fração de respostas recebidas no período recente monitorado.'
    : 'Aguardando medições suficientes.';

  renderQualityWindowNote(data.quality_window_seconds);
}

/** Indica discretamente qual janela de medições define a qualidade atual. */
function renderQualityWindowNote(seconds) {
  const note = byId('quality-window-note');
  if (!note) return;
  const value = Number(seconds);
  note.textContent =
    isFinite(value) && value > 0
      ? `Qualidade calculada sobre os últimos ${fmtInt(value)} segundos de medições.`
      : 'Qualidade calculada sobre a janela recente de medições.';
}

function availabilityLevelFor(availability, hasData) {
  if (!hasData) return 'no_data';
  if (availability.wan_down) return 'offline';
  const value = availability.availability_percent;
  if (!isFinite(value)) return 'no_data';
  if (value >= 99.9) return 'excellent';
  if (value >= 99) return 'good';
  if (value >= 95) return 'unstable';
  return 'bad';
}

/** Latência atual é a média do último RTT dos destinos externos que responderam. */
function averageCurrentLatency(targets) {
  let sum = 0;
  let count = 0;
  targets.forEach((target) => {
    if (target.kind === 'external' && target.online && target.last_rtt_ms > 0) {
      sum += target.last_rtt_ms;
      count += 1;
    }
  });
  return count === 0 ? null : sum / count;
}

/* ------------------------------ destinos ------------------------------ */

function renderTargets(targets) {
  const body = byId('targets-body');
  if (!targets.length) {
    body.innerHTML = '<tr><td colspan="8" class="empty">sem dados</td></tr>';
    return;
  }

  const rows = targets
    .map((target) => {
      const summary = target.summary || {};
      const kind = target.kind === 'gateway' ? 'Gateway LAN' : 'Externo';
      const hasData = !!summary.has_data;
      return `<tr>
        <td>${escapeHTML(target.name)}</td>
        <td class="muted">${escapeHTML(target.address)}</td>
        <td><span class="tag" data-kind="${escapeHTML(target.kind)}">${kind}</span></td>
        <td><span class="status-pill" data-online="${target.online ? 'true' : 'false'}">${
          target.online ? 'online' : 'sem resposta'
        }</span></td>
        <td class="num">${target.online ? `${fmtMs(target.last_rtt_ms)} ms` : '—'}</td>
        <td class="num">${hasData ? `${fmtMs(summary.avg_ms)} ms` : '—'}</td>
        <td class="num">${hasData && summary.received >= 2 ? `${fmtMs(summary.jitter_ms)} ms` : '—'}</td>
        <td class="num">${hasData ? `${fmtPercent(summary.loss_percent)} %` : '—'}</td>
      </tr>`;
    })
    .join('');

  body.innerHTML = rows;
}

function escapeHTML(value) {
  return String(value === null || value === undefined ? '' : value).replace(/[&<>"']/g, (ch) => {
    switch (ch) {
      case '&':
        return '&amp;';
      case '<':
        return '&lt;';
      case '>':
        return '&gt;';
      case '"':
        return '&quot;';
      default:
        return '&#39;';
    }
  });
}

/* ------------------------------ serviços ------------------------------ */

/** Situação exibida no cartão de um serviço. */
function serviceStatus(svc) {
  if (!svc.enabled) return { online: null, label: 'pausado' };
  if (svc.online) return { online: true, label: 'operacional' };
  return { online: false, label: 'fora do ar' };
}

function availabilityPercent(svc) {
  if (!svc.sent || svc.sent <= 0) return null;
  return (svc.received / svc.sent) * 100;
}

function renderServices(services) {
  currentServices = services;
  const grid = byId('services-grid');
  const note = byId('services-note');

  if (!services.length) {
    grid.innerHTML = '<p class="empty">nenhum serviço cadastrado</p>';
    note.textContent = 'Cadastre ferramentas e sites na área administrativa.';
    return;
  }

  grid.replaceChildren();
  note.textContent = `${services.length} serviço(s) monitorado(s) nas últimas 24 horas.`;
  services.forEach((svc) => grid.appendChild(buildServiceCard(svc)));
}

function buildServiceCard(svc) {
  const card = document.createElement('article');
  card.className = 'service-card';

  const status = serviceStatus(svc);
  if (status.online !== null) card.dataset.online = status.online ? 'true' : 'false';

  const header = document.createElement('header');
  const title = document.createElement('div');

  const name = document.createElement('h3');
  name.textContent = svc.name;
  title.appendChild(name);

  const target = document.createElement('span');
  target.className = 'service-target muted';
  target.textContent = svc.target;
  title.appendChild(target);

  const pill = document.createElement('span');
  pill.className = 'status-pill';
  if (status.online !== null) pill.dataset.online = status.online ? 'true' : 'false';
  pill.textContent = status.label;

  header.append(title, pill);
  card.appendChild(header);

  const facts = document.createElement('dl');
  facts.className = 'service-facts';
  appendFact(facts, 'Tipo', KIND_LABELS[svc.kind] || svc.kind);
  appendFact(facts, 'Latência', svc.online ? `${fmtMs(svc.last_latency_ms)} ms` : '—');
  const avail = availabilityPercent(svc);
  appendFact(facts, 'Disponibilidade', avail === null ? '—' : `${fmtPercent(avail)} %`);
  card.appendChild(facts);

  const beats = document.createElement('div');
  beats.className = 'beats';
  card.appendChild(beats);

  const cached = beatsCache.get(svc.name);
  if (cached) {
    drawBeats(beats, cached);
  } else {
    drawBeats(beats, []);
  }

  if (!svc.online && svc.enabled && svc.detail) {
    const detail = document.createElement('p');
    detail.className = 'muted card-note';
    detail.textContent = svc.detail;
    card.appendChild(detail);
  }

  return card;
}

function appendFact(list, term, value) {
  const wrap = document.createElement('div');
  const dt = document.createElement('dt');
  dt.textContent = term;
  const dd = document.createElement('dd');
  dd.textContent = value;
  wrap.append(dt, dd);
  list.appendChild(wrap);
}

/** Desenha as batidas do mini-gráfico, uma por intervalo verificado. */
function drawBeats(container, points) {
  const use = points.filter((point) => point.samples > 0).slice(-BEATS);

  container.replaceChildren();
  if (!use.length) {
    for (let i = 0; i < BEATS; i += 1) {
      const beat = document.createElement('span');
      beat.className = 'beat';
      container.appendChild(beat);
    }
    return;
  }

  let max = 0;
  use.forEach((point) => {
    max = Math.max(max, point.avg_ms || 0);
  });
  if (max <= 0) max = 1;

  use.forEach((point) => {
    const loss = point.loss_percent || 0;
    const beat = document.createElement('span');
    beat.className = 'beat';
    beat.dataset.level = loss >= 100 ? 'bad' : loss > 0 ? 'unstable' : 'excellent';
    const ratio = Math.min(Math.max((point.avg_ms || 0) / max, 0.15), 1);
    beat.style.height = `${(ratio * 100).toFixed(0)}%`;
    beat.title = `${fmtShortTime(point.ts)} · ${
      point.received > 0 ? `${fmtMs(point.avg_ms)} ms` : 'sem resposta'
    } · ${fmtPercent(loss)} % de falhas`;
    container.appendChild(beat);
  });
}

async function refreshServices() {
  try {
    const data = await fetchJSON('/api/services');
    renderServices(data.services || []);
  } catch (error) {
    byId('services-note').textContent = `falha ao carregar os serviços (${error.message})`;
  }
}

/** Carrega o histórico recente de cada serviço para as batidas. */
async function refreshServiceBeats() {
  const enabled = currentServices.filter((svc) => svc.enabled);
  await Promise.all(
    enabled.map(async (svc) => {
      try {
        const data = await fetchJSON(
          `/api/services/history?range=1h&service=${encodeURIComponent(svc.name)}`,
        );
        beatsCache.set(svc.name, data.points || []);
      } catch (_) {
        /* mantém o histórico anterior em caso de falha pontual */
      }
    }),
  );

  // Reaplica as batidas atualizadas nos cartões já desenhados.
  renderServices(currentServices);
}

/* ------------------------------ gráficos ------------------------------ */

function chartWidth(container) {
  return Math.max(320, Math.floor(container.clientWidth || 800));
}

function emptyChart(container, message) {
  container.innerHTML = `<p class="muted chart-note" style="padding:18px 4px">${escapeHTML(message)}</p>`;
}

function scaleX(index, count, left, right) {
  if (count <= 1) return (left + right) / 2;
  return left + (index / (count - 1)) * (right - left);
}

function scaleY(value, max, top, bottom) {
  if (max <= 0) return bottom;
  const ratio = Math.min(Math.max(value / max, 0), 1);
  return bottom - ratio * (bottom - top);
}

function yAxisTicks(max) {
  return [0, max / 2, max];
}

function drawLatencyChart(container, points) {
  const withData = points.filter((point) => point.samples > 0);
  if (!withData.length) {
    emptyChart(container, 'Sem medições no período selecionado.');
    return;
  }

  const width = chartWidth(container);
  const height = 240;
  const left = 54;
  const right = width - 16;
  const top = 16;
  const bottom = height - 30;

  let max = 0;
  withData.forEach((point) => {
    max = Math.max(max, point.max_ms || 0);
  });
  max = Math.max(max * 1.15, 10);

  const parts = [];

  yAxisTicks(max).forEach((tick) => {
    const y = scaleY(tick, max, top, bottom);
    parts.push(
      `<line x1="${left}" y1="${y.toFixed(1)}" x2="${right}" y2="${y.toFixed(1)}" stroke="${palette['--border']}" stroke-width="1"/>`,
    );
    parts.push(
      `<text x="${left - 8}" y="${(y + 4).toFixed(1)}" fill="${palette['--text-muted']}" font-size="11" font-family="monospace" text-anchor="end">${fmtMs(tick)}</text>`,
    );
  });

  const avgY = withData.map((point, index) => ({
    x: scaleX(index, withData.length, left, right),
    y: scaleY(point.avg_ms || 0, max, top, bottom),
  }));
  const minY = withData.map((point, index) => ({
    x: scaleX(index, withData.length, left, right),
    y: scaleY(point.min_ms || 0, max, top, bottom),
  }));
  const maxY = withData.map((point, index) => ({
    x: scaleX(index, withData.length, left, right),
    y: scaleY(point.max_ms || 0, max, top, bottom),
  }));

  const band = maxY
    .map((point, index) => `${index === 0 ? 'M' : 'L'}${point.x.toFixed(1)},${point.y.toFixed(1)}`)
    .concat(
      minY
        .slice()
        .reverse()
        .map((point) => `L${point.x.toFixed(1)},${point.y.toFixed(1)}`),
    )
    .join(' ')
    .concat(' Z');

  parts.push(`<path d="${band}" fill="${palette['--green']}" opacity="0.12" stroke="none"/>`);

  const line = avgY
    .map((point, index) => `${index === 0 ? 'M' : 'L'}${point.x.toFixed(1)},${point.y.toFixed(1)}`)
    .join(' ');
  parts.push(`<path d="${line}" fill="none" stroke="${palette['--green']}" stroke-width="2" stroke-linejoin="round"/>`);

  avgY.forEach((point) => {
    parts.push(
      `<circle cx="${point.x.toFixed(1)}" cy="${point.y.toFixed(1)}" r="2.5" fill="${palette['--green']}"/>`,
    );
  });

  const labelEvery = Math.max(1, Math.ceil(withData.length / 5));
  const withDate = currentRange === '24h' || currentRange === '7d';
  withData.forEach((point, index) => {
    if (index % labelEvery !== 0 && index !== withData.length - 1) return;
    const x = scaleX(index, withData.length, left, right);
    parts.push(
      `<text x="${x.toFixed(1)}" y="${height - 10}" fill="${palette['--text-muted']}" font-size="11" font-family="monospace" text-anchor="middle">${fmtShortTime(point.ts, withDate)}</text>`,
    );
  });

  container.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="Gráfico de latência">${parts.join('')}</svg>`;
  byId('latency-note').textContent =
    'Linha verde: latência média por intervalo. Faixa clara: mínimo e máximo no intervalo.';
}

function drawLossChart(container, points) {
  const withData = points.filter((point) => point.samples > 0);
  if (!withData.length) {
    emptyChart(container, 'Sem medições no período selecionado.');
    return;
  }

  const width = chartWidth(container);
  const height = 200;
  const left = 54;
  const right = width - 16;
  const top = 16;
  const bottom = height - 30;

  let max = 0;
  withData.forEach((point) => {
    max = Math.max(max, point.loss_percent || 0);
  });
  max = Math.max(max * 1.15, 1);

  const parts = [];
  yAxisTicks(max).forEach((tick) => {
    const y = scaleY(tick, max, top, bottom);
    parts.push(
      `<line x1="${left}" y1="${y.toFixed(1)}" x2="${right}" y2="${y.toFixed(1)}" stroke="${palette['--border']}" stroke-width="1"/>`,
    );
    parts.push(
      `<text x="${left - 8}" y="${(y + 4).toFixed(1)}" fill="${palette['--text-muted']}" font-size="11" font-family="monospace" text-anchor="end">${fmtMs(tick)}%</text>`,
    );
  });

  const slot = (right - left) / Math.max(withData.length, 1);
  const barWidth = Math.max(1, Math.min(14, slot * 0.7));

  withData.forEach((point, index) => {
    const center = left + slot * (index + 0.5);
    const value = point.loss_percent || 0;
    const y = scaleY(value, max, top, bottom);
    const barHeight = bottom - y;
    const color = value <= 0 ? palette['--green'] : value <= 5 ? palette['--amber'] : palette['--red'];
    if (barHeight > 0) {
      parts.push(
        `<rect x="${(center - barWidth / 2).toFixed(1)}" y="${y.toFixed(1)}" width="${barWidth.toFixed(1)}" height="${barHeight.toFixed(1)}" fill="${color}" rx="1.5"/>`,
      );
    }
  });

  const labelEvery = Math.max(1, Math.ceil(withData.length / 5));
  const withDate = currentRange === '24h' || currentRange === '7d';
  withData.forEach((point, index) => {
    if (index % labelEvery !== 0 && index !== withData.length - 1) return;
    const x = left + slot * (index + 0.5);
    parts.push(
      `<text x="${x.toFixed(1)}" y="${height - 10}" fill="${palette['--text-muted']}" font-size="11" font-family="monospace" text-anchor="middle">${fmtShortTime(point.ts, withDate)}</text>`,
    );
  });

  container.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="Gráfico de perda de pacotes">${parts.join('')}</svg>`;

  const totalSamples = withData.reduce((acc, point) => acc + point.samples, 0);
  const totalLost = withData.reduce((acc, point) => acc + (point.lost || 0), 0);
  byId('loss-note').textContent = `Perda média no período: ${fmtPercent(
    totalSamples > 0 ? (totalLost / totalSamples) * 100 : 0,
  )} % (${fmtInt(totalLost)} de ${fmtInt(totalSamples)} medições).`;
}

/* ------------------------------ histórico ------------------------------ */

async function refreshHistory() {
  const container = byId('latency-chart');
  try {
    const data = await fetchJSON(`/api/metrics/history?range=${encodeURIComponent(currentRange)}`);
    historyPoints = data.points || [];
    drawLatencyChart(container, historyPoints);
    drawLossChart(byId('loss-chart'), historyPoints);
    const from = fmtDateTime(data.from);
    const to = fmtDateTime(data.to);
    byId('loss-window').textContent = `${from} → ${to}`;
  } catch (error) {
    emptyChart(container, `Falha ao carregar o histórico (${error.message}).`);
    emptyChart(byId('loss-chart'), 'Falha ao carregar o histórico.');
  }
}

async function refreshIncidents() {
  const body = byId('incidents-body');
  try {
    const data = await fetchJSON('/api/incidents?range=24h&limit=50');
    const items = data.items || [];
    byId('incidents-window').textContent = `${fmtDateTime(data.from)} → ${fmtDateTime(data.to)}`;

    if (!items.length) {
      body.innerHTML = '<tr><td colspan="4" class="empty">nenhuma interrupção registrada no período</td></tr>';
    } else {
      body.innerHTML = items
        .map(
          (incident) => `<tr>
            <td>${fmtDateTime(incident.started_at)}</td>
            <td>${incident.ongoing ? '—' : fmtDateTime(incident.ended_at)}</td>
            <td class="num">${fmtDuration(incident.duration_seconds)}</td>
            <td><span class="status-pill" data-online="${incident.ongoing ? 'false' : 'true'}">${
              incident.ongoing ? 'em andamento' : 'encerrado'
            }</span></td>
          </tr>`,
        )
        .join('');
    }

    if (data.count > 0) {
      byId('incidents-note').textContent = `${fmtInt(data.count)} incidente(s), ${fmtDuration(
        data.total_downtime_seconds,
      )} de indisponibilidade acumulada.`;
    } else {
      byId('incidents-note').textContent = 'Nenhuma interrupção confirmada no período.';
    }
  } catch (error) {
    body.innerHTML = `<tr><td colspan="4" class="empty">falha ao carregar incidentes (${escapeHTML(error.message)})</td></tr>`;
  }
}

/* ------------------------------ modo de exibição ------------------------------ */

/** Modo guardado no navegador; o padrão é o básico. */
function loadMode() {
  try {
    return localStorage.getItem(MODE_STORAGE_KEY) === 'advanced' ? 'advanced' : 'basic';
  } catch (_) {
    return 'basic';
  }
}

function applyMode(mode, reload) {
  currentMode = mode === 'advanced' ? 'advanced' : 'basic';
  document.body.dataset.mode = currentMode;

  const container = byId('mode-switch');
  if (container) {
    container.querySelectorAll('button[data-mode]').forEach((button) => {
      button.classList.toggle('active', button.dataset.mode === currentMode);
    });
  }
  try {
    localStorage.setItem(MODE_STORAGE_KEY, currentMode);
  } catch (_) {
    /* armazenamento indisponível: a escolha vale apenas nesta sessão */
  }

  // O modo avançado mostra os gráficos técnicos; recarrega ao entrar nele.
  if (reload && currentMode === 'advanced') {
    refreshHistory();
    refreshIncidents();
  }
}

function bindModeSwitch() {
  const container = byId('mode-switch');
  container.addEventListener('click', (event) => {
    const button = event.target.closest('button[data-mode]');
    if (!button || button.dataset.mode === currentMode) return;
    applyMode(button.dataset.mode, true);
  });
}

/* ------------------------------ ciclo de vida ------------------------------ */

async function refreshCurrent() {
  try {
    const data = await fetchJSON('/api/metrics/current');
    renderCurrent(data);
    return data;
  } catch (error) {
    setConnectionProblem(`falha ao atualizar (${error.message})`);
    return null;
  }
}

/** Atualiza o que é mais lento: batidas dos serviços e gráficos técnicos. */
function refreshSlowData() {
  refreshServiceBeats();
  if (currentMode === 'advanced') {
    refreshHistory();
    refreshIncidents();
  }
}

function schedulePolling(data) {
  const cards = (data && data.dashboard && data.dashboard.refresh_cards_ms) || 3000;
  const charts = (data && data.dashboard && data.dashboard.refresh_charts_ms) || 15000;

  if (cardsTimer) clearInterval(cardsTimer);
  if (chartsTimer) clearInterval(chartsTimer);

  cardsTimer = setInterval(() => {
    refreshCurrent();
    refreshServices();
  }, cards);
  chartsTimer = setInterval(refreshSlowData, charts);
}

function bindRangeSelector() {
  const container = byId('range-selector');
  container.addEventListener('click', (event) => {
    const button = event.target.closest('button[data-range]');
    if (!button) return;
    const range = button.dataset.range;
    if (!RANGES.includes(range) || range === currentRange) return;
    currentRange = range;
    container.querySelectorAll('button').forEach((item) => {
      item.classList.toggle('active', item.dataset.range === range);
    });
    refreshHistory();
  });
}

let resizeTimer = null;
function bindResize() {
  window.addEventListener('resize', () => {
    if (resizeTimer) clearTimeout(resizeTimer);
    resizeTimer = setTimeout(() => {
      if (currentMode === 'advanced' && historyPoints.length) {
        drawLatencyChart(byId('latency-chart'), historyPoints);
        drawLossChart(byId('loss-chart'), historyPoints);
      }
    }, 150);
  });
}

async function init() {
  readPalette();
  applyMode(loadMode(), false);
  bindModeSwitch();
  bindRangeSelector();
  bindResize();
  bindWANRefresh();

  const data = await refreshCurrent();
  await refreshServices();
  await refreshServiceBeats();
  if (currentMode === 'advanced') {
    await Promise.all([refreshHistory(), refreshIncidents()]);
  }
  schedulePolling(data);
}

document.addEventListener('DOMContentLoaded', init);
