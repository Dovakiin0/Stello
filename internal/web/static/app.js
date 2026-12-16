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

// --- 2FA (TOTP) ---

let totpSetupToken = "";

function showMFAError(id, msg) {
  const el = document.getElementById(id);
  if (!el) return;
  if (!msg) {
    el.classList.add("hidden");
    el.textContent = "";
    return;
  }
  el.textContent = msg;
  el.classList.remove("hidden");
}

async function beginTOTPSetup() {
  showMFAError("totp-err", "");
  try {
    const res = await fetch("/settings/2fa/begin", { method: "POST" });
    const data = await res.json();
    if (!res.ok) {
      showMFAError("totp-err", data.error || "Failed to start 2FA setup.");
      return;
    }
    totpSetupToken = data.setup_token || "";
    const img = document.getElementById("totp-qr-img");
    const sec = document.getElementById("totp-secret-code");
    if (img) img.src = data.qr_data_url || "";
    if (sec) sec.textContent = data.secret || "";
    document.getElementById("totp-start-wrap")?.classList.add("hidden");
    document.getElementById("totp-setup-box")?.classList.remove("hidden");
    document.getElementById("totp-verify-code")?.focus();
  } catch (_) {
    showMFAError("totp-err", "Network error starting 2FA setup.");
  }
}

function cancelTOTPSetup() {
  totpSetupToken = "";
  document.getElementById("totp-setup-box")?.classList.add("hidden");
  document.getElementById("totp-start-wrap")?.classList.remove("hidden");
  showMFAError("totp-err", "");
}

async function confirmTOTPSetup() {
  showMFAError("totp-err", "");
  const code = document.getElementById("totp-verify-code")?.value || "";
  try {
    const res = await fetch("/settings/2fa/confirm", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ setup_token: totpSetupToken, code }),
    });
    const data = await res.json();
    if (!res.ok) {
      if (data.setup_token) totpSetupToken = data.setup_token;
      showMFAError("totp-err", data.error || "Invalid verification code.");
      return;
    }
    document.getElementById("totp-setup-box")?.classList.add("hidden");
    showRecoveryCodes(data.recovery_codes || []);
  } catch (_) {
    showMFAError("totp-err", "Network error confirming 2FA.");
  }
}

async function regenRecoveryCodes() {
  showMFAError("totp-err", "");
  const pw = document.getElementById("regen-recovery-pw")?.value || "";
  try {
    const res = await fetch("/settings/2fa/recovery", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ current_password: pw }),
    });
    const data = await res.json();
    if (!res.ok) {
      showMFAError("totp-err", data.error || "Failed to regenerate recovery codes.");
      return;
    }
    showRecoveryCodes(data.recovery_codes || []);
  } catch (_) {
    showMFAError("totp-err", "Network error regenerating recovery codes.");
  }
}

function showRecoveryCodes(codes) {
  const box = document.getElementById("recovery-codes-box");
  const pre = document.getElementById("recovery-codes-pre");
  if (pre) pre.textContent = codes.join("\n");
  if (box) box.classList.remove("hidden");
}

function copyRecoveryCodes(btn) {
  const pre = document.getElementById("recovery-codes-pre");
  if (pre) copyText(pre.textContent, btn);
}

// --- Passkeys (WebAuthn) ---

function b64urlToBuf(s) {
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  const b64 = (s + pad).replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return bytes.buffer;
}

