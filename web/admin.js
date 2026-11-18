/* Área administrativa do RAVO NETWORK MONITOR.
   JavaScript puro, sem dependências externas e sem acesso à internet. */

"use strict";

// Estado da sessão corrente: o token CSRF vem do servidor no login e é
// enviado em toda requisição que altera estado.
const state = {
  csrf: "",
  username: "",
  editingId: null,
  editingServiceId: null,
  toastTimer: null,
};

const el = (id) => document.getElementById(id);

// Rótulos dos tipos de verificação de serviço.
const SERVICE_KINDS = {
  https: "HTTPS (site seguro)",
  http: "HTTP (site)",
  icmp: "Ping (ICMP)",
  tcp: "Porta TCP (host:porta)",
};

// Texto de apoio exibido conforme o tipo escolhido no formulário de serviço.
const SERVICE_HINTS = {
  https: "Informe uma URL completa, ex.: https://www.google.com.",
  http: "Informe uma URL completa, ex.: http://www.g1.com.br.",
  icmp: "Informe um endereço IP ou nome de host, ex.: 8.8.8.8.",
  tcp: "Informe host e porta, ex.: sefaz.rs.gov.br:443.",
};

// ---------- Camada de acesso à API ----------

async function api(path, options = {}) {
  const { method = "GET", body } = options;

  const headers = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && method !== "HEAD") headers["X-CSRF-Token"] = state.csrf;

  const response = await fetch(path, {
    method,
    headers,
    credentials: "same-origin",
    body: body === undefined ? undefined : JSON.stringify(body),
  });

  const text = await response.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch (_) {
      data = null;
    }
  }

  if (!response.ok) {
    const message = (data && data.error) || "Falha na requisição (" + response.status + ").";
    const error = new Error(message);
    error.status = response.status;
    throw error;
  }
  return data;
}

// ---------- Avisos ----------

function toast(message, kind = "ok") {
  const node = el("toast");
  node.textContent = message;
  node.dataset.kind = kind;
  node.hidden = false;

  if (state.toastTimer) clearTimeout(state.toastTimer);
  state.toastTimer = setTimeout(() => {
    node.hidden = true;
  }, 4000);
}

// ---------- Alternância de telas ----------

function showLogin(message) {
  el("app-view").hidden = true;
  el("session-meta").hidden = true;
  el("login-view").hidden = false;
  el("login-error").textContent = message || "";
  el("login-password").value = "";
  el("login-user").focus();
}

function showApp() {
  el("login-view").hidden = true;
  el("app-view").hidden = false;
  el("session-meta").hidden = false;
  el("session-user").textContent = state.username;
}

// ---------- Abas ----------

function selectPanel(panelId) {
  for (const button of el("tabs").querySelectorAll("button")) {
    button.classList.toggle("active", button.dataset.panel === panelId);
  }
  for (const panel of el("app-view").querySelectorAll("section.block")) {
    panel.hidden = panel.id !== panelId;
  }
}

// ---------- Parâmetros ----------

function fillSettingsForm(s) {
  applyAdminBranding(s.portal_name, s.company_name);
  el("f-company").value = s.company_name;
  el("f-portal").value = s.portal_name;
  el("f-timezone").value = s.timezone;

  el("f-ping-interval").value = s.ping_interval;
  el("f-ping-timeout").value = s.ping_timeout;
  el("f-raw-retention").value = s.raw_retention;
  el("f-incident-retention").value = s.incident_retention;

  el("f-refresh-cards").value = s.dashboard.refresh_cards;
  el("f-refresh-charts").value = s.dashboard.refresh_charts;

  el("f-lat-excellent").value = s.thresholds.latency_ms.excellent;
  el("f-lat-good").value = s.thresholds.latency_ms.good;
  el("f-lat-unstable").value = s.thresholds.latency_ms.unstable;
  el("f-jit-excellent").value = s.thresholds.jitter_ms.excellent;
  el("f-jit-good").value = s.thresholds.jitter_ms.good;
  el("f-jit-unstable").value = s.thresholds.jitter_ms.unstable;
  el("f-loss-excellent").value = s.thresholds.loss_percent.excellent;
  el("f-loss-good").value = s.thresholds.loss_percent.good;
  el("f-loss-unstable").value = s.thresholds.loss_percent.unstable;

  el("f-quality-window").value = s.quality.window;
  el("f-quality-min-samples").value = s.quality.min_samples;
  el("f-quality-degrade-after").value = s.quality.degrade_after;
  el("f-quality-recover-after").value = s.quality.recover_after;

  el("f-confirm-failures").value = s.incident_policy.confirm_failures;
  el("f-wan-quorum").value = s.incident_policy.wan_quorum;
  el("f-recover-successes").value = s.incident_policy.recover_successes;
}

