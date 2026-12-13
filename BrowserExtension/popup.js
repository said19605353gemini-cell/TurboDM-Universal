document.addEventListener("DOMContentLoaded", async () => {
  const VIDEO_SITE_HOST_RE = /(?:^|\.)(?:youtube\.com|youtu\.be|vimeo\.com|dailymotion\.com|dai\.ly|tiktok\.com|instagram\.com|twitter\.com|x\.com|twitch\.tv|kick\.com|facebook\.com|fb\.watch|reddit\.com|soundcloud\.com|vk\.com|bilibili\.com|rumble\.com|odysee\.com|streamable\.com)$/i;

  const statusLine = document.getElementById("status-line");
  const chkIntercept = document.getElementById("chk-intercept");
  const chkVideoBar = document.getElementById("chk-videobar");
  const mediaList = document.getElementById("media-list");
  const dlList = document.getElementById("dl-list");
  const grabBtn = document.getElementById("grab-btn");
  const videoPageCard = document.getElementById("video-page-card");

  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });

  if (tab?.url) {
    try {
      const host = new URL(tab.url).hostname;
      if (VIDEO_SITE_HOST_RE.test(host)) {
        videoPageCard.style.display = "block";
      }
    } catch {}
  }

  document.querySelectorAll(".quick-q-btn").forEach(btn => {
    btn.addEventListener("click", () => {
      if (!tab?.url) return;
      const quality = btn.dataset.q || "best";
      const audioOnly = btn.dataset.audio === "1";
      chrome.runtime.sendMessage({
        type: "DOWNLOAD_URL",
        url: tab.url,
        referer: tab.url,
        sourceTitle: tab.title || "",
        isVideoPage: true,
        audioOnly,
        preferredQuality: quality,
        autoStart: false
      }, () => window.close());
    });
  });

  chrome.runtime.sendMessage({ type: "GET_BRIDGE_STATUS" }, (resp) => {
    if (!resp) return;
    chkIntercept.checked = resp.settings.interceptDownloads;
    chkVideoBar.checked = resp.settings.showVideoBar;

    if (resp.connected) {
      statusLine.className = "status-on";
      statusLine.textContent = `Bağlı • ${resp.ping.activeCount} aktif (${resp.ping.totalSpeedFormatted})`;
      renderDownloads(resp.status?.items || []);
    } else {
      statusLine.className = "status-off";
      statusLine.textContent = "TurboDM masaüstü uygulaması kapalı";
    }
  });

  if (tab?.id) {
    chrome.runtime.sendMessage({ type: "GET_TAB_MEDIA", tabId: tab.id }, (resp) => {
      renderMedia(resp?.media || [], tab.url || "");
    });
  }

  chkIntercept.addEventListener("change", () => {
    chrome.storage.local.set({ interceptDownloads: chkIntercept.checked });
  });

  chkVideoBar.addEventListener("change", () => {
    chrome.storage.local.set({ showVideoBar: chkVideoBar.checked });
  });

  grabBtn.addEventListener("click", () => {
    if (!tab?.id) return;
    chrome.runtime.sendMessage({ type: "GRAB_PAGE", tabId: tab.id, pageUrl: tab.url || "" }, () => {
      window.close();
    });
  });

  function renderMedia(items, referer) {
    if (!items.length) return;
    mediaList.innerHTML = "";
    for (const item of items) {
      const row = document.createElement("div");
      row.className = "item-row";

      const name = document.createElement("div");
      name.className = "item-name";
      name.title = item.url;
      name.textContent = `[${item.type}] ${item.name}`;

      const btn = document.createElement("button");
      btn.className = "btn-primary";
      btn.textContent = "İndir";
      btn.addEventListener("click", () => {
        chrome.runtime.sendMessage({ type: "DOWNLOAD_URL", url: item.url, referer, autoStart: false }, () => {
          window.close();
        });
      });

      row.appendChild(name);
      row.appendChild(btn);
      mediaList.appendChild(row);
    }
  }

  function renderDownloads(items) {
    if (!items.length) {
      dlList.innerHTML = '<div class="empty">Liste boş.</div>';
      return;
    }
    dlList.innerHTML = "";
    for (const d of items.slice(0, 6)) {
      const row = document.createElement("div");
      row.className = "item-row";

      const left = document.createElement("div");
      left.style.flex = "1";
      left.style.minWidth = "0";

      const title = document.createElement("div");
      title.className = "item-name";
      title.textContent = d.fileName;

      const meta = document.createElement("div");
      meta.className = "item-meta";
      meta.textContent = `${d.status} • %${d.progressPercent} • ${d.totalFormatted}`;

      left.appendChild(title);
      left.appendChild(meta);
      row.appendChild(left);
      dlList.appendChild(row);
    }
  }
});
