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

function toggleWebhookSecret(btn) {
  const el = document.getElementById("wh-secret-val");
  if (!el) return;
  if (btn.dataset.revealed === "1") {
    el.textContent = "••••••••••••";
    btn.textContent = "Reveal";
    btn.dataset.revealed = "0";
  } else {
    el.textContent = el.dataset.secret || "";
    btn.textContent = "Hide";
    btn.dataset.revealed = "1";
  }
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") closeMobileSidebar();
});

document.addEventListener("DOMContentLoaded", () => {
  const btn = document.getElementById("sidebar-toggle");
  if (btn) {
    btn.setAttribute("aria-expanded", document.documentElement.dataset.sidebar === "collapsed" ? "false" : "true");
  }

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

async function setSecretsView(mode, projId) {
  const tableView = document.getElementById("secrets-table-view");
  const tableForm = document.getElementById("secrets-table-head-form");
  const jsonView = document.getElementById("secrets-json-view");
  const btnTable = document.getElementById("seg-btn-table");
  const btnJson = document.getElementById("seg-btn-json");
  if (!tableView || !jsonView) return;

  const isJSON = mode === "json";
  tableView.classList.toggle("hidden", isJSON);
  if (tableForm) tableForm.classList.toggle("hidden", isJSON);
  jsonView.classList.toggle("hidden", !isJSON);
  if (btnTable) btnTable.classList.toggle("active", !isJSON);
  if (btnJson) btnJson.classList.toggle("active", isJSON);

  if (isJSON) {
    const editor = document.getElementById("secrets-json-editor");
    const status = document.getElementById("json-status");
    if (editor && editor.dataset.loaded !== "1") {
      editor.value = "Loading…";
      try {
        const res = await fetch(`/api/projects/${projId}/secrets/json`);
        const data = await res.json();
        editor.value = JSON.stringify(data, null, 2);
        editor.dataset.loaded = "1";
        if (status) { status.textContent = ""; status.className = "small muted"; }
      } catch (_) {
        editor.value = "{}";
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

async function viewServiceLogs(projId, svc) {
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

function copyText(text, btn) {
  navigator.clipboard?.writeText(text).then(() => {
    const orig = btn.textContent;
    btn.textContent = "Copied";
    setTimeout(() => { btn.textContent = orig; }, 1500);
  });
}