function readSettingsForm() {
  const num = (id) => Number(el(id).value);
  const text = (id) => el(id).value.trim();

  return {
    company_name: text("f-company"),
    portal_name: text("f-portal"),
    timezone: text("f-timezone"),
    ping_interval: text("f-ping-interval"),
    ping_timeout: text("f-ping-timeout"),
    raw_retention: text("f-raw-retention"),
    incident_retention: text("f-incident-retention"),
    thresholds: {
      latency_ms: {
        excellent: num("f-lat-excellent"),
        good: num("f-lat-good"),
        unstable: num("f-lat-unstable"),
      },
      jitter_ms: {
        excellent: num("f-jit-excellent"),
        good: num("f-jit-good"),
        unstable: num("f-jit-unstable"),
      },
      loss_percent: {
        excellent: num("f-loss-excellent"),
        good: num("f-loss-good"),
        unstable: num("f-loss-unstable"),
      },
    },
    quality: {
      window: text("f-quality-window"),
      min_samples: num("f-quality-min-samples"),
      degrade_after: text("f-quality-degrade-after"),
      recover_after: text("f-quality-recover-after"),
    },
    incident_policy: {
      confirm_failures: num("f-confirm-failures"),
      wan_quorum: num("f-wan-quorum"),
      recover_successes: num("f-recover-successes"),
    },
    dashboard: {
      refresh_cards: text("f-refresh-cards"),
      refresh_charts: text("f-refresh-charts"),
    },
  };
}

async function loadSettings() {
  const data = await api("/api/admin/settings");
  fillSettingsForm(data.settings);
  renderTargets(data.targets);
}

function applyAdminBranding(portal, company) {
  const portalName = String(portal || "RAVO NETWORK MONITOR").trim();
  const companyName = String(company || "RAVO").trim();
  el("admin-portal-name").textContent = portalName;
  el("admin-company-name").textContent = companyName;
  document.title = `${portalName} — Administração${companyName ? ` · ${companyName}` : ""}`;
}

async function loadPublicBranding() {
  try {
    const current = await api("/api/metrics/current");
    applyAdminBranding(current.portal, current.company);
  } catch (_) {
    // O login continua disponível mesmo quando o status público falha.
  }
}

// ---------- Destinos ----------

function resetTargetForm() {
  state.editingId = null;
  el("t-name").value = "";
  el("t-address").value = "";
  el("t-kind").value = "external";
  el("target-submit").textContent = "Adicionar destino";
  el("target-cancel").hidden = true;
}

function renderTargets(targets) {
  const body = el("targets-body");
  body.replaceChildren();

  if (!targets.length) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = 4;
    cell.className = "empty";
    cell.textContent = "nenhum destino cadastrado";
    row.appendChild(cell);
    body.appendChild(row);
    return;
  }

  for (const target of targets) {
    const row = document.createElement("tr");

    const name = document.createElement("td");
    name.textContent = target.name;
    row.appendChild(name);

    const address = document.createElement("td");
    address.textContent = target.address;
    row.appendChild(address);

    const kind = document.createElement("td");
    const tag = document.createElement("span");
    tag.className = "tag";
    tag.dataset.kind = target.kind;
    tag.textContent = target.kind === "gateway" ? "gateway LAN" : "externo";
    kind.appendChild(tag);
    row.appendChild(kind);

    const actions = document.createElement("td");
    const wrap = document.createElement("div");
    wrap.className = "row-actions";

    const edit = document.createElement("button");
    edit.type = "button";
    edit.className = "btn btn-small";
    edit.textContent = "Editar";
    edit.addEventListener("click", () => startEditTarget(target));
    wrap.appendChild(edit);

    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "btn btn-small btn-danger";
    remove.textContent = "Remover";
    remove.addEventListener("click", () => deleteTarget(target));
    wrap.appendChild(remove);

    actions.appendChild(wrap);
    row.appendChild(actions);
    body.appendChild(row);
  }
}

function startEditTarget(target) {
  state.editingId = target.id;
  el("t-name").value = target.name;
  el("t-address").value = target.address;
  el("t-kind").value = target.kind;
  el("target-submit").textContent = "Salvar alterações";
  el("target-cancel").hidden = false;
  el("t-name").focus();
}

