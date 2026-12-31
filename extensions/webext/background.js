// Siphon cross-browser WebExtension background script (Chrome MV3 service worker + Firefox MV3 event page).
// Handles browser download interception, webpage media/resource sniffing,
// authenticated cookie/header handoff, and Native Messaging with io.github.scriptk1d.siphon.

const IS_FIREFOX = typeof browser !== "undefined";
const api = IS_FIREFOX ? browser : chrome;
const NATIVE_HOST_ID = "io.github.scriptk1d.siphon";
const MAX_ITEMS_PER_TAB = 80;

const DEFAULT_CONFIG = {
  auto_intercept: true,
  stream_sniff: true,
  min_intercept_bytes: 1024 * 1024
};

let config = { ...DEFAULT_CONFIG };
let bridgeConnected = false;
const tabResources = new Map(); // tabId -> Map<url, ResourceItem>
const bypassedUrls = new Set();

async function sendNative(msg) {
  try {
    if (IS_FIREFOX) {
      const resp = await api.runtime.sendNativeMessage(NATIVE_HOST_ID, msg);
      bridgeConnected = Boolean(resp && resp.ok);
      return resp || { ok: false, error: "Siphon unreachable" };
    }
    return await new Promise((resolve) => {
      api.runtime.sendNativeMessage(NATIVE_HOST_ID, msg, (resp) => {
        if (api.runtime.lastError || !resp) {
          bridgeConnected = false;
          resolve({ ok: false, error: api.runtime.lastError?.message || "Siphon unreachable" });
          return;
        }
        bridgeConnected = Boolean(resp.ok);
        resolve(resp);
      });
    });
  } catch (err) {
    bridgeConnected = false;
    return { ok: false, error: String(err) };
  }
}

async function loadLocalConfig() {
  try {
    const stored = await api.storage.local.get(["siphonConfig"]);
    if (stored && stored.siphonConfig) {
      config = { ...DEFAULT_CONFIG, ...stored.siphonConfig };
    }
  } catch (_) {}
}

async function syncConfigFromSiphon() {
  await loadLocalConfig();
  const resp = await sendNative({ action: "get_config" });
  if (resp && resp.ok && resp.config) {
    config = { ...DEFAULT_CONFIG, ...resp.config };
    try {
      await api.storage.local.set({ siphonConfig: config });
    } catch (_) {}
  }
}

async function saveConfig(next) {
  config = { ...config, ...next };
  try {
    await api.storage.local.set({ siphonConfig: config });
  } catch (_) {}
  await sendNative({
    action: "set_config",
    auto_intercept: Boolean(config.auto_intercept),
    stream_sniff: Boolean(config.stream_sniff),
    min_intercept_bytes: Number(config.min_intercept_bytes || 0)
  });
}

async function getCookieHeader(rawUrl) {
  try {
    const list = await api.cookies.getAll({ url: rawUrl });
    if (!list || list.length === 0) return "";
    return list.map((c) => `${c.name}=${c.value}`).join("; ");
  } catch (_) {
    return "";
  }
}

function inferFilenameFromUrl(rawUrl, fallback) {
  if (fallback && fallback.trim()) return fallback.trim();
  try {
    const u = new URL(rawUrl);
    const seg = u.pathname.split("/").filter(Boolean).pop() || "";
    const decoded = decodeURIComponent(seg);
    if (decoded) return decoded;
  } catch (_) {}
  return "download";
}

function classifyResource(rawUrl, contentType) {
  const lowerUrl = (rawUrl || "").toLowerCase().split("?")[0].split("#")[0];
  const ct = (contentType || "").toLowerCase().split(";")[0].trim();

  if (
    lowerUrl.endsWith(".m3u8") ||
    lowerUrl.endsWith(".mpd") ||
    ct === "application/vnd.apple.mpegurl" ||
    ct === "application/x-mpegurl" ||
    ct === "application/dash+xml"
  ) {
    return "stream";
  }
  if (
    /\.(mp4|webm|mkv|mov|m4v|flv|avi|wmv|ts)$/.test(lowerUrl) ||
    ct.startsWith("video/")
  ) {
    return "video";
  }
  if (
    /\.(mp3|flac|aac|ogg|opus|wav|m4a)$/.test(lowerUrl) ||
    ct.startsWith("audio/")
  ) {
    return "audio";
  }
  if (/\.(zip|tar\.gz|tgz|tar\.zst|tar\.xz|7z|rar|iso|dmg|deb|rpm|exe|msi|appimage|apk)$/.test(lowerUrl)) {
    return "archive";
  }
  if (lowerUrl.endsWith(".pdf") || ct === "application/pdf") {
    return "document";
  }
  return "";
}

