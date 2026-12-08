function openModal(id) {
  const el = document.getElementById(id);
  if (el && el.showModal) el.showModal();
}

function closeModal(id) {
  const el = document.getElementById(id);
  if (el && el.close) el.close();
}

function toggleSidebar() {
  const root = document.documentElement;
  const collapsed = root.dataset.sidebar === "collapsed";
  if (collapsed) {
    delete root.dataset.sidebar;
    try { localStorage.setItem("stello_sidebar", "expanded"); } catch (_) {}
  } else {
    root.dataset.sidebar = "collapsed";
    try { localStorage.setItem("stello_sidebar", "collapsed"); } catch (_) {}
  }
  const btn = document.getElementById("sidebar-toggle");
  if (btn) btn.setAttribute("aria-expanded", collapsed ? "true" : "false");
}

function toggleMobileSidebar() {
  const open = document.body.classList.toggle("mobile-nav-open");
  const btn = document.getElementById("mobile-menu-btn");
  if (btn) btn.setAttribute("aria-expanded", open ? "true" : "false");
}

function closeMobileSidebar() {
  document.body.classList.remove("mobile-nav-open");
  const btn = document.getElementById("mobile-menu-btn");
  if (btn) btn.setAttribute("aria-expanded", "false");
}

function dismissSecretsGuide() {
  const el = document.getElementById("secrets-guide");
  if (el) el.classList.add("hidden");
  try { localStorage.setItem("stello_guide_dismissed", "1"); } catch (_) {}
}

function prefillSecretKey(name) {
  const k = document.getElementById("secret-key-input");
  const v = document.getElementById("secret-val-input");
  if (k) k.value = name;
  if (v) v.focus();
}

let cachedWebhookSecret = null;

async function fetchWebhookSecret() {
  if (cachedWebhookSecret !== null) return cachedWebhookSecret;
  const res = await fetch("/api/repo/webhook-secret");
  if (!res.ok) throw new Error("Failed to load webhook secret");
  const data = await res.json();
  cachedWebhookSecret = data.secret || "";
  return cachedWebhookSecret;
}

async function toggleWebhookSecret(btn) {
  const el = document.getElementById("wh-secret-val");
  if (!el) return;
  if (btn.dataset.revealed === "1") {
    el.textContent = "••••••••••••";
    btn.textContent = "Reveal";
    btn.dataset.revealed = "0";
  } else {
    try {
      el.textContent = await fetchWebhookSecret();
      btn.textContent = "Hide";
      btn.dataset.revealed = "1";
    } catch (_) {
      btn.textContent = "Error";
    }
  }
}

async function copyWebhookSecret(btn) {
  try {
    const sec = await fetchWebhookSecret();
    copyText(sec, btn);
  } catch (_) {
    btn.textContent = "Error";
  }
}

let appStatusFilter = "all";

function filterApps() {
  const grid = document.getElementById("app-grid");
  if (!grid) return;

  const input = document.getElementById("app-search");
  const clearBtn = document.getElementById("app-search-clear");
  const kbd = document.getElementById("app-search-kbd");
  const sortSel = document.getElementById("app-sort");
  const countEl = document.getElementById("app-filter-count");
  const emptyEl = document.getElementById("app-empty-filter");

  const query = (input?.value || "").trim().toLowerCase();
  if (clearBtn) clearBtn.classList.toggle("hidden", query === "");
  if (kbd) kbd.classList.toggle("hidden", query !== "");

  const cards = Array.from(grid.querySelectorAll(".app-card"));
  const sortMode = sortSel?.value || "name";
  const rank = { failed: 0, out_of_sync: 1, syncing: 2, synced: 3 };

  cards.sort((a, b) => {
    const an = a.dataset.name || "";
    const bn = b.dataset.name || "";
    if (sortMode === "attention") {
      const ra = rank[a.dataset.status] ?? 4;
      const rb = rank[b.dataset.status] ?? 4;
      if (ra !== rb) return ra - rb;
    } else if (sortMode === "synced") {
      const sa = Number(a.dataset.synced || 0);
      const sb = Number(b.dataset.synced || 0);
      if (sa !== sb) return sb - sa;
    }
    return an.localeCompare(bn, undefined, { sensitivity: "base" });
  });

  let visible = 0;
  for (const card of cards) {
    grid.appendChild(card);
    const hay = (card.dataset.search || "").toLowerCase();
    const st = card.dataset.status || "";
    const match = (query === "" || hay.includes(query)) && (appStatusFilter === "all" || st === appStatusFilter);
    card.classList.toggle("hidden", !match);
    if (match) visible++;
  }

  const filtered = query !== "" || appStatusFilter !== "all";
  if (countEl) {
    countEl.textContent = filtered ? `${visible} / ${cards.length}` : "";
  }
  if (emptyEl) {
    emptyEl.classList.toggle("hidden", visible > 0 || cards.length === 0);
  }
}

