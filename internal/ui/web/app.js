(() => {
  const I18N = {
    tr: {
      tb_new: "Yeni", tb_batch: "Toplu", tb_grab: "Yakala", tb_pause_all: "Durdur",
      tb_clear: "Temizle", tb_queues: "Kuyruklar", tb_settings: "Ayarlar",
      nav_all: "Tüm İndirmeler", nav_unfin: "Tamamlanmayanlar", nav_fin: "Tamamlananlar",
      nav_cats: "KATEGORİLER", nav_queues: "KUYRUKLAR",
      cat_video: "Video", cat_music: "Müzik", cat_comp: "Sıkıştırılmış",
      cat_docs: "Belgeler", cat_prog: "Programlar", cat_other: "Diğerleri",
      live_speed: "Anlık Hız", empty_t: "Henüz indirme bulunmuyor",
      empty_s: "'Yeni' butonuna tıklayın veya tarayıcı eklentisinden bir indirme başlatın.",
      search_ph: "Ara (dosya / URL)...", limit_unlim: "Sınır: Sınırsız"
    },
    en: {
      tb_new: "New", tb_batch: "Batch", tb_grab: "Grab", tb_pause_all: "Stop All",
      tb_clear: "Clear", tb_queues: "Queues", tb_settings: "Settings",
      nav_all: "All Downloads", nav_unfin: "Unfinished", nav_fin: "Completed",
      nav_cats: "CATEGORIES", nav_queues: "QUEUES",
      cat_video: "Video", cat_music: "Music", cat_comp: "Compressed",
      cat_docs: "Documents", cat_prog: "Programs", cat_other: "Other",
      live_speed: "Live Speed", empty_t: "No downloads yet",
      empty_s: "Click 'New' to add a URL or start a download from your browser.",
      search_ph: "Search (file / URL)...", limit_unlim: "Limit: Unlimited"
    }
  };

  let state = { version: "1.0.0", platform: "", stats: { activeCount: 0, totalSpeedBps: 0 }, settings: { language: "tr", theme: "dark" }, queues: [], items: [] };
  let activeFilter = "ALL";
  let speedHistory = new Array(40).fill(0);
  let openDetailId = null;

  const $ = (id) => document.getElementById(id);

  function fmtBytes(b) {
    if (b == null || b < 0) return "--";
    const u = ["B", "KB", "MB", "GB", "TB"];
    let v = b, i = 0;
    while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
    return i === 0 ? `${b} B` : (i === 1 ? `${v.toFixed(1)} KB` : `${v.toFixed(2)} ${u[i]}`);
  }
  function fmtSpeed(bps) { return !bps || bps < 1 ? "0 B/s" : `${fmtBytes(Math.round(bps))}/s`; }
  function statusInfo(st, lang) {
    const tr = lang !== "en";
    switch (st) {
      case 0: return { txt: tr ? "Kuyrukta" : "Queued", cls: "st-queued" };
      case 1: return { txt: tr ? "Bağlanıyor" : "Connecting", cls: "st-dl" };
      case 2: return { txt: tr ? "İndiriliyor" : "Downloading", cls: "st-dl" };
      case 3: return { txt: tr ? "Birleştiriliyor" : "Merging", cls: "st-dl" };
      case 4: return { txt: tr ? "Duraklatıldı" : "Paused", cls: "st-paused" };
      case 5: return { txt: tr ? "Tamamlandı" : "Completed", cls: "st-done" };
      case 6: return { txt: tr ? "Hata" : "Error", cls: "st-err" };
      default: return { txt: "-", cls: "st-queued" };
    }
  }
  function itemPct(d) {
    if (d.isHlsStream && d.hlsTotalSegments > 0) return Math.min(100, Math.max(0, d.hlsCompletedSegments / d.hlsTotalSegments * 100));
    if (d.totalBytes <= 0) return d.status === 5 ? 100 : 0;
    return Math.min(100, Math.max(0, d.downloadedBytes / d.totalBytes * 100));
  }
  function esc(s) {
    return String(s || "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  async function api(path, opts = {}) {
    const resp = await fetch(path, { headers: { "Content-Type": "application/json" }, ...opts });
    return await resp.json();
  }

  function applyThemeAndLang() {
    const s = state.settings || {};
    const dark = s.theme !== "light";
    document.body.classList.toggle("theme-light", !dark);
    const lang = s.language === "en" ? "en" : "tr";
    const dict = I18N[lang];
    document.querySelectorAll("[data-i18n]").forEach((el) => {
      const k = el.getAttribute("data-i18n");
      if (dict[k]) el.textContent = dict[k];
    });
    $("search-input").placeholder = dict.search_ph;
    $("btn-theme").textContent = lang === "en" ? (dark ? "🌙 Dark" : "☀ Light") : (dark ? "🌙 Koyu" : "☀ Açık");
    $("platform-badge").textContent = state.platform || "Universal";
  }

  function renderSparkline() {
    const w = 200, h = 56;
    const maxV = Math.max(1024, ...speedHistory);
    const pts = speedHistory.map((v, i) => {
      const x = 4 + (i / (speedHistory.length - 1)) * (w - 8);
      const y = h - 5 - Math.min(1, Math.max(0, v / maxV)) * (h - 12);
      return [x, y];
    });
    const lineD = pts.map((p, i) => `${i === 0 ? "M" : "L"}${p[0].toFixed(1)},${p[1].toFixed(1)}`).join(" ");
    const areaD = `${lineD} L${pts[pts.length - 1][0].toFixed(1)},${h - 2} L${pts[0][0].toFixed(1)},${h - 2} Z`;
    $("spark-line").setAttribute("d", lineD);
    $("spark-area").setAttribute("d", areaD);
    const last = pts[pts.length - 1];
    $("spark-dot").setAttribute("cx", speedHistory[speedHistory.length - 1] > 1 ? last[0].toFixed(1) : -10);
    $("spark-dot").setAttribute("cy", speedHistory[speedHistory.length - 1] > 1 ? last[1].toFixed(1) : -10);
  }

  function renderAll() {
    applyThemeAndLang();
    const items = state.items || [];
    const s = state.settings || {};
    const lang = s.language === "en" ? "en" : "tr";
    const q = $("search-input").value.trim().toLowerCase();

    const doneCount = items.filter((d) => d.status === 5).length;
    $("cnt-all").textContent = items.length;
    $("cnt-unfin").textContent = items.length - doneCount;
    $("cnt-fin").textContent = doneCount;

    const qWrap = $("sidebar-queues");
    qWrap.innerHTML = "";
    const qNameMap = {};
    for (const qObj of state.queues || []) {
      qNameMap[qObj.id] = qObj.name;
      const b = document.createElement("button");
      b.className = "nav-item" + (activeFilter === "QUEUE_" + qObj.id ? " active" : "");
      b.textContent = qObj.name;
      b.onclick = () => { activeFilter = "QUEUE_" + qObj.id; renderAll(); };
      qWrap.appendChild(b);
    }

    const filtered = items.filter((d) => {
      if (q && !d.fileName.toLowerCase().includes(q) && !d.url.toLowerCase().includes(q)) return false;
      if (activeFilter === "ALL") return true;
      if (activeFilter === "UNFINISHED") return d.status !== 5;
      if (activeFilter === "FINISHED") return d.status === 5;
      if (activeFilter.startsWith("CAT_")) return d.category === Number(activeFilter.slice(4));
      if (activeFilter.startsWith("QUEUE_")) return d.queueId === activeFilter.slice(6);
      return true;
    });

    const listEl = $("download-list");
    if (!filtered.length) {
      const dict = I18N[lang];
      listEl.innerHTML = `<div class="empty-state"><div class="empty-icon">↓</div><h3>${esc(dict.empty_t)}</h3><p style="color:var(--text-secondary);margin:6px 0 0;">${esc(dict.empty_s)}</p></div>`;
    } else {
      listEl.innerHTML = filtered.map((d) => {
        const pct = itemPct(d);
        const st = statusInfo(d.status, lang);
        const isRun = d.status === 1 || d.status === 2 || d.status === 3 || d.status === 0;
        let segHTML = "";
        if (d.status === 5) {
          segHTML = `<div class="seg-slice" style="flex:1"><div class="seg-fill done" style="width:100%"></div></div>`;
        } else if (d.segments && d.segments.length && d.totalBytes > 0 && !d.isHlsStream) {
          segHTML = d.segments.map((sg) => {
            const tot = sg.endByte >= sg.startByte ? (sg.endByte - sg.startByte + 1) : 1;
            const f = Math.min(100, Math.max(0, sg.downloadedBytes / tot * 100));
            const cls = sg.status === 3 ? "done" : (sg.status === 5 ? "err" : (sg.status === 4 ? "paused" : ""));
            return `<div class="seg-slice" style="flex:${tot}"><div class="seg-fill ${cls}" style="width:${f.toFixed(1)}%"></div></div>`;
          }).join("");
        } else {
          const cls = d.status === 6 ? "err" : (d.status === 4 ? "paused" : "");
          segHTML = `<div class="seg-slice" style="flex:1"><div class="seg-fill ${cls}" style="width:${pct.toFixed(1)}%"></div></div>`;
        }
        return `<div class="dl-row" data-id="${esc(d.id)}">
          <div class="dl-file">
            <span class="cat-dot cat-${d.category || 6}"></span>
            <div style="min-width:0">
              <div class="dl-name" title="${esc(d.fileName)}">${esc(d.fileName)}</div>
              <div class="dl-sub">${esc(qNameMap[d.queueId] || d.queueId)} • ${esc(d.url)}</div>
            </div>
          </div>
          <div>${fmtBytes(d.downloadedBytes)} / ${fmtBytes(d.totalBytes)}</div>
          <div class="seg-bar">${segHTML}<div class="seg-pct">${pct.toFixed(1)}%</div></div>
          <div>${fmtSpeed(d.speedBytesPerSec)}</div>
          <div><span class="status-pill ${st.cls}">${esc(st.txt)}</span></div>
          <div class="row-actions">
            <button class="act-btn" data-act="detail">⚙</button>
            ${d.status !== 5 ? `<button class="act-btn" data-act="${isRun ? "pause" : "start"}">${isRun ? "❚❚" : "▶"}</button>` : `<button class="act-btn" data-act="open">📁</button>`}
            <button class="act-btn act-danger" data-act="del">✕</button>
          </div>
        </div>`;
      }).join("");
    }

    const spd = state.stats?.totalSpeedBps || 0;
    const act = state.stats?.activeCount || 0;
    $("sidebar-speed").textContent = fmtSpeed(spd);
    $("sidebar-limit").textContent = s.globalSpeedLimitKBps > 0 ? `Sınır: ${s.globalSpeedLimitKBps} KB/s` : I18N[lang].limit_unlim;
    $("status-text").textContent = `Aktif: ${act} • Toplam Hız: ${fmtSpeed(spd)} • Kayıtlı: ${items.length} • ${state.platform}`;

    if (openDetailId) updateOpenDetailModal();
  }

  function showModal(title, html, onMount) {
    $("modal-title").textContent = title;
    $("modal-body").innerHTML = html;
    $("modal-backdrop").classList.remove("hidden");
    if (onMount) onMount();
  }
  function closeModal() {
    openDetailId = null;
    $("modal-backdrop").classList.add("hidden");
  }
  $("modal-close").onclick = closeModal;
  $("modal-backdrop").onclick = (e) => { if (e.target === $("modal-backdrop")) closeModal(); };

  function openAddModal(prefill = {}) {
    let lastProbe = null;
    const qOpts = (state.queues || []).map((q) => `<option value="${esc(q.id)}">${esc(q.name)}</option>`).join("");
    showModal("Yeni İndirme", `
      <div class="field">
        <label>İndirme Bağlantısı (URL)</label>
        <div class="row-inline">
          <input id="m-url" style="flex:1" value="${esc(prefill.url || "")}" placeholder="https://..." />
          <button class="btn-secondary" id="m-probe">Kontrol Et</button>
        </div>
      </div>
      <div class="info-banner" id="m-probe-status">Dosya veya video bağlantısını girin.</div>
      <div class="field hidden" id="m-q-wrap">
        <label>Kalite / Akış Seçimi</label>
        <select id="m-quality"></select>
      </div>
      <div class="row-2">
        <div class="field"><label>Dosya Adı</label><input id="m-fn" value="${esc(prefill.fileName || "")}" /></div>
        <div class="field"><label>Kuyruk</label><select id="m-queue">${qOpts}</select></div>
      </div>
      <div class="row-2">
        <div class="field"><label>Bağlantı Sayısı (1-32)</label><input id="m-conns" type="number" min="1" max="32" value="${state.settings?.maxConnectionsPerDownload || 8}" /></div>
        <div class="field"><label>Kayıt Klasörü</label><input id="m-dir" value="${esc(state.settings?.defaultSaveDirectory || "")}" /></div>
      </div>
      <div class="row-inline" style="justify-content:flex-end;margin-top:6px;">
        <button class="btn-secondary" id="m-later">Sonra İndir</button>
        <button class="btn-primary" id="m-start">İndirmeyi Başlat</button>
      </div>
    `, () => {
      const doProbe = async () => {
        const u = $("m-url").value.trim();
        if (!u) return;
        $("m-probe-status").textContent = "Bağlantı kontrol ediliyor...";
        lastProbe = await api("/api/probe", { method: "POST", body: JSON.stringify({ url: u, referer: prefill.referer || "", cookie: prefill.cookie || "", isVideoPage: Boolean(prefill.isVideoPage) }) });
        if (lastProbe.isVideoPage && lastProbe.videoFormats?.length) {
          $("m-q-wrap").classList.remove("hidden");
          $("m-quality").innerHTML = lastProbe.videoFormats.map((f, idx) => `<option value="${idx}">${esc(f.displayName)}</option>`).join("");
          $("m-probe-status").textContent = lastProbe.success ? `Video hazır: ${lastProbe.videoTitle}` : `Video uyarısı: ${lastProbe.errorMessage}`;
          if (lastProbe.fileName && !$("m-fn").value.trim()) $("m-fn").value = lastProbe.fileName;
        } else if (lastProbe.isHlsPlaylist && lastProbe.hlsVariants?.length) {
          $("m-q-wrap").classList.remove("hidden");
          $("m-quality").innerHTML = lastProbe.hlsVariants.map((v, idx) => `<option value="hls:${idx}">${esc(v.resolution || "HLS")} (${Math.round(v.bandwidth / 1000)} kbps)</option>`).join("");
          $("m-probe-status").textContent = `HLS Akışı • ${lastProbe.hlsVariants.length} kalite`;
          if (lastProbe.fileName && !$("m-fn").value.trim()) $("m-fn").value = lastProbe.fileName;
        } else if (lastProbe.success) {
          $("m-probe-status").textContent = `${fmtBytes(lastProbe.totalBytes)} • ${lastProbe.isResumable ? "Parçalı Devam Destekli" : "Tek Bağlantı"}`;
          if (lastProbe.fileName && !$("m-fn").value.trim()) $("m-fn").value = lastProbe.fileName;
        } else {
          $("m-probe-status").textContent = `Uyarı: ${lastProbe.errorMessage || "Kontrol edilemedi"}`;
        }
      };
      $("m-probe").onclick = doProbe;
      if (prefill.url) doProbe();

      const submit = async (startNow) => {
        let u = $("m-url").value.trim();
        let fmtSel = "", audioOnly = Boolean(prefill.audioOnly), isVid = Boolean(prefill.isVideoPage || lastProbe?.isVideoPage);
        if (!$("m-q-wrap").classList.contains("hidden")) {
          const val = $("m-quality").value;
          if (val.startsWith("hls:") && lastProbe?.hlsVariants) {
            u = lastProbe.hlsVariants[Number(val.slice(4))].url;
            isVid = false;
          } else if (lastProbe?.videoFormats) {
            const f = lastProbe.videoFormats[Number(val)];
            if (f) { fmtSel = f.formatSelector; audioOnly = f.isAudioOnly; }
          }
        }
        await api("/api/items", {
          method: "POST",
          body: JSON.stringify({
            url: u, fileName: $("m-fn").value.trim(), saveDirectory: $("m-dir").value.trim(),
            maxConnections: Number($("m-conns").value) || 8, queueId: $("m-queue").value,
            startImmediately: startNow, isHls: Boolean(lastProbe?.isHlsPlaylist),
            referer: prefill.referer || "", cookie: prefill.cookie || "",
            knownTotalBytes: lastProbe?.totalBytes ?? -1, knownResumable: Boolean(lastProbe?.isResumable),
            isVideoPage: isVid, selectedFormatSelector: fmtSel, audioOnly
          })
        });
        closeModal();
        refreshState();
      };
      $("m-start").onclick = () => submit(true);
      $("m-later").onclick = () => submit(false);
    });
  }

  function openDetailModal(id) {
    openDetailId = id;
    showModal("İndirme Detayı", `<div id="d-content"></div>`, updateOpenDetailModal);
  }

  function updateOpenDetailModal() {
    const d = (state.items || []).find((x) => x.id === openDetailId);
    const wrap = $("d-content");
    if (!d || !wrap) return;
    const pct = itemPct(d);
    const segRows = (d.segments || []).map((sg) => `<tr><td>#${sg.index + 1}</td><td>${fmtBytes(sg.downloadedBytes)}</td><td>${fmtSpeed(sg.speedBytesPerSec)}</td><td>${sg.status}</td></tr>`).join("");
    wrap.innerHTML = `
      <div class="info-banner"><strong>${esc(d.fileName)}</strong><br/><span style="color:var(--text-secondary)">${esc(d.finalUrl || d.url)}</span></div>
      <div class="row-2">
        <div>İlerleme: <strong>${pct.toFixed(1)}%</strong> (${fmtBytes(d.downloadedBytes)} / ${fmtBytes(d.totalBytes)})</div>
        <div>Hız: <strong>${fmtSpeed(d.speedBytesPerSec)}</strong></div>
      </div>
      <div class="row-inline">
        <span>Canlı Bağlantı:</span>
        <button class="btn-secondary" id="d-cdec">-</button>
        <strong>${d.maxConnections}</strong>
        <button class="btn-secondary" id="d-cinc">+</button>
        <input id="d-lim" type="number" placeholder="Hız sınırı KB/s (0=sınırsız)" value="${d.speedLimitBytesPerSec ? Math.round(d.speedLimitBytesPerSec / 1024) : 0}" style="width:130px;margin-left:auto;background:var(--bg-input);color:var(--text-primary);border:1px solid var(--border);border-radius:6px;padding:5px;" />
        <button class="btn-secondary" id="d-lim-btn">Uygula</button>
      </div>
      <div class="row-inline">
        <input id="d-newurl" value="${esc(d.finalUrl || d.url)}" style="flex:1;background:var(--bg-input);color:var(--text-primary);border:1px solid var(--border);border-radius:6px;padding:6px;" />
        <button class="btn-secondary" id="d-refurl">Adresi Yenile</button>
      </div>
      <div style="max-height:180px;overflow-y:auto;">
        <table class="seg-table"><thead><tr><th>Parça</th><th>İndirilen</th><th>Hız</th><th>Durum</th></tr></thead><tbody>${segRows}</tbody></table>
      </div>
      <div class="row-inline" style="justify-content:space-between;">
        <button class="btn-secondary" id="d-hash">SHA-256 / MD5 Hesapla</button>
        <div class="row-inline">
          <button class="btn-secondary" id="d-redl">Yeniden İndir</button>
          <button class="btn-primary" id="d-toggle">${d.status === 2 ? "Durdur" : "Başlat"}</button>
        </div>
      </div>
      <div id="d-hash-out" style="font-size:11.5px;color:var(--text-secondary);word-break:break-all;">${d.sha256 ? `MD5: ${d.md5}<br/>SHA256: ${d.sha256}` : ""}</div>
    `;
    $("d-cdec").onclick = () => api(`/api/items/${d.id}`, { method: "PATCH", body: JSON.stringify({ maxConnections: Math.max(1, d.maxConnections - 2) }) }).then(refreshState);
    $("d-cinc").onclick = () => api(`/api/items/${d.id}`, { method: "PATCH", body: JSON.stringify({ maxConnections: Math.min(32, d.maxConnections + 2) }) }).then(refreshState);
    $("d-lim-btn").onclick = () => api(`/api/items/${d.id}`, { method: "PATCH", body: JSON.stringify({ speedLimitKBps: Number($("d-lim").value) || 0 }) }).then(refreshState);
    $("d-refurl").onclick = () => api(`/api/items/${d.id}`, { method: "PATCH", body: JSON.stringify({ url: $("d-newurl").value.trim() }) }).then(refreshState);
    $("d-toggle").onclick = () => api(`/api/items/${d.id}/${d.status === 2 ? "pause" : "start"}`, { method: "POST" }).then(refreshState);
    $("d-redl").onclick = () => api(`/api/items/${d.id}/redownload`, { method: "POST" }).then(refreshState);
    $("d-hash").onclick = async () => {
      const res = await api(`/api/items/${d.id}/checksum`, { method: "POST" });
      $("d-hash-out").innerHTML = res.ok ? `MD5: ${res.md5}<br/>SHA256: ${res.sha256}` : esc(res.error || "Hata");
    };
  }

  function openBatchModal() {
    showModal("Toplu İndirme", `
      <div class="field"><label>Her satıra URL veya kalıp (ör: https://site.com/parca_[01-20].zip)</label><textarea id="b-txt" rows="7"></textarea></div>
      <div class="row-inline" style="justify-content:space-between;">
        <span id="b-cnt">0 URL</span>
        <div class="row-inline">
          <button class="btn-secondary" id="b-prev">Önizle</button>
          <button class="btn-primary" id="b-add">Tümünü Ekle ve Başlat</button>
        </div>
      </div>
    `, () => {
      $("b-prev").onclick = async () => {
        const r = await api("/api/batch/preview", { method: "POST", body: JSON.stringify({ text: $("b-txt").value }) });
        $("b-cnt").textContent = `${r.count} geçerli URL`;
      };
      $("b-add").onclick = async () => {
        await api("/api/batch/add", { method: "POST", body: JSON.stringify({ text: $("b-txt").value, queueId: "main", autoStart: true }) });
        closeModal();
        refreshState();
      };
    });
  }

  function openGrabberModal(prefill) {
    let grabbed = [];
    showModal("Site Yakalayıcı", `
      <div class="row-inline">
        <input id="g-url" style="flex:1;background:var(--bg-input);color:var(--text-primary);border:1px solid var(--border);border-radius:8px;padding:7px;" value="${esc(prefill?.pageUrl || "")}" placeholder="https://..." />
        <select id="g-preset" style="background:var(--bg-input);color:var(--text-primary);border:1px solid var(--border);border-radius:8px;padding:7px;">
          <option value="0">Tümü</option><option value="1">Video</option><option value="2">Ses</option>
          <option value="3">Resimler</option><option value="4">Arşivler</option><option value="5">Belgeler</option><option value="6">Programlar</option>
        </select>
        <button class="btn-primary" id="g-scan">Tara</button>
      </div>
      <div id="g-list" style="max-height:240px;overflow-y:auto;display:flex;flex-direction:column;gap:4px;"></div>
      <div class="row-inline" style="justify-content:flex-end;">
        <button class="btn-primary" id="g-dl">Seçilenleri İndir</button>
      </div>
    `, () => {
      const renderGrab = () => {
        $("g-list").innerHTML = grabbed.map((g, i) => `<label style="display:flex;gap:8px;align-items:center;padding:4px;"><input type="checkbox" data-gi="${i}" ${g.isSelected ? "checked" : ""}/> <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${esc(g.fileName)} (${esc(g.url)})</span></label>`).join("");
      };
      const scan = async (rawLinks) => {
        const res = await api("/api/grab/scan", { method: "POST", body: JSON.stringify({ url: $("g-url").value.trim(), rawLinks: rawLinks || [], preset: Number($("g-preset").value), depth: 1, sameDomain: true }) });
        grabbed = res.links || [];
        renderGrab();
      };
      $("g-scan").onclick = () => scan(prefill?.links);
      $("g-preset").onchange = () => scan(prefill?.links);
      if (prefill?.links?.length) scan(prefill.links);
      $("g-dl").onclick = async () => {
        const chks = $("g-list").querySelectorAll("input:checked");
        for (const c of chks) {
          const item = grabbed[Number(c.dataset.gi)];
          if (item) await api("/api/items", { method: "POST", body: JSON.stringify({ url: item.url, fileName: item.fileName, startImmediately: true }) });
        }
        closeModal();
        refreshState();
      };
    });
  }

  function openQueuesModal() {
    showModal("Zamanlayıcı ve Kuyruklar", `
      <div id="q-list" style="display:flex;flex-direction:column;gap:8px;"></div>
      <div class="row-inline">
        <input id="q-new-name" placeholder="Yeni kuyruk adı" style="flex:1;background:var(--bg-input);color:var(--text-primary);border:1px solid var(--border);border-radius:8px;padding:7px;" />
        <button class="btn-primary" id="q-create">Ekle</button>
      </div>
    `, () => {
      const renderQ = () => {
        $("q-list").innerHTML = (state.queues || []).map((q) => `<div class="info-banner" style="display:flex;justify-content:space-between;align-items:center;">
          <div><strong>${esc(q.name)}</strong> (${q.maxConcurrent} eşzamanlı)</div>
          <div class="row-inline">
            <button class="btn-secondary" data-qs="${esc(q.id)}">Başlat</button>
            <button class="btn-secondary" data-qp="${esc(q.id)}">Durdur</button>
          </div>
        </div>`).join("");
        $("q-list").querySelectorAll("[data-qs]").forEach((b) => b.onclick = () => api(`/api/queues/${b.dataset.qs}/start`, { method: "POST" }).then(refreshState));
        $("q-list").querySelectorAll("[data-qp]").forEach((b) => b.onclick = () => api(`/api/queues/${b.dataset.qp}/stop`, { method: "POST" }).then(refreshState));
      };
      renderQ();
      $("q-create").onclick = async () => {
        const name = $("q-new-name").value.trim();
        if (!name) return;
        await api("/api/queues", { method: "POST", body: JSON.stringify({ name, maxConcurrent: 3 }) });
        await refreshState();
        renderQ();
      };
    });
  }

  function openSettingsModal() {
    const s = state.settings || {};
    showModal("Ayarlar", `
      <div class="field"><label>Varsayılan Kayıt Klasörü</label><input id="s-dir" value="${esc(s.defaultSaveDirectory || "")}" /></div>
      <div class="row-2">
        <div class="field"><label>Varsayılan Bağlantı (1-32)</label><input id="s-conns" type="number" value="${s.maxConnectionsPerDownload || 8}" /></div>
        <div class="field"><label>Genel Hız Sınırı (KB/s, 0=Sınırsız)</label><input id="s-lim" type="number" value="${s.globalSpeedLimitKBps || 0}" /></div>
      </div>
      <div class="row-2">
        <div class="field"><label>Tema</label><select id="s-theme"><option value="dark" ${s.theme !== "light" ? "selected" : ""}>Koyu (Midnight)</option><option value="light" ${s.theme === "light" ? "selected" : ""}>Açık (Cloud)</option></select></div>
        <div class="field"><label>Dil</label><select id="s-lang"><option value="tr" ${s.language !== "en" ? "selected" : ""}>Türkçe</option><option value="en" ${s.language === "en" ? "selected" : ""}>English</option></select></div>
      </div>
      <div class="field"><label>Proxy URL (opsiyonel, ör: http://127.0.0.1:8080)</label><input id="s-proxy" value="${esc(s.proxyUrl || "")}" /></div>
      <label class="row-inline"><input type="checkbox" id="s-sub" ${s.useCategorySubfolders ? "checked" : ""}/> Kategoriye göre alt klasörlere ayır</label>
      <div class="row-inline" style="justify-content:flex-end;">
        <button class="btn-primary" id="s-save">Kaydet</button>
      </div>
    `, () => {
      $("s-save").onclick = async () => {
        const up = {
          ...s,
          defaultSaveDirectory: $("s-dir").value.trim(),
          maxConnectionsPerDownload: Number($("s-conns").value) || 8,
          globalSpeedLimitKBps: Number($("s-lim").value) || 0,
          theme: $("s-theme").value,
          language: $("s-lang").value,
          proxyUrl: $("s-proxy").value.trim(),
          useCategorySubfolders: $("s-sub").checked
        };
        await api("/api/settings", { method: "PUT", body: JSON.stringify(up) });
        closeModal();
        refreshState();
      };
    });
  }

  $("btn-add").onclick = () => openAddModal();
  $("btn-batch").onclick = openBatchModal;
  $("btn-grabber").onclick = () => openGrabberModal(null);
  $("btn-queues").onclick = openQueuesModal;
  $("btn-settings").onclick = openSettingsModal;
  $("btn-pause-all").onclick = () => api("/api/pause-all", { method: "POST" }).then(refreshState);
  $("btn-clear-done").onclick = () => api("/api/clear-completed", { method: "POST" }).then(refreshState);
  $("btn-theme").onclick = async () => {
    const next = state.settings?.theme === "light" ? "dark" : "light";
    await api("/api/settings", { method: "PUT", body: JSON.stringify({ ...state.settings, theme: next }) });
    refreshState();
  };
  $("btn-lang").onclick = async () => {
    const next = state.settings?.language === "en" ? "tr" : "en";
    await api("/api/settings", { method: "PUT", body: JSON.stringify({ ...state.settings, language: next }) });
    refreshState();
  };
  $("search-input").oninput = renderAll;

  document.querySelectorAll("[data-filter]").forEach((el) => {
    el.onclick = () => {
      activeFilter = el.getAttribute("data-filter");
      document.querySelectorAll("[data-filter]").forEach((x) => x.classList.toggle("active", x.getAttribute("data-filter") === activeFilter));
      renderAll();
    };
  });

  $("download-list").onclick = async (e) => {
    const btn = e.target.closest("[data-act]");
    if (!btn) return;
    const row = e.target.closest(".dl-row");
    const id = row?.dataset.id;
    if (!id) return;
    const act = btn.dataset.act;
    if (act === "detail") openDetailModal(id);
    else if (act === "start") await api(`/api/items/${id}/start`, { method: "POST" });
    else if (act === "pause") await api(`/api/items/${id}/pause`, { method: "POST" });
    else if (act === "open") await api(`/api/items/${id}/open`, { method: "POST" });
    else if (act === "del") await api(`/api/items/${id}`, { method: "DELETE" });
    refreshState();
  };

  async function refreshState() {
    state = await api("/api/state");
    renderAll();
  }

  setInterval(() => {
    speedHistory.shift();
    speedHistory.push(state.stats?.totalSpeedBps || 0);
    renderSparkline();
  }, 500);

  const es = new EventSource("/api/events");
  es.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === "state") refreshState();
      else if (msg.type === "external_download" && msg.data) openAddModal(msg.data);
      else if (msg.type === "external_grab" && msg.data) openGrabberModal(msg.data);
    } catch {}
  };

  refreshState().then(() => {
    const params = new URLSearchParams(location.search);
    const shared = params.get("addUrl");
    if (shared) openAddModal({ url: shared });
  });
})();
