const IS_FIREFOX = typeof browser !== "undefined";
const api = IS_FIREFOX ? browser : chrome;

function sendMsg(payload) {
  if (IS_FIREFOX) {
    return api.runtime.sendMessage(payload);
  }
  return new Promise((resolve) => {
    api.runtime.sendMessage(payload, (resp) => resolve(resp));
  });
}

let state = {
  connected: false,
  tabId: -1,
  pageUrl: "",
  kind: "all",
  items: []
};

function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 10 ? 0 : 1)} ${units[i]}`;
}

function renderList() {
  const container = document.getElementById("resourceList");
  const filtered = state.items.filter((it) => {
    if (state.kind === "all") return true;
    if (state.kind === "archive") return it.kind === "archive" || it.kind === "document";
    return it.kind === state.kind;
  });

  if (filtered.length === 0) {
    container.innerHTML = `<div class="empty">No matching resources detected on this tab yet. Play a video or reload the page to sniff streams and files.</div>`;
    return;
  }

  container.innerHTML = "";
  for (const item of filtered) {
    const row = document.createElement("div");
    row.className = "item";

    const info = document.createElement("div");
    info.className = "item-info";

    const name = document.createElement("div");
    name.className = "item-name";
    name.textContent = item.file_name || item.url;
    name.title = item.url;

    const meta = document.createElement("div");
    meta.className = "item-meta";
    const tag = document.createElement("span");
    tag.className = `kind-tag kind-${item.kind || "other"}`;
    tag.textContent = item.kind || "file";
    meta.appendChild(tag);

    const sz = formatBytes(item.size_bytes);
    if (sz) {
      const szSpan = document.createElement("span");
      szSpan.textContent = sz;
      meta.appendChild(szSpan);
    }
    if (item.mime_type) {
      const mSpan = document.createElement("span");
      mSpan.textContent = item.mime_type;
      meta.appendChild(mSpan);
    }

    info.appendChild(name);
    info.appendChild(meta);

    const actions = document.createElement("div");
    actions.className = "item-actions";

    const dlBtn = document.createElement("button");
    dlBtn.className = "btn btn-primary btn-sm";
    dlBtn.textContent = "Grab";
    dlBtn.addEventListener("click", async () => {
      dlBtn.textContent = "...";
      const resp = await sendMsg({ type: "download_item", item });
      dlBtn.textContent = resp && resp.ok ? "Queued" : "Retry";
    });

    const cpBtn = document.createElement("button");
    cpBtn.className = "btn btn-ghost btn-sm";
    cpBtn.textContent = "Copy";
    cpBtn.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(item.url);
        cpBtn.textContent = "Copied";
        setTimeout(() => { cpBtn.textContent = "Copy"; }, 1200);
      } catch (_) {}
    });

    actions.appendChild(dlBtn);
    actions.appendChild(cpBtn);

    row.appendChild(info);
    row.appendChild(actions);
    container.appendChild(row);
  }
}

async function init() {
  const resp = await sendMsg({ type: "popup_init" });
  if (resp && resp.ok) {
    state.connected = resp.connected;
    state.tabId = resp.tabId;
    state.pageUrl = resp.pageUrl;
    state.items = resp.items || [];

    const badge = document.getElementById("statusBadge");
    const statusText = document.getElementById("statusText");
    if (resp.connected) {
      badge.textContent = "CONNECTED";
      badge.className = "badge badge-ok";
      const act = resp.status?.active_tasks || 0;
      statusText.textContent = `v${resp.status?.version || ""} · ${act} active`;
    } else {
      badge.textContent = "OFFLINE";
      badge.className = "badge badge-warn";
      statusText.textContent = "Start Siphon & register host";
    }

    const permBanner = document.getElementById("permBanner");
    if (resp.hasHostPerm === false && permBanner) {
      permBanner.classList.remove("hidden");
    }

    document.getElementById("toggleIntercept").checked = Boolean(resp.config?.auto_intercept);
    document.getElementById("toggleSniff").checked = Boolean(resp.config?.stream_sniff);
    renderList();
  }

  const grantBtn = document.getElementById("grantPermBtn");
  if (grantBtn) {
    grantBtn.addEventListener("click", async () => {
      try {
        const granted = await api.permissions.request({ origins: ["<all_urls>"] });
        if (granted) {
          document.getElementById("permBanner").classList.add("hidden");
        }
      } catch (_) {}
    });
  }

  document.getElementById("toggleIntercept").addEventListener("change", (e) => {
    sendMsg({ type: "update_config", config: { auto_intercept: e.target.checked } });
  });
  document.getElementById("toggleSniff").addEventListener("change", (e) => {
    sendMsg({ type: "update_config", config: { stream_sniff: e.target.checked } });
  });

  document.querySelectorAll(".pill").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll(".pill").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      state.kind = btn.dataset.kind || "all";
      renderList();
    });
  });

  document.getElementById("downloadAllBtn").addEventListener("click", async () => {
    const btn = document.getElementById("downloadAllBtn");
    const r = await sendMsg({ type: "download_all", tabId: state.tabId, kind: state.kind });
    btn.textContent = r && r.ok ? `Queued (${r.submitted || 0})` : "Offline";
    setTimeout(() => { btn.textContent = "Download All"; }, 1800);
  });

  document.getElementById("mirrorBtn").addEventListener("click", async () => {
    if (!state.pageUrl) return;
    const btn = document.getElementById("mirrorBtn");
    const r = await sendMsg({ type: "mirror_page", url: state.pageUrl });
    btn.textContent = r && r.ok ? "Mirroring" : "Offline";
    setTimeout(() => { btn.textContent = "Mirror Page"; }, 1800);
  });

  document.getElementById("clearBtn").addEventListener("click", async () => {
    await sendMsg({ type: "clear_tab", tabId: state.tabId });
    state.items = [];
    renderList();
  });

  document.getElementById("openBtn").addEventListener("click", () => {
    sendMsg({ type: "open_siphon" });
  });
}

document.addEventListener("DOMContentLoaded", init);