function setAppStatusFilter(status) {
  appStatusFilter = status || "all";
  document.querySelectorAll(".filter-pill").forEach((pill) => {
    pill.classList.toggle("active", pill.dataset.statusFilter === appStatusFilter);
  });
  filterApps();
}

function clearAppSearch() {
  const input = document.getElementById("app-search");
  if (!input) return;
  input.value = "";
  input.focus();
  filterApps();
}

function resetAppFilters() {
  const input = document.getElementById("app-search");
  const sortSel = document.getElementById("app-sort");
  if (input) input.value = "";
  if (sortSel) sortSel.value = "name";
  setAppStatusFilter("all");
}

function filterSecretsTable() {
  const input = document.getElementById("secret-search");
  const clearBtn = document.getElementById("secret-search-clear");
  const countEl = document.getElementById("secret-filter-count");
  const rows = Array.from(document.querySelectorAll("#secrets-table-view tbody tr[data-secret-key]"));
  if (!input || rows.length === 0) return;

  const query = input.value.trim().toLowerCase();
  if (clearBtn) clearBtn.classList.toggle("hidden", query === "");

  let visible = 0;
  for (const row of rows) {
    const key = (row.dataset.secretKey || "").toLowerCase();
    const match = query === "" || key.includes(query);
    row.classList.toggle("hidden", !match);
    if (match) visible++;
  }
  if (countEl) {
    countEl.textContent = query ? `${visible} / ${rows.length}` : "";
  }
}

function clearSecretSearch() {
  const input = document.getElementById("secret-search");
  if (!input) return;
  input.value = "";
  input.focus();
  filterSecretsTable();
}

document.addEventListener("keydown", (e) => {
  if (e.key === "/" && !e.metaKey && !e.ctrlKey && !e.altKey) {
    const ae = document.activeElement;
    const tag = ae?.tagName;
    if (tag !== "INPUT" && tag !== "TEXTAREA" && tag !== "SELECT" && !ae?.isContentEditable) {
      const target = document.getElementById("app-search") || document.getElementById("secret-search");
      if (target) {
        e.preventDefault();
        target.focus();
        target.select?.();
      }
    }
    return;
  }
  if (e.key === "Escape") {
    const ae = document.activeElement;
    if (ae?.id === "app-search") {
      if (ae.value) clearAppSearch();
      else ae.blur();
      return;
    }
    if (ae?.id === "secret-search") {
      if (ae.value) clearSecretSearch();
      else ae.blur();
      return;
    }
    closeMobileSidebar();
  }
});

document.addEventListener("DOMContentLoaded", () => {
  const btn = document.getElementById("sidebar-toggle");
  if (btn) {
    btn.setAttribute("aria-expanded", document.documentElement.dataset.sidebar === "collapsed" ? "false" : "true");
  }

  const appSearch = document.getElementById("app-search");
  if (appSearch) {
    appSearch.addEventListener("input", filterApps);
    filterApps();
  }

  const routeBaseSel = document.getElementById("route-base-sel");
  if (routeBaseSel) onRouteBaseDomainChange(routeBaseSel);

  const guide = document.getElementById("secrets-guide");
  if (guide && guide.dataset.explicit !== "1") {
    try {
      if (localStorage.getItem("stello_guide_dismissed") === "1") {
        guide.classList.add("hidden");
      }
    } catch (_) {}
  }

  // Live health polling on dashboard grid
  const grid = document.querySelector("[data-health-poll='true']");
  if (grid) {
    const refreshHealth = async () => {
      try {
        const res = await fetch("/api/projects/health");
        if (!res.ok) return;
        const data = await res.json();
        let statusChanged = false;
        for (const [id, info] of Object.entries(data)) {
          const card = grid.querySelector(`[data-project-id="${id}"]`);
          if (!card) continue;
          const hp = card.querySelector("[data-role='health-pill']");
          if (hp) {
            hp.className = `pill pill-${info.health}`;
            hp.textContent = info.health + (info.containers ? ` (${info.containers})` : "");
          }
          const sp = card.querySelector("[data-role='sync-pill']");
          if (sp) {
            sp.className = `pill pill-${info.sync_status}`;
            const labels = { synced: "Synced", out_of_sync: "OutOfSync", syncing: "Syncing", failed: "Failed" };
            sp.textContent = labels[info.sync_status] || info.sync_status;
          }
          if (card.dataset.status !== info.sync_status) {
            card.dataset.status = info.sync_status;
            statusChanged = true;
          }
        }
        if (statusChanged || document.getElementById("app-sort")?.value === "attention") {
          filterApps();
        }
      } catch (_) {}
    };
    refreshHealth();
    setInterval(refreshHealth, 8000);
  }

  // Live SSE deployment log viewer
  const term = document.getElementById("deploy-log-term");
  const sseUrl = term?.dataset.sseUrl;
  if (term && sseUrl) {
    term.textContent = "";
    const es = new EventSource(sseUrl);
    es.addEventListener("log", (ev) => {
      term.textContent += ev.data;
      term.scrollTop = term.scrollHeight;
    });
    es.addEventListener("done", (ev) => {
      const pill = document.getElementById("dep-live-pill");
      if (pill) {
        pill.textContent = ev.data;
        pill.className = `pill pill-${ev.data === "succeeded" ? "healthy" : "failed"}`;
      }
      es.close();
    });
    es.onerror = () => {
      es.close();
    };
  }
});

