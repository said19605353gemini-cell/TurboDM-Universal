(() => {
  if (window.__turboDmOverlayLoaded) return;
  window.__turboDmOverlayLoaded = true;

  const VIDEO_SITE_HOST_RE = /(?:^|\.)(?:youtube\.com|youtu\.be|vimeo\.com|dailymotion\.com|dai\.ly|tiktok\.com|instagram\.com|twitter\.com|x\.com|twitch\.tv|kick\.com|facebook\.com|fb\.watch|reddit\.com|soundcloud\.com|vk\.com|bilibili\.com|rumble\.com|odysee\.com|streamable\.com)$/i;

  let showVideoBar = true;
  let sniffedMedia = [];
  let dismissedForUrl = null;
  let activeVideoEl = null;
  let overlayHost = null;
  let shadow = null;
  let menuOpen = false;
  let lastKnownHref = location.href;
  let rafScheduled = false;

  function isKnownVideoSite() {
    return VIDEO_SITE_HOST_RE.test(location.hostname);
  }

  function isYouTubeWatchOrShorts() {
    const host = location.hostname.toLowerCase();
    if (!host.includes("youtube.com") && !host.includes("youtu.be")) return false;
    return location.pathname.startsWith("/watch") ||
           location.pathname.startsWith("/shorts/") ||
           location.pathname.startsWith("/embed/") ||
           host === "youtu.be";
  }

  function cleanTitle() {
    return (document.title || "video").replace(/\s*-\s*YouTube$/i, "").trim();
  }

  function collectDirectStreams() {
    const out = [];
    const seen = new Set();

    const add = (url, type, name) => {
      if (!url || !/^https?:/i.test(url) || seen.has(url)) return;
      seen.add(url);
      out.push({ url, type, name });
    };

    for (const m of sniffedMedia) {
      add(m.url, m.type || "VIDEO", m.name || "Akış");
    }

    document.querySelectorAll("video").forEach(v => {
      if (v.currentSrc && /^https?:/i.test(v.currentSrc)) {
        const nm = v.currentSrc.split("?")[0].split("/").pop() || "video.mp4";
        add(v.currentSrc, v.currentSrc.includes(".m3u8") ? "HLS" : "VIDEO", nm);
      }
      v.querySelectorAll("source[src]").forEach(s => {
        if (s.src && /^https?:/i.test(s.src)) {
          const nm = s.src.split("?")[0].split("/").pop() || "video.mp4";
          add(s.src, s.src.includes(".m3u8") ? "HLS" : "VIDEO", nm);
        }
      });
    });

    return out;
  }

  function findPrimaryVideoElement() {
    const videos = Array.from(document.querySelectorAll("video"));
    let best = null;
    let bestArea = 0;

    for (const v of videos) {
      const rect = v.getBoundingClientRect();
      if (rect.width < 180 || rect.height < 100) continue;
      if (rect.bottom < 0 || rect.top > window.innerHeight || rect.right < 0 || rect.left > window.innerWidth) continue;

      const style = window.getComputedStyle(v);
      if (style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity) === 0) continue;

      const area = rect.width * rect.height;
      if (area > bestArea) {
        bestArea = area;
        best = v;
      }
    }
    return best;
  }

  function ensureOverlayCreated() {
    if (overlayHost) return;

    overlayHost = document.createElement("div");
    overlayHost.id = "turbodm-video-overlay";
    overlayHost.style.cssText = "position:fixed;z-index:2147483647;pointer-events:auto;display:none;";

    shadow = overlayHost.attachShadow({ mode: "open" });
    shadow.innerHTML = `
      <style>
        .container {
          position: relative;
          font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
          user-select: none;
        }
        .pill {
          display: inline-flex;
          align-items: center;
          gap: 6px;
          background: rgba(15, 23, 42, 0.88);
          color: #f8fafc;
          border: 1px solid rgba(56, 189, 248, 0.75);
          border-radius: 8px;
          padding: 5px 10px;
          font-size: 12px;
          font-weight: 600;
          cursor: pointer;
          box-shadow: 0 4px 14px rgba(0, 0, 0, 0.45);
          backdrop-filter: blur(8px);
          transition: background 0.15s, transform 0.12s;
        }
        .pill:hover {
          background: rgba(14, 165, 233, 0.95);
          border-color: #7dd3fc;
        }
        .pill svg {
          width: 14px;
          height: 14px;
          flex-shrink: 0;
        }
        .close-btn {
          margin-left: 2px;
          padding: 0 4px;
          color: #94a3b8;
          font-size: 14px;
          line-height: 1;
          border: none;
          background: transparent;
          cursor: pointer;
        }
        .close-btn:hover { color: #ffffff; }
        .menu {
          position: absolute;
          top: calc(100% + 6px);
          right: 0;
          min-width: 250px;
          max-width: min(320px, calc(100vw - 24px));
          max-height: calc(100vh - 72px);
          overflow-y: auto;
          background: rgba(15, 23, 42, 0.96);
          border: 1px solid #334155;
          border-radius: 10px;
          box-shadow: 0 12px 28px rgba(0, 0, 0, 0.55);
          padding: 6px;
          display: none;
          backdrop-filter: blur(10px);
        }
        .menu.flip-up {
          top: auto;
          bottom: calc(100% + 6px);
        }
        .menu.open { display: block; }
        .menu-header {
          font-size: 11px;
          color: #94a3b8;
          padding: 4px 8px 6px;
          border-bottom: 1px solid #1e293b;
          margin-bottom: 4px;
          white-space: nowrap;
          overflow: hidden;
          text-overflow: ellipsis;
        }
        .menu-item {
          display: flex;
          align-items: center;
          justify-content: space-between;
          width: 100%;
          box-sizing: border-box;
          background: transparent;
          border: none;
          color: #f1f5f9;
          padding: 7px 9px;
          border-radius: 6px;
          cursor: pointer;
          font-size: 12px;
          text-align: left;
          gap: 8px;
        }
        .menu-item:hover {
          background: #1e293b;
          color: #38bdf8;
        }
        .badge {
          font-size: 10px;
          font-weight: 700;
          padding: 2px 5px;
          border-radius: 4px;
          background: #0ea5e9;
          color: #fff;
          flex-shrink: 0;
        }
        .badge-audio { background: #10b981; }
        .toast {
          font-size: 11px;
          color: #10b981;
          padding: 4px 8px;
          display: none;
        }
      </style>
      <div class="container">
        <div class="pill" id="tdm-pill" title="TurboDM ile bu videoyu indir">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round">
            <path d="M12 3v13M7 11l5 5 5-5M4 20h16"/>
          </svg>
          <span id="tdm-pill-label">Bu videoyu indir</span>
          <span style="font-size:10px;opacity:0.8;">▼</span>
          <button class="close-btn" id="tdm-dismiss" title="Bu videoda gizle">×</button>
        </div>
        <div class="menu" id="tdm-menu">
          <div class="menu-header" id="tdm-title">TurboDM</div>
          <div id="tdm-options"></div>
          <div class="toast" id="tdm-toast">TurboDM'e gönderildi!</div>
        </div>
      </div>
    `;

    const pill = shadow.getElementById("tdm-pill");
    const dismiss = shadow.getElementById("tdm-dismiss");

    function positionMenuWithinViewport() {
      if (!shadow || !menuOpen) return;
      const menuEl = shadow.getElementById("tdm-menu");
      if (!menuEl) return;

      const pillRect = pill.getBoundingClientRect();
      const spaceBelow = window.innerHeight - pillRect.bottom - 12;
      const spaceAbove = pillRect.top - 12;

      menuEl.classList.remove("flip-up");
      const needed = Math.min(menuEl.scrollHeight || 300, window.innerHeight - 72);
      const shouldFlipUp = spaceBelow < needed && spaceAbove > spaceBelow;
      menuEl.classList.toggle("flip-up", shouldFlipUp);
      const available = Math.max(140, Math.floor(shouldFlipUp ? spaceAbove : spaceBelow));
      menuEl.style.maxHeight = `${available}px`;
    }

    pill.addEventListener("click", (e) => {
      if (e.target === dismiss) return;
      e.stopPropagation();
      menuOpen = !menuOpen;
      renderMenuOptions();
      const menuEl = shadow.getElementById("tdm-menu");
      menuEl.classList.toggle("open", menuOpen);
      if (menuOpen) positionMenuWithinViewport();
    });

    dismiss.addEventListener("click", (e) => {
      e.stopPropagation();
      dismissedForUrl = location.href;
      menuOpen = false;
      overlayHost.style.display = "none";
    });

    document.addEventListener("click", (e) => {
      if (menuOpen && overlayHost && !overlayHost.contains(e.target)) {
        menuOpen = false;
        shadow.getElementById("tdm-menu").classList.remove("open");
      }
    });

    const mountRoot = document.fullscreenElement || document.documentElement;
    mountRoot.appendChild(overlayHost);
  }

  function sendDownload(payload) {
    chrome.runtime.sendMessage({ type: "DOWNLOAD_URL", ...payload }, (resp) => {
      const toast = shadow?.getElementById("tdm-toast");
      if (toast) {
        toast.style.display = "block";
        toast.style.color = resp?.ok ? "#10b981" : "#f59e0b";
        toast.textContent = resp?.ok ? "TurboDM'e gönderildi!" : "TurboDM açık değil (uygulamayı başlatın)";
        setTimeout(() => {
          toast.style.display = "none";
          menuOpen = false;
          shadow.getElementById("tdm-menu").classList.remove("open");
        }, 1400);
      }
    });
  }

  function renderMenuOptions() {
    if (!shadow) return;
    const titleEl = shadow.getElementById("tdm-title");
    const optionsEl = shadow.getElementById("tdm-options");
    titleEl.textContent = cleanTitle();
    optionsEl.innerHTML = "";

    const streams = collectDirectStreams();
    const hasBlobOrVideoSite = isKnownVideoSite() ||
      (activeVideoEl && (!activeVideoEl.currentSrc || activeVideoEl.currentSrc.startsWith("blob:")));

    if (hasBlobOrVideoSite) {
      const presets = [
        { label: "🎬 En İyi Kalite (Tüm Kaliteler...)", badge: "AUTO", cls: "badge", quality: "best", audioOnly: false },
        { label: "📺 1080p Full HD (MP4)", badge: "1080p", cls: "badge", quality: "1080", audioOnly: false },
        { label: "📺 720p HD (MP4)", badge: "720p", cls: "badge", quality: "720", audioOnly: false },
        { label: "📺 480p (MP4)", badge: "480p", cls: "badge", quality: "480", audioOnly: false },
        { label: "📺 360p (MP4)", badge: "360p", cls: "badge", quality: "360", audioOnly: false },
        { label: "🎵 Sadece Ses İndir (MP3)", badge: "MP3", cls: "badge badge-audio", quality: "mp3", audioOnly: true },
        { label: "🎵 Sadece Ses İndir (M4A)", badge: "M4A", cls: "badge badge-audio", quality: "m4a", audioOnly: true }
      ];

      for (const p of presets) {
        const btn = document.createElement("button");
        btn.className = "menu-item";
        btn.innerHTML = `<span>${p.label}</span><span class="${p.cls}">${p.badge}</span>`;
        btn.addEventListener("click", (e) => {
          e.stopPropagation();
          sendDownload({
            url: location.href,
            referer: location.href,
            sourceTitle: cleanTitle(),
            isVideoPage: true,
            audioOnly: p.audioOnly,
            preferredQuality: p.quality,
            autoStart: false
          });
        });
        optionsEl.appendChild(btn);
      }
    }

    for (const s of streams.slice(0, 6)) {
      const btn = document.createElement("button");
      btn.className = "menu-item";
      const label = document.createElement("span");
      label.style.overflow = "hidden";
      label.style.textOverflow = "ellipsis";
      label.style.whiteSpace = "nowrap";
      label.textContent = s.name;

      const badge = document.createElement("span");
      badge.className = s.type === "SES" ? "badge badge-audio" : "badge";
      badge.textContent = s.type;

      btn.appendChild(label);
      btn.appendChild(badge);
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        sendDownload({
          url: s.url,
          referer: location.href,
          sourceTitle: cleanTitle(),
          isVideoPage: false,
          autoStart: false
        });
      });
      optionsEl.appendChild(btn);
    }
  }

  function updateOverlayPosition() {
    rafScheduled = false;

    if (location.href !== lastKnownHref) {
      lastKnownHref = location.href;
      dismissedForUrl = null;
      menuOpen = false;
      sniffedMedia = [];
      if (shadow) shadow.getElementById("tdm-menu")?.classList.remove("open");
    }

    if (!showVideoBar || dismissedForUrl === location.href) {
      if (overlayHost) overlayHost.style.display = "none";
      return;
    }

    // On YouTube homepage/feed without a watch video playing, skip tiny preview players
    if (location.hostname.includes("youtube.com") && !isYouTubeWatchOrShorts()) {
      const v = findPrimaryVideoElement();
      if (!v || v.getBoundingClientRect().width < 420) {
        if (overlayHost) overlayHost.style.display = "none";
        return;
      }
    }

    activeVideoEl = findPrimaryVideoElement();
    if (!activeVideoEl) {
      if (overlayHost) overlayHost.style.display = "none";
      return;
    }

    const rect = activeVideoEl.getBoundingClientRect();
    const streams = collectDirectStreams();
    const shouldShow = isKnownVideoSite() || streams.length > 0 || Boolean(activeVideoEl.currentSrc);

    if (!shouldShow || rect.width < 180 || rect.height < 100) {
      if (overlayHost) overlayHost.style.display = "none";
      return;
    }

    ensureOverlayCreated();

    const mountRoot = document.fullscreenElement || document.documentElement;
    if (overlayHost.parentElement !== mountRoot)
      mountRoot.appendChild(overlayHost);

    // Anchor to top-right corner of the video player!
    overlayHost.style.display = "block";
    const overlayW = overlayHost.offsetWidth || 168;
    const topPx = Math.max(8, Math.min(window.innerHeight - 40, rect.top + 10));
    const leftPx = Math.max(8, Math.min(window.innerWidth - overlayW - 8, rect.right - overlayW - 12));

    overlayHost.style.top = `${Math.round(topPx)}px`;
    overlayHost.style.left = `${Math.round(leftPx)}px`;

    if (menuOpen) {
      const menuEl = shadow.getElementById("tdm-menu");
      if (menuEl) {
        const pillEl = shadow.getElementById("tdm-pill");
        const pillRect = pillEl.getBoundingClientRect();
        const spaceBelow = window.innerHeight - pillRect.bottom - 12;
        const spaceAbove = pillRect.top - 12;
        menuEl.classList.remove("flip-up");
        const needed = Math.min(menuEl.scrollHeight || 300, window.innerHeight - 72);
        const shouldFlipUp = spaceBelow < needed && spaceAbove > spaceBelow;
        menuEl.classList.toggle("flip-up", shouldFlipUp);
        menuEl.style.maxHeight = `${Math.max(140, Math.floor(shouldFlipUp ? spaceAbove : spaceBelow))}px`;
      }
    }
  }

  function scheduleUpdate() {
    if (!rafScheduled) {
      rafScheduled = true;
      requestAnimationFrame(updateOverlayPosition);
    }
  }

  chrome.runtime.onMessage.addListener((msg) => {
    if (msg.type === "TURBODM_MEDIA_UPDATED") {
      sniffedMedia = msg.media || [];
      scheduleUpdate();
    }
  });

  chrome.storage.onChanged.addListener((changes) => {
    if (changes.showVideoBar) {
      showVideoBar = Boolean(changes.showVideoBar.newValue);
      scheduleUpdate();
    }
  });

  // Watch DOM, YouTube SPA navigation, scroll & resize
  const observer = new MutationObserver(() => scheduleUpdate());
  observer.observe(document.documentElement, { childList: true, subtree: true });

  window.addEventListener("scroll", scheduleUpdate, { passive: true });
  window.addEventListener("resize", scheduleUpdate, { passive: true });
  window.addEventListener("fullscreenchange", scheduleUpdate);
  window.addEventListener("yt-navigate-finish", scheduleUpdate);
  window.addEventListener("yt-page-data-updated", scheduleUpdate);
  window.addEventListener("popstate", scheduleUpdate);

  // Periodic light reposition sync (handles CSS transitions / YouTube theater toggle)
  setInterval(scheduleUpdate, 700);

  chrome.runtime.sendMessage({ type: "GET_TAB_MEDIA" }, (resp) => {
    if (!chrome.runtime.lastError && resp) {
      sniffedMedia = resp.media || [];
      showVideoBar = resp.showVideoBar !== false;
    }
    scheduleUpdate();
  });
})();