function updateTabBadge(tabId) {
  if (tabId < 0) return;
  const map = tabResources.get(tabId);
  const count = map ? map.size : 0;
  try {
    api.action.setBadgeText({ tabId, text: count > 0 ? String(count) : "" });
    if (count > 0) {
      api.action.setBadgeBackgroundColor({ tabId, color: "#0284c7" });
    }
  } catch (_) {}
}

async function recordSniffed(tabId, item) {
  if (tabId < 0 || !item || !item.url) return;
  let map = tabResources.get(tabId);
  if (!map) {
    map = new Map();
    tabResources.set(tabId, map);
  }
  const existing = map.get(item.url);
  if (existing) {
    if (item.size_bytes && !existing.size_bytes) existing.size_bytes = item.size_bytes;
    return;
  }

  try {
    const tab = await api.tabs.get(tabId);
    if (tab) {
      item.page_url = tab.url || "";
      item.page_title = tab.title || "";
      if (!item.referer && tab.url) item.referer = tab.url;
    }
  } catch (_) {}

  if (map.size >= MAX_ITEMS_PER_TAB) {
    const firstKey = map.keys().next().value;
    if (firstKey) map.delete(firstKey);
  }
  map.set(item.url, item);
  updateTabBadge(tabId);

  if (bridgeConnected) {
    sendNative({ action: "report_sniffed", resources: [item] });
  }
}

async function sendResourceToSiphon(item) {
  const cookie = item.cookie || (await getCookieHeader(item.url));
  return sendNative({
    action: "intercept",
    url: item.url,
    file_name: item.file_name || inferFilenameFromUrl(item.url, ""),
    referer: item.referer || item.page_url || "",
    user_agent: navigator.userAgent || "",
    cookie
  });
}

function registerContextMenus() {
  try {
    const createAll = () => {
      api.contextMenus.create({
        id: "siphon-download-link",
        title: "Download with Siphon",
        contexts: ["link", "video", "audio", "image"]
      });
      api.contextMenus.create({
        id: "siphon-mirror-site",
        title: "Mirror Current Site Offline with Siphon",
        contexts: ["page"]
      });
      api.contextMenus.create({
        id: "siphon-grab-sniffed",
        title: "Download All Sniffed Media on Page",
        contexts: ["page"]
      });
    };
    const res = api.contextMenus.removeAll(createAll);
    if (res && typeof res.then === "function") {
      res.then(createAll).catch(() => {});
    }
  } catch (_) {}
}

// 1. Lifecycle & context menus
api.runtime.onInstalled.addListener(() => {
  registerContextMenus();
  syncConfigFromSiphon();
});

api.runtime.onStartup.addListener(() => {
  syncConfigFromSiphon();
});

api.contextMenus.onClicked.addListener(async (info, tab) => {
  if (info.menuItemId === "siphon-download-link") {
    const targetUrl = info.linkUrl || info.srcUrl;
    if (!targetUrl) return;
    await sendResourceToSiphon({
      url: targetUrl,
      referer: info.pageUrl || tab?.url || "",
      file_name: inferFilenameFromUrl(targetUrl, "")
    });
  } else if (info.menuItemId === "siphon-mirror-site") {
    const pageUrl = info.pageUrl || tab?.url;
    if (!pageUrl) return;
    const cookie = await getCookieHeader(pageUrl);
    await sendNative({
      action: "mirror",
      url: pageUrl,
      referer: pageUrl,
      user_agent: navigator.userAgent || "",
      cookie,
      max_depth: 2
    });
  } else if (info.menuItemId === "siphon-grab-sniffed" && tab?.id >= 0) {
    const map = tabResources.get(tab.id);
    if (!map || map.size === 0) return;
    for (const item of map.values()) {
      await sendResourceToSiphon(item);
    }
  }
});

// 2. Browser Download Interception (Chrome & Firefox)
api.downloads.onCreated.addListener(async (dl) => {
  await loadLocalConfig();
  if (!config.auto_intercept) return;
  const targetUrl = dl.finalUrl || dl.url || "";
  if (!targetUrl || (!targetUrl.startsWith("http://") && !targetUrl.startsWith("https://"))) {
    return;
  }
  if (bypassedUrls.has(targetUrl)) {
    bypassedUrls.delete(targetUrl);
    return;
  }
  const minBytes = Number(config.min_intercept_bytes || 0);
  const size = Number(dl.fileSize || dl.totalBytes || 0);
  if (minBytes > 0 && size > 0 && size < minBytes) {
    return;
  }

  const cookie = await getCookieHeader(targetUrl);
  const fileName = dl.filename ? dl.filename.split(/[\\/]/).pop() : inferFilenameFromUrl(targetUrl, "");
  const resp = await sendNative({
    action: "intercept",
    url: targetUrl,
    file_name: fileName,
    referer: dl.referrer || "",
    user_agent: navigator.userAgent || "",
    cookie
  });
  if (resp && resp.ok) {
    try {
      await api.downloads.cancel(dl.id);
      await api.downloads.erase({ id: dl.id });
    } catch (_) {}
  }
});

