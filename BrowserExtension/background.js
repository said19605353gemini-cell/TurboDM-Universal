const DEFAULT_SETTINGS = {
  interceptDownloads: true,
  showVideoBar: true,
  bridgePort: 49271
};

const MEDIA_EXT_RE = /\.(mp4|mkv|webm|mov|avi|flv|m3u8|mp3|flac|aac|ogg|m4a)(?:$|\?)/i;
const VIDEO_SITE_HOST_RE = /(?:^|\.)(?:youtube\.com|youtu\.be|vimeo\.com|dailymotion\.com|dai\.ly|tiktok\.com|instagram\.com|twitter\.com|x\.com|twitch\.tv|kick\.com|facebook\.com|fb\.watch|reddit\.com|soundcloud\.com|vk\.com|bilibili\.com|rumble\.com|odysee\.com|streamable\.com)$/i;
const tabMediaMap = new Map();

async function getSettings() {
  const data = await chrome.storage.local.get(DEFAULT_SETTINGS);
  return { ...DEFAULT_SETTINGS, ...data };
}

function bridgeUrl(port, path) {
  return `http://127.0.0.1:${port}${path}`;
}

async function pingBridge(port) {
  try {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 900);
    const resp = await fetch(bridgeUrl(port, "/api/ping"), { signal: controller.signal });
    clearTimeout(timer);
    if (!resp.ok) return null;
    return await resp.json();
  } catch {
    return null;
  }
}

async function getCookieHeader(url) {
  try {
    const cookies = await chrome.cookies.getAll({ url });
    if (!cookies || cookies.length === 0) return "";
    return cookies.map(c => `${c.name}=${c.value}`).join("; ");
  } catch {
    return "";
  }
}

async function sendToTurboDM({
  url,
  fileName = null,
  referer = null,
  autoStart = false,
  sourceTitle = null,
  isVideoPage = false,
  audioOnly = false,
  preferredQuality = null
}) {
  const settings = await getSettings();
  const cookie = await getCookieHeader(url);
  try {
    const resp = await fetch(bridgeUrl(settings.bridgePort, "/api/download"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        url,
        fileName,
        referer,
        userAgent: navigator.userAgent,
        cookie,
        autoStart,
        sourceTitle,
        isVideoPage,
        audioOnly,
        preferredQuality
      })
    });
    return resp.ok;
  } catch {
    return false;
  }
}

function isVideoSiteUrl(url) {
  try {
    const u = new URL(url);
    return VIDEO_SITE_HOST_RE.test(u.hostname);
  } catch {
    return false;
  }
}

// Context menus
chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: "turbodm-download-target",
      title: "TurboDM ile İndir",
      contexts: ["link", "image", "video", "audio"]
    });
    chrome.contextMenus.create({
      id: "turbodm-download-page-video",
      title: "Bu Sayfadaki Videoyu TurboDM ile İndir",
      contexts: ["page", "video"]
    });
    chrome.contextMenus.create({
      id: "turbodm-grab-page",
      title: "Sayfadaki Tüm Linkleri TurboDM'e Gönder",
      contexts: ["page"]
    });
  });
});

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  if (info.menuItemId === "turbodm-download-target") {
    const url = info.linkUrl || info.srcUrl;
    if (!url || !/^https?:/i.test(url)) return;
    await sendToTurboDM({
      url,
      referer: info.pageUrl || tab?.url || null,
      sourceTitle: tab?.title || null,
      isVideoPage: isVideoSiteUrl(url)
    });
  } else if (info.menuItemId === "turbodm-download-page-video") {
    const url = info.pageUrl || tab?.url;
    if (!url || !/^https?:/i.test(url)) return;
    await sendToTurboDM({
      url,
      referer: url,
      sourceTitle: tab?.title || null,
      isVideoPage: true
    });
  } else if (info.menuItemId === "turbodm-grab-page" && tab?.id) {
    await grabPageLinks(tab.id, tab.url || "");
  }
});

async function grabPageLinks(tabId, pageUrl) {
  const settings = await getSettings();
  const [{ result }] = await chrome.scripting.executeScript({
    target: { tabId },
    func: () => {
      const urls = new Set();
      document.querySelectorAll("a[href], img[src], video[src], audio[src], source[src]").forEach(el => {
        const val = el.href || el.src;
        if (val && /^https?:/i.test(val)) urls.add(val);
      });
      return Array.from(urls);
    }
  });
  if (!result || result.length === 0) return false;
  const resp = await fetch(bridgeUrl(settings.bridgePort, "/api/grab"), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ pageUrl, links: result })
  });
  return resp.ok;
}