function bufToB64url(buf) {
  const bytes = new Uint8Array(buf);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

async function registerPasskey() {
  showMFAError("passkey-err", "");
  if (!window.PublicKeyCredential || !window.isSecureContext) {
    showMFAError("passkey-err", "Passkeys require HTTPS or localhost.");
    return;
  }
  const name = (document.getElementById("passkey-name-input")?.value || "").trim() || "Passkey";
  try {
    const beginRes = await fetch("/settings/passkeys/begin", { method: "POST" });
    const opts = await beginRes.json();
    if (!beginRes.ok) {
      showMFAError("passkey-err", opts.error || "Failed to start passkey registration.");
      return;
    }
    const pk = opts.publicKey;
    pk.challenge = b64urlToBuf(pk.challenge);
    pk.user.id = b64urlToBuf(pk.user.id);
    if (Array.isArray(pk.excludeCredentials)) {
      pk.excludeCredentials = pk.excludeCredentials.map((c) => ({ ...c, id: b64urlToBuf(c.id) }));
    }
    const cred = await navigator.credentials.create({ publicKey: pk });
    const payload = {
      id: cred.id,
      rawId: bufToB64url(cred.rawId),
      type: cred.type,
      authenticatorAttachment: cred.authenticatorAttachment || undefined,
      response: {
        clientDataJSON: bufToB64url(cred.response.clientDataJSON),
        attestationObject: bufToB64url(cred.response.attestationObject),
        transports: typeof cred.response.getTransports === "function" ? cred.response.getTransports() : undefined,
      },
    };
    const finRes = await fetch("/settings/passkeys/finish?name=" + encodeURIComponent(name), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const finData = await finRes.json();
    if (!finRes.ok) {
      showMFAError("passkey-err", finData.error || "Passkey registration failed.");
      return;
    }
    window.location.reload();
  } catch (err) {
    if (err && err.name === "NotAllowedError") {
      showMFAError("passkey-err", "Passkey registration was cancelled.");
    } else {
      showMFAError("passkey-err", (err && err.message) || "Passkey registration failed.");
    }
  }
}

async function loginWithPasskey() {
  showMFAError("passkey-login-err", "");
  if (!window.PublicKeyCredential || !window.isSecureContext) {
    showMFAError("passkey-login-err", "Passkeys require HTTPS or localhost.");
    return;
  }
  try {
    const beginRes = await fetch("/login/passkey/begin", { method: "POST" });
    const opts = await beginRes.json();
    if (!beginRes.ok) {
      showMFAError("passkey-login-err", opts.error || "Failed to start passkey sign-in.");
      return;
    }
    const pk = opts.publicKey;
    pk.challenge = b64urlToBuf(pk.challenge);
    if (Array.isArray(pk.allowCredentials)) {
      pk.allowCredentials = pk.allowCredentials.map((c) => ({ ...c, id: b64urlToBuf(c.id) }));
    }
    const cred = await navigator.credentials.get({ publicKey: pk });
    const payload = {
      id: cred.id,
      rawId: bufToB64url(cred.rawId),
      type: cred.type,
      authenticatorAttachment: cred.authenticatorAttachment || undefined,
      response: {
        clientDataJSON: bufToB64url(cred.response.clientDataJSON),
        authenticatorData: bufToB64url(cred.response.authenticatorData),
        signature: bufToB64url(cred.response.signature),
        userHandle: cred.response.userHandle ? bufToB64url(cred.response.userHandle) : undefined,
      },
    };
    const finRes = await fetch("/login/passkey/finish", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const finData = await finRes.json();
    if (!finRes.ok) {
      showMFAError("passkey-login-err", finData.error || "Passkey sign-in failed.");
      return;
    }
    window.location.href = finData.redirect || "/";
  } catch (err) {
    if (err && err.name === "NotAllowedError") {
      showMFAError("passkey-login-err", "Passkey sign-in was cancelled.");
    } else {
      showMFAError("passkey-login-err", (err && err.message) || "Passkey sign-in failed.");
    }
  }
}

document.addEventListener("DOMContentLoaded", () => {
  if (!window.PublicKeyCredential || !window.isSecureContext) {
    const loginBtn = document.getElementById("passkey-login-btn");
    const note = document.getElementById("passkey-insecure-note");
    if (loginBtn) loginBtn.disabled = true;
    if (note) note.classList.remove("hidden");
  }
});