function toggleRepoAuth(sel, targetId) {
  const el = document.getElementById(targetId);
  if (!el) return;
  el.classList.toggle("hidden", sel.value === "none");
}

function toggleRepoSyncMode(mode, prefix) {
  const pollEl = document.getElementById(`${prefix}-poll-wrap`);
  const whEl = document.getElementById(`${prefix}-wh-wrap`);
  const isWebhook = mode === "webhook";
  if (pollEl) pollEl.classList.toggle("hidden", isWebhook);
  if (whEl) whEl.classList.toggle("hidden", !isWebhook);
}

function switchNotifyFields(val) {
  document.querySelectorAll(".notify-group").forEach((g) => g.classList.add("hidden"));
  const active = document.getElementById("notify-fields-" + val);
  if (active) active.classList.remove("hidden");
}

async function revealSecret(projId, secId, btn) {
  const cell = document.getElementById(`sec-val-${secId}`);
  if (!cell) return;
  if (btn.dataset.revealed === "1") {
    cell.textContent = "••••••••••••";
    btn.textContent = "Reveal";
    btn.dataset.revealed = "0";
    return;
  }
  const res = await fetch(`/api/projects/${projId}/secrets/${secId}/reveal`);
  if (!res.ok) return;
  const data = await res.json();
  cell.textContent = data.value;
  btn.textContent = "Hide";
  btn.dataset.revealed = "1";
}

async function copySecret(projId, secId, btn) {
  try {
    const res = await fetch(`/api/projects/${projId}/secrets/${secId}/reveal`);
    if (!res.ok) return;
    const data = await res.json();
    await navigator.clipboard?.writeText(data.value);
    const orig = btn.textContent;
    btn.textContent = "Copied";
    setTimeout(() => { btn.textContent = orig; }, 1500);
  } catch (_) {}
}

async function toggleSecretsJSON(isJSON, projId) {
  const tableView = document.getElementById("secrets-table-view");
  const tableForm = document.getElementById("secrets-table-head-form");
  const jsonView = document.getElementById("secrets-json-view");
  if (!tableView || !jsonView) return;

  tableView.classList.toggle("hidden", isJSON);
  if (tableForm) tableForm.classList.toggle("hidden", isJSON);
  jsonView.classList.toggle("hidden", !isJSON);

  if (isJSON) {
    const editor = document.getElementById("secrets-json-editor");
    const status = document.getElementById("json-status");
    if (editor && editor.dataset.dirty !== "1") {
      editor.value = "Loading…";
      try {
        const res = await fetch(`/api/projects/${projId}/secrets/json`, { cache: "no-store" });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const data = await res.json();
        editor.value = JSON.stringify(data, null, 2);
        if (status) { status.textContent = ""; status.className = "small muted"; }
      } catch (err) {
        editor.value = "{}";
        if (status) { status.textContent = "Failed to load secrets JSON."; status.className = "small json-err"; }
      }
    }
  }
}

function formatSecretsJSON() {
  const editor = document.getElementById("secrets-json-editor");
  const status = document.getElementById("json-status");
  if (!editor) return;
  try {
    const parsed = JSON.parse(editor.value);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("Top-level value must be a JSON object {}");
    }
    editor.value = JSON.stringify(parsed, null, 2);
    if (status) {
      status.textContent = "Valid JSON.";
      status.className = "small json-ok";
    }
  } catch (err) {
    if (status) {
      status.textContent = err.message;
      status.className = "small json-err";
    }
  }
}