// Intercept Chrome/Edge downloads when TurboDM is running
chrome.downloads.onCreated.addListener(async (item) => {
  if (!item || !item.url || !/^https?:/i.test(item.url)) return;
  const settings = await getSettings();
  if (!settings.interceptDownloads) return;

  const ping = await pingBridge(settings.bridgePort);
  if (!ping) return;

  try {
    await chrome.downloads.cancel(item.id);
    await chrome.downloads.erase({ id: item.id });
  } catch {
    // Ignore if already finished
  }

  let fileName = null;
  if (item.filename) {
    const parts = item.filename.split(/[/\\]/);
    fileName = parts[parts.length - 1] || null;
  }

  await sendToTurboDM({
    url: item.finalUrl || item.url,
    fileName,
    referer: item.referrer || null,
    autoStart: false
  });
});

// Sniff video/audio streams per tab
chrome.webRequest.onResponseStarted.addListener(
  (details) => {
    if (details.tabId < 0 || !/^https?:/i.test(details.url)) return;
    if (details.url.startsWith("http://127.0.0.1")) return;

    // Ignore YouTube/Vimeo DASH partial chunk requests (they break direct downloading and clutter badge)
    if (details.url.includes("googlevideo.com/videoplayback")) return;
    if (/\.ts(?:$|\?)/i.test(details.url)) return;

    const ctHeader = (details.responseHeaders || [])
      .find(h => h.name.toLowerCase() === "content-type")?.value?.toLowerCase() || "";

    const isMediaMime =
      ctHeader.startsWith("video/") ||
      ctHeader.startsWith("audio/") ||
      ctHeader.includes("mpegurl");

    const isMediaExt = MEDIA_EXT_RE.test(details.url);
    if (!isMediaMime && !isMediaExt) return;

    let list = tabMediaMap.get(details.tabId);
    if (!list) {
      list = [];
      tabMediaMap.set(details.tabId, list);
    }

    if (!list.some(m => m.url === details.url)) {
      const cleanName = details.url.split("?")[0].split("/").pop() || "media";
      let decoded = cleanName;
      try { decoded = decodeURIComponent(cleanName); } catch {}
      list.unshift({
        url: details.url,
        name: decoded.slice(0, 64),
        mime: ctHeader || (details.url.includes(".m3u8") ? "HLS Video" : "Media"),
        type: details.url.includes(".m3u8") || ctHeader.includes("mpegurl") ? "HLS" : (ctHeader.startsWith("audio/") ? "SES" : "VIDEO")
      });
      if (list.length > 25) list.pop();

      chrome.action.setBadgeText({ tabId: details.tabId, text: String(list.length) });
      chrome.action.setBadgeBackgroundColor({ tabId: details.tabId, color: "#0EA5E9" });

      chrome.tabs.sendMessage(details.tabId, {
        type: "TURBODM_MEDIA_UPDATED",
        media: list
      }).catch(() => {});
    }
  },
  { urls: ["http://*/*", "https://*/*"] },
  ["responseHeaders"]
);

chrome.tabs.onRemoved.addListener((tabId) => {
  tabMediaMap.delete(tabId);
});

chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo.status === "loading") {
    tabMediaMap.delete(tabId);
    chrome.action.setBadgeText({ tabId, text: "" });
  }
});

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  (async () => {
    const settings = await getSettings();

    if (msg.type === "GET_TAB_MEDIA") {
      const tabId = msg.tabId ?? sender.tab?.id;
      sendResponse({
        media: tabMediaMap.get(tabId) || [],
        showVideoBar: settings.showVideoBar
      });
    } else if (msg.type === "DOWNLOAD_URL") {
      const ok = await sendToTurboDM({
        url: msg.url,
        fileName: msg.fileName || null,
        referer: msg.referer || sender.tab?.url || null,
        autoStart: Boolean(msg.autoStart),
        sourceTitle: msg.sourceTitle || sender.tab?.title || null,
        isVideoPage: Boolean(msg.isVideoPage),
        audioOnly: Boolean(msg.audioOnly),
        preferredQuality: msg.preferredQuality || null
      });
      sendResponse({ ok });
    } else if (msg.type === "GRAB_PAGE") {
      const ok = await grabPageLinks(msg.tabId, msg.pageUrl || "");
      sendResponse({ ok });
    } else if (msg.type === "GET_BRIDGE_STATUS") {
      const ping = await pingBridge(settings.bridgePort);
      let status = null;
      if (ping) {
        try {
          const r = await fetch(bridgeUrl(settings.bridgePort, "/api/status"));
          if (r.ok) status = await r.json();
        } catch {}
      }
      sendResponse({ connected: Boolean(ping), ping, status, settings });
    }
  })();
  return true;
});