// 3. Webpage Media & Resource Sniffing (Chrome & Firefox)
api.webRequest.onHeadersReceived.addListener(
  (details) => {
    if (!config.stream_sniff) return;
    if (details.tabId < 0 || details.statusCode < 200 || details.statusCode >= 400) return;
    if (!details.url || (!details.url.startsWith("http://") && !details.url.startsWith("https://"))) return;

    let contentType = "";
    let contentLength = 0;
    let dispName = "";
    if (Array.isArray(details.responseHeaders)) {
      for (const h of details.responseHeaders) {
        const name = (h.name || "").toLowerCase();
        if (name === "content-type") contentType = h.value || "";
        else if (name === "content-length") contentLength = parseInt(h.value || "0", 10) || 0;
        else if (name === "content-disposition") {
          const m = /filename\*?=(?:UTF-8''|")?([^";\r\n]+)/i.exec(h.value || "");
          if (m && m[1]) {
            try {
              dispName = decodeURIComponent(m[1].replace(/"/g, "").trim());
            } catch (_) {
              dispName = m[1].replace(/"/g, "").trim();
            }
          }
        }
      }
    }

    const kind = classifyResource(details.url, contentType);
    if (!kind) return;
    if (kind === "video" && /\.ts(\?|$)/i.test(details.url) && contentLength > 0 && contentLength < 512 * 1024) {
      return;
    }

    recordSniffed(details.tabId, {
      url: details.url,
      file_name: inferFilenameFromUrl(details.url, dispName),
      mime_type: contentType.split(";")[0].trim(),
      kind,
      size_bytes: contentLength,
      referer: details.initiator || details.originUrl || details.documentUrl || "",
      detected_at: new Date().toISOString()
    });
  },
  { urls: ["<all_urls>"] },
  ["responseHeaders"]
);

api.tabs.onRemoved.addListener((tabId) => {
  tabResources.delete(tabId);
});

api.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo.status === "loading" && changeInfo.url) {
    tabResources.delete(tabId);
    updateTabBadge(tabId);
  }
});

// 4. Popup IPC messaging (compatible with both Firefox Promise return and Chrome sendResponse)
async function handlePopupMessage(msg) {
  if (!msg || !msg.type) {
    return { ok: false };
  }
  switch (msg.type) {
    case "popup_init": {
      await syncConfigFromSiphon();
      const ping = await sendNative({ action: "ping" });
      const tabs = await api.tabs.query({ active: true, currentWindow: true });
      const activeTab = tabs && tabs[0] ? tabs[0] : null;
      const tabId = activeTab ? activeTab.id : -1;
      const map = tabId >= 0 ? tabResources.get(tabId) : null;
      const items = map ? Array.from(map.values()).reverse() : [];
      let hasHostPerm = true;
      try {
        hasHostPerm = await api.permissions.contains({ origins: ["<all_urls>"] });
      } catch (_) {}
      return {
        ok: true,
        browser: IS_FIREFOX ? "firefox" : "chrome",
        hasHostPerm,
        connected: Boolean(ping && ping.ok),
        status: ping?.status || null,
        config,
        tabId,
        pageUrl: activeTab?.url || "",
        items
      };
    }
    case "update_config": {
      await saveConfig(msg.config || {});
      return { ok: true, config };
    }
    case "download_item": {
      return await sendResourceToSiphon(msg.item);
    }
    case "download_all": {
      const map = tabResources.get(msg.tabId);
      let count = 0;
      if (map) {
        for (const item of map.values()) {
          if (msg.kind && msg.kind !== "all" && item.kind !== msg.kind) continue;
          const r = await sendResourceToSiphon(item);
          if (r && r.ok) count++;
        }
      }
      return { ok: true, submitted: count };
    }
    case "clear_tab": {
      tabResources.delete(msg.tabId);
      updateTabBadge(msg.tabId);
      return { ok: true };
    }
    case "mirror_page": {
      const cookie = await getCookieHeader(msg.url);
      return await sendNative({
        action: "mirror",
        url: msg.url,
        referer: msg.url,
        user_agent: navigator.userAgent || "",
        cookie,
        max_depth: 2
      });
    }
    case "open_siphon": {
      return await sendNative({ action: "activate" });
    }
    default:
      return { ok: false, error: "unknown message" };
  }
}

if (IS_FIREFOX) {
  api.runtime.onMessage.addListener((msg) => handlePopupMessage(msg));
} else {
  api.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
    handlePopupMessage(msg).then(sendResponse);
    return true;
  });
}