function validateSecretsJSONForm() {
  const editor = document.getElementById("secrets-json-editor");
  const status = document.getElementById("json-status");
  if (!editor) return true;
  try {
    const parsed = JSON.parse(editor.value);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("Top-level value must be a JSON object {}");
    }
    for (const [k, v] of Object.entries(parsed)) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(k)) {
        throw new Error(`Invalid secret key "${k}"`);
      }
      if (v === null || typeof v === "object") {
        throw new Error(`Value for "${k}" must be a string, number, or boolean`);
      }
    }
    return true;
  } catch (err) {
    if (status) {
      status.textContent = err.message;
      status.className = "small json-err";
    }
    return false;
  }
}

let activeLogTarget = null;

async function viewServiceLogs(projId, svc) {
  activeLogTarget = { projId, svc };
  const box = document.getElementById("svc-logs-box");
  const title = document.getElementById("svc-logs-title");
  const pre = document.getElementById("svc-logs-pre");
  if (!box || !pre) return;
  box.classList.remove("hidden");
  title.textContent = `Logs — ${svc}`;
  pre.textContent = "Loading…";
  try {
    const res = await fetch(`/projects/${projId}/services/${encodeURIComponent(svc)}/logs`);
    const data = await res.json();
    pre.textContent = data.logs || data.error || "(no logs)";
  } catch (err) {
    pre.textContent = "Failed to load logs.";
  }
}

function refreshServiceLogs() {
  if (activeLogTarget) {
    viewServiceLogs(activeLogTarget.projId, activeLogTarget.svc);
  }
}

function copyElementText(id, btn) {
  const el = document.getElementById(id);
  if (!el) return;
  copyText(el.textContent || "", btn);
}

async function viewIngressLogs() {
  const box = document.getElementById("ingress-logs-box");
  const pre = document.getElementById("ingress-logs-pre");
  if (!box || !pre) return;
  box.classList.remove("hidden");
  pre.textContent = "Loading…";
  try {
    const res = await fetch("/settings/ingress/logs", { cache: "no-store" });
    const data = await res.json();
    pre.textContent = data.logs || data.error || "(no logs yet — container may not be started)";
  } catch (err) {
    pre.textContent = "Failed to load Caddy logs.";
  }
}

function openEditRouteModal(btn) {
  const form = document.getElementById("edit-route-form");
  if (!form || !btn) return;
  const projId = form.dataset.projectId;
  const routeId = btn.dataset.routeId;
  form.action = `/projects/${projId}/routes/${routeId}/update`;
  const dom = document.getElementById("edit-route-domain");
  const svc = document.getElementById("edit-route-service");
  const port = document.getElementById("edit-route-port");
  const dir = document.getElementById("edit-route-directives");
  const cfWrap = document.getElementById("edit-route-cf-wrap");
  const cfProxied = document.getElementById("edit-route-cf-proxied");
  if (dom) dom.value = btn.dataset.domain || "";
  if (svc) svc.value = btn.dataset.service || "";
  if (port) port.value = btn.dataset.port || "";
  if (dir) dir.value = btn.dataset.directives || "";
  if (cfWrap) cfWrap.classList.toggle("hidden", btn.dataset.cfManaged !== "1");
  if (cfProxied) cfProxied.checked = btn.dataset.cfProxied === "1";
  openModal("edit-route-modal");
}

function toggleBaseDomainProvider(sel) {
  const cfWrap = document.getElementById("cf-zone-fields");
  if (!cfWrap) return;
  cfWrap.classList.toggle("hidden", sel.value !== "cloudflare");
}

function onRouteBaseDomainChange(sel) {
  const subWrap = document.getElementById("route-subdomain-wrap");
  const subInput = document.getElementById("route-subdomain-input");
  const customInput = document.getElementById("route-custom-domain");
  const autoDns = document.getElementById("route-auto-dns-wrap");
  const cfProxied = document.getElementById("route-cf-proxied");
  const isCustom = sel.value === "0";
  const opt = sel.options?.[sel.selectedIndex];
  const isCF = opt?.dataset?.provider === "cloudflare";

  if (subInput) subInput.classList.toggle("hidden", isCustom);
  const dot = subWrap?.querySelector(".subdomain-dot");
  if (dot) dot.classList.toggle("hidden", isCustom);

  if (customInput) {
    customInput.classList.toggle("hidden", !isCustom);
    customInput.required = isCustom;
  }
  if (autoDns) {
    autoDns.classList.toggle("hidden", isCustom || !isCF);
  }
  if (cfProxied && !isCustom && isCF) {
    cfProxied.checked = opt?.dataset?.proxied === "1";
  }
}

function copyText(text, btn) {
  navigator.clipboard?.writeText(text).then(() => {
    const orig = btn.textContent;
    btn.textContent = "Copied";
    setTimeout(() => { btn.textContent = orig; }, 1500);
  });
}