async function deleteTarget(target) {
  if (!window.confirm("Remover o destino \"" + target.name + "\"?")) return;
  try {
    const data = await api("/api/admin/targets/" + target.id, { method: "DELETE" });
    renderTargets(data.targets);
    if (state.editingId === target.id) resetTargetForm();
    await loadSettings();
    toast("Destino removido.", "ok");
  } catch (error) {
    toast(error.message, "error");
  }
}

// ---------- Serviços ----------

function resetServiceForm() {
  state.editingServiceId = null;
  el("s-name").value = "";
  el("s-target").value = "";
  el("s-kind").value = "https";
  el("s-interval").value = "60s";
  el("s-timeout").value = "10s";
  el("s-expect").value = "200";
  el("s-enabled").value = "true";
  updateServiceHint();
  el("service-submit").textContent = "Adicionar serviço";
  el("service-cancel").hidden = true;
}

function updateServiceHint() {
  el("s-target-hint").textContent = SERVICE_HINTS[el("s-kind").value] || "";
}

function renderServices(services) {
  const body = el("services-body");
  body.replaceChildren();

  if (!services.length) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = 6;
    cell.className = "empty";
    cell.textContent = "nenhum serviço cadastrado";
    row.appendChild(cell);
    body.appendChild(row);
    return;
  }

  for (const service of services) {
    const row = document.createElement("tr");

    const name = document.createElement("td");
    name.textContent = service.name;
    row.appendChild(name);

    const target = document.createElement("td");
    target.className = "muted";
    target.textContent = service.target;
    row.appendChild(target);

    const kind = document.createElement("td");
    const tag = document.createElement("span");
    tag.className = "tag";
    tag.textContent = SERVICE_KINDS[service.kind] || service.kind;
    kind.appendChild(tag);
    row.appendChild(kind);

    const interval = document.createElement("td");
    interval.className = "muted";
    interval.textContent = service.interval;
    row.appendChild(interval);

    const enabled = document.createElement("td");
    const pill = document.createElement("span");
    pill.className = "status-pill";
    if (service.enabled) pill.dataset.online = "true";
    pill.textContent = service.enabled ? "ativo" : "pausado";
    enabled.appendChild(pill);
    row.appendChild(enabled);

    const actions = document.createElement("td");
    const wrap = document.createElement("div");
    wrap.className = "row-actions";

    const edit = document.createElement("button");
    edit.type = "button";
    edit.className = "btn btn-small";
    edit.textContent = "Editar";
    edit.addEventListener("click", () => startEditService(service));
    wrap.appendChild(edit);

    const toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "btn btn-small";
    toggle.textContent = service.enabled ? "Pausar" : "Ativar";
    toggle.addEventListener("click", () => toggleService(service));
    wrap.appendChild(toggle);

    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "btn btn-small btn-danger";
    remove.textContent = "Remover";
    remove.addEventListener("click", () => deleteService(service));
    wrap.appendChild(remove);

    actions.appendChild(wrap);
    row.appendChild(actions);
    body.appendChild(row);
  }
}

function startEditService(service) {
  state.editingServiceId = service.id;
  el("s-name").value = service.name;
  el("s-target").value = service.target;
  el("s-kind").value = service.kind;
  el("s-interval").value = service.interval;
  el("s-timeout").value = service.timeout;
  el("s-expect").value = String(service.expect_status);
  el("s-enabled").value = service.enabled ? "true" : "false";
  updateServiceHint();
  el("service-submit").textContent = "Salvar alterações";
  el("service-cancel").hidden = false;
  el("s-name").focus();
}

function readServiceForm() {
  return {
    name: el("s-name").value.trim(),
    target: el("s-target").value.trim(),
    kind: el("s-kind").value,
    interval: el("s-interval").value.trim(),
    timeout: el("s-timeout").value.trim(),
    expect_status: Number(el("s-expect").value || 0),
    enabled: el("s-enabled").value === "true",
  };
}

async function loadServices() {
  const data = await api("/api/admin/services");
  renderServices(data.services);
}

async function deleteService(service) {
  if (!window.confirm('Remover o serviço "' + service.name + '"?')) return;
  try {
    const data = await api("/api/admin/services/" + service.id, { method: "DELETE" });
    renderServices(data.services);
    if (state.editingServiceId === service.id) resetServiceForm();
    toast("Serviço removido.", "ok");
  } catch (error) {
    toast(error.message, "error");
  }
}

async function toggleService(service) {
  const payload = {
    name: service.name,
    target: service.target,
    kind: service.kind,
    interval: service.interval,
    timeout: service.timeout,
    expect_status: service.expect_status,
    enabled: !service.enabled,
  };
  try {
    const data = await api("/api/admin/services/" + service.id, { method: "PUT", body: payload });
    renderServices(data.services);
    toast(payload.enabled ? "Serviço ativado." : "Serviço pausado.", "ok");
  } catch (error) {
    toast(error.message, "error");
  }
}

// ---------- Eventos ----------

function wireEvents() {
  el("tabs").addEventListener("click", (event) => {
    const button = event.target.closest("button[data-panel]");
    if (button) selectPanel(button.dataset.panel);
  });

  el("login-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    el("login-error").textContent = "";
    el("login-submit").disabled = true;
    try {
      const session = await api("/api/admin/login", {
        method: "POST",
        body: {
          username: el("login-user").value.trim(),
          password: el("login-password").value,
        },
      });
      state.csrf = session.csrf_token;
      state.username = session.username;
      el("login-password").value = "";
      showApp();
      await loadSettings();
      await loadServices();
      selectPanel("panel-settings");
    } catch (error) {
      el("login-error").textContent = error.message;
    } finally {
      el("login-submit").disabled = false;
    }
  });

  el("btn-logout").addEventListener("click", async () => {
    try {
      await api("/api/admin/logout", { method: "POST" });
    } catch (_) {
      // Mesmo que a sessão já tenha vencido, o navegador volta ao login.
    }
    state.csrf = "";
    state.username = "";
    showLogin("");
  });

  el("settings-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const button = el("settings-submit");
    button.disabled = true;
    try {
      await api("/api/admin/settings", { method: "PUT", body: readSettingsForm() });
      await loadSettings();
      toast("Parâmetros salvos e aplicados.", "ok");
    } catch (error) {
      toast(error.message, "error");
    } finally {
      button.disabled = false;
    }
  });

  el("settings-reload").addEventListener("click", async () => {
    try {
      await loadSettings();
      toast("Parâmetros recarregados.", "ok");
    } catch (error) {
      toast(error.message, "error");
    }
  });

  el("target-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const payload = {
      name: el("t-name").value.trim(),
      address: el("t-address").value.trim(),
      kind: el("t-kind").value,
    };
    try {
      const editing = state.editingId !== null;
      let data;
      if (editing) {
        data = await api("/api/admin/targets/" + state.editingId, { method: "PUT", body: payload });
      } else {
        data = await api("/api/admin/targets", { method: "POST", body: payload });
      }
      renderTargets(data.targets);
      resetTargetForm();
      await loadSettings();
      toast(editing ? "Destino atualizado." : "Destino salvo.", "ok");
    } catch (error) {
      toast(error.message, "error");
    }
  });

  el("target-cancel").addEventListener("click", resetTargetForm);

  el("service-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const payload = readServiceForm();
    try {
      const editing = state.editingServiceId !== null;
      let data;
      if (editing) {
        data = await api("/api/admin/services/" + state.editingServiceId, { method: "PUT", body: payload });
      } else {
        data = await api("/api/admin/services", { method: "POST", body: payload });
      }
      renderServices(data.services);
      resetServiceForm();
      toast(editing ? "Serviço atualizado." : "Serviço salvo.", "ok");
    } catch (error) {
      toast(error.message, "error");
    }
  });

  el("service-cancel").addEventListener("click", resetServiceForm);
  el("s-kind").addEventListener("change", updateServiceHint);

  el("password-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const next = el("p-new").value;
    if (next !== el("p-confirm").value) {
      toast("A confirmação não corresponde à nova senha.", "error");
      return;
    }
    try {
      await api("/api/admin/password", {
        method: "POST",
        body: {
          current_password: el("p-current").value,
          new_password: next,
        },
      });
      el("p-current").value = "";
      el("p-new").value = "";
      el("p-confirm").value = "";
      toast("Senha alterada.", "ok");
    } catch (error) {
      toast(error.message, "error");
    }
  });
}

// ---------- Inicialização ----------

async function init() {
  wireEvents();
  resetServiceForm();
  el("login-view").hidden = true;
  el("app-view").hidden = true;
  await loadPublicBranding();

  try {
    const session = await api("/api/admin/session");
    state.csrf = session.csrf_token;
    state.username = session.username;
    showApp();
    await loadSettings();
    await loadServices();
    selectPanel("panel-settings");
  } catch (error) {
    if (error.status === 401) {
      showLogin("");
    } else {
      showLogin(error.message);
    }
  }
}

init();
