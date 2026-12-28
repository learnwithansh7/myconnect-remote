(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  // ---- Smart Device Detection (Desktop Workspace vs Mobile Hub + Same-Host Loop Guard) ----
  const isMobileUA = (navigator.userAgentData && typeof navigator.userAgentData.mobile === "boolean")
    ? navigator.userAgentData.mobile
    : /Android|iPhone|iPad|iPod|Mobile/i.test(navigator.userAgent);
  const isDesktop = !isMobileUA && window.matchMedia("(pointer: fine)").matches && window.innerWidth >= 860;
  let isSameHostPC = false;

  if (isDesktop && (location.hostname === "127.0.0.1" || location.hostname === "localhost")) {
    location.replace("/pc");
    return;
  }
  if (isDesktop) {
    document.body.classList.add("desktop-mode");
  }

  async function detectSameHostPC() {
    if (!isDesktop) return;
    try {
      const ctrl = new AbortController();
      const t = setTimeout(() => ctrl.abort(), 500);
      await fetch("http://127.0.0.1:8765/api/health", { mode: "no-cors", signal: ctrl.signal });
      clearTimeout(t);
      isSameHostPC = true;
      const b = $("desktopHostBanner");
      if (b) b.classList.remove("hidden");
    } catch {
      isSameHostPC = false;
    }
  }
  if ($("btnDismissDesktopBanner")) {
    $("btnDismissDesktopBanner").onclick = () => $("desktopHostBanner").classList.add("hidden");
  }

  // Clear stale caches and force latest service worker so mobile browsers never show an old UI
  if ("caches" in window) {
    caches.keys().then((keys) => keys.forEach((k) => caches.delete(k))).catch(() => {});
  }
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.getRegistrations().then((regs) => {
      regs.forEach((r) => r.update().catch(() => {}));
    }).catch(() => {});
    navigator.serviceWorker.register("/web/sw.js?v=20261228v4").catch(() => {});
  }

  // ---- State ----
  let pc = null;
  let moveCh = null;
  let ctrlCh = null;
  let videoW = 1280;
  let videoH = 720;
  let captureKind = "ddagrab";
  let ctrlEnabled = true;

  // Transform (zoom & pan)
  let zoom = 1, panX = 0, panY = 0;
  const MIN_ZOOM = 1, MAX_ZOOM = 4;

  // Pointer & mouse state
  let virtualMouseOn = false;
  let trackpadMode = false;
  let dragLocked = false;
  let sensIdx = 1; // 0=Slow, 1=Normal, 2=Fast
  let sens = 1.0;
  let cursorX = 0.5, cursorY = 0.5;
  let lastTapMs = 0, lastTapX = 0.5, lastTapY = 0.5, lastTapClientX = -999, lastTapClientY = -999;
  let lastMoveMs = 0;
  let pendingMove = null;
  let moveRaf = false;

  // Stats
  let statsTimer = null;
  let prevBytes = 0;
  let prevFrames = 0;

  // UIBC binary opcodes
  const UIBC_MOVE = 0x01;
  const UIBC_DOWN = 0x02;
  const UIBC_UP = 0x03;
  const UIBC_CLICK = 0x04;
  const UIBC_SCROLL_V = 0x05;

  const clamp01 = (v) => Math.max(0, Math.min(1, v));

  function showView(id) {
    $("loginView").classList.toggle("hidden", id !== "login");
    $("hubView").classList.toggle("hidden", id !== "hub");
    $("viewerView").classList.toggle("hidden", id !== "viewer");
  }

  async function api(path, opts = {}) {
    const r = await fetch(path, { credentials: "same-origin", ...opts });
    if (r.status === 401 && !path.startsWith("/api/auth/")) {
      showView("login");
      throw new Error("Login required");
    }
    const ct = r.headers.get("content-type") || "";
    const data = ct.includes("application/json") ? await r.json() : await r.text();
    if (!r.ok) throw new Error(data.detail || "Request failed");
    return data;
  }

  // ---- Account Auth & Auto PC Detection ----
  let authMode = "login";
  $("mTabLogin").onclick = () => {
    authMode = "login";
    $("mTabLogin").className = "btn sm"; $("mTabReg").className = "btn secondary sm";
    $("nameInput").classList.add("hidden");
    $("btnLogin").textContent = "Sign In & Detect My PC";
    $("loginErr").textContent = "";
  };
  $("mTabReg").onclick = () => {
    authMode = "register";
    $("mTabReg").className = "btn sm"; $("mTabLogin").className = "btn secondary sm";
    $("nameInput").classList.remove("hidden");
    $("btnLogin").textContent = "Create Account & Detect PC";
    $("loginErr").textContent = "";
  };

  async function boot() {
    try {
      const me = await api("/api/auth/me");
      if (me.authenticated) {
        $("hubSub").textContent = `${me.email} · ${isDesktop ? "Desktop Workspace" : "Mobile Hub"} · Go WebRTC`;
        showView("hub");
        detectSameHostPC();
        if (me.pcs && me.pcs.length > 0) {
          $("noPcCard").style.display = "none";
          $("detectedPcCard").style.display = "block";
          renderHub(me.pcs[0]);
          loadFiles();
          loadPcStats();
          handleUrlQuickAction();
        } else {
          $("detectedPcCard").style.display = "none";
          $("noPcCard").style.display = "block";
          $("noPcHint").textContent = me.owns_this_pc
            ? "Your PC host is currently OFFLINE. Turn Hosting ON from the PC Dashboard (/pc)."
            : "Signed in as " + me.email + ". Open /pc on your computer and sign in with this exact email!";
        }
      } else {
        showView("login");
      }
    } catch {
      showView("login");
    }
  }

  function nativeBridge() {
    return window.MyConnectAndroid || null;
  }
  function nativeHaptic(kind) {
    try { const b = nativeBridge(); if (b && b.haptic) b.haptic(kind); } catch {}
  }
  let lastNotifPcName = "Windows PC";

  function updateMediaNotification(active, pcName) {
    if (pcName) lastNotifPcName = pcName;
    try {
      const b = nativeBridge();
      if (b && b.setSessionState) b.setSessionState(!!active, !!privacyOn, lastNotifPcName);
    } catch {}
    if (!("mediaSession" in navigator)) return;
    try {
      if (!active) {
        navigator.mediaSession.playbackState = "none";
        navigator.mediaSession.metadata = null;
        return;
      }
      navigator.mediaSession.metadata = new MediaMetadata({
        title: `MyConnect — ${pcName || "Windows PC"}`,
        artist: "Live screen · Tap to return",
        album: "Encrypted WebRTC",
        artwork: [{ src: "/web/icon.svg", sizes: "512x512", type: "image/svg+xml" }],
      });
      navigator.mediaSession.playbackState = "playing";
      navigator.mediaSession.setActionHandler("play", () => { window.mcSys("media_play"); });
      navigator.mediaSession.setActionHandler("pause", () => { window.mcSys("media_play"); });
      navigator.mediaSession.setActionHandler("stop", () => { disconnectViewer(); });
    } catch {}
  }

  let quickActionRan = false;
  function handleUrlQuickAction() {
    if (quickActionRan) return;
    quickActionRan = true;
    const params = new URLSearchParams(window.location.search);
    if (params.get("autoconnect") === "1") {
      setTimeout(() => connectViewer(), 120);
    } else if (params.get("action") === "privacy") {
      togglePrivacy();
    } else if (params.get("action") === "clip") {
      const c = $("clipText");
      if (c) { c.scrollIntoView({ behavior: "smooth" }); try { c.focus(); } catch {} }
    }
  }

  // Show 1-tap PWA "Install App" button when Chrome supports installing MyConnect to Home Screen
  let deferredInstall = null;
  window.addEventListener("beforeinstallprompt", (e) => {
    e.preventDefault();
    deferredInstall = e;
    const b = $("btnInstallApp");
    if (b) {
      b.classList.remove("hidden");
      b.onclick = async () => {
        if (!deferredInstall) return;
        deferredInstall.prompt();
        await deferredInstall.userChoice.catch(() => {});
        deferredInstall = null;
        b.classList.add("hidden");
      };
    }
  });

  $("btnRetryDetect").onclick = boot;

  function renderHub(dev) {
    $("hubDeviceName").textContent = dev.device_name || "Windows PC";
    $("hubDeviceMeta").textContent = `${dev.os} · ${dev.screen_width}×${dev.screen_height} · ${dev.capture}+${dev.encoder} · Online`;
    ctrlEnabled = !!dev.remote_control_enabled;
    $("hubCtrlBadge").textContent = ctrlEnabled ? "Control ON" : "Control PAUSED";
    $("hubCtrlBadge").style.color = ctrlEnabled ? "#86efac" : "#fde68a";
  }

  $("btnLogin").onclick = async () => {
    const email = $("emailInput").value.trim();
    const password = $("passInput").value;
    const totp_code = $("totpInput") ? $("totpInput").value.trim() : "";
    $("loginErr").textContent = "";
    const url = authMode === "login" ? "/api/auth/login" : "/api/auth/register";
    try {
      const r = await fetch(url, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          email,
          password,
          totp_code,
          display_name: $("nameInput").value.trim(),
          role: "mobile",
          device: navigator.userAgent.includes("Android") ? "Android Phone" : "Web Browser",
        }),
      });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) {
        if (data.requires_2fa && $("totpInput")) {
          $("totpInput").classList.remove("hidden");
          try { $("totpInput").focus(); } catch {}
        }
        throw new Error(data.detail || "Request failed");
      }
      $("passInput").value = "";
      if ($("totpInput")) { $("totpInput").value = ""; $("totpInput").classList.add("hidden"); }
      await boot();
    } catch (e) {
      $("loginErr").textContent = e.message;
    }
  };
  $("passInput").addEventListener("keydown", (e) => { if (e.key === "Enter") $("btnLogin").click(); });

  $("btnLogout").onclick = async () => {
    await disconnectViewer();
    await api("/api/auth/logout", { method: "POST" }).catch(() => {});
    showView("login");
  };

  $("btnToggleCtrl").onclick = async () => {
    const r = await api("/api/web/system/toggle_control", { method: "POST" });
    ctrlEnabled = r.remote_control_enabled;
    $("hubCtrlBadge").textContent = ctrlEnabled ? "Control ON" : "Control PAUSED";
    $("hubCtrlBadge").style.color = ctrlEnabled ? "#86efac" : "#fde68a";
  };

  async function loadPcStats() {
    try {
      const s = await api("/api/web/stats");
      const bat = s.battery_pct != null ? `Battery: ${s.battery_pct}%${s.battery_charging ? " ⚡" : ""}` : "AC Power";
      $("hubPcStats").textContent = `RAM Used: ${s.ram_used_pct ?? "-"}%  ·  Disk Free: ${s.disk_free_gb} GB  ·  ${bat}  ·  ${s.screen}`;
      ctrlEnabled = !!s.remote_control_enabled;
      $("hubCtrlBadge").textContent = ctrlEnabled ? "Control ON" : "Control PAUSED";
      $("hubCtrlBadge").style.color = ctrlEnabled ? "#86efac" : "#fde68a";
      $("pausedBanner").classList.toggle("hidden", ctrlEnabled);
      syncPrivacyUI(!!s.privacy_mode);
    } catch {}
  }

  let privacyOn = false;
  function syncPrivacyUI(on) {
    privacyOn = !!on;
    if ($("btnPrivacy")) {
      $("btnPrivacy").textContent = privacyOn ? "🛡️ Privacy: ON" : "🛡️ Privacy: OFF";
      $("btnPrivacy").className = privacyOn ? "btn sm" : "btn secondary sm";
    }
    if ($("mPrivacy")) {
      $("mPrivacy").classList.toggle("active", privacyOn);
    }
    if ($("privacyBanner")) {
      $("privacyBanner").classList.add("hidden");
    }
    // Arrow cursor ONLY appears when Virtual Mouse (or Trackpad mode) is explicitly launched!
    if (virtualMouseOn || trackpadMode) updateArrow();
    else arrowEl.classList.add("hidden");
    try {
      const b = nativeBridge();
      const connected = $("viewerScreen") && !$("viewerScreen").classList.contains("hidden");
      if (connected && b && b.setSessionState) b.setSessionState(true, !!privacyOn, lastNotifPcName);
    } catch {}
  }
  async function togglePrivacy(forceState) {
    try {
      const r = await api(
        typeof forceState === "boolean" ? "/api/web/system/privacy" : "/api/web/system/toggle_privacy",
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(typeof forceState === "boolean" ? { enabled: forceState } : {}),
        }
      );
      if (r && r.ok) {
        syncPrivacyUI(!!r.privacy_mode);
        showToast(r.privacy_mode ? "🛡️ Laptop screen is BLACK (Privacy ON)" : "Laptop screen restored", null, 2800);
      }
    } catch (e) {
      showToast("Privacy error: " + e.message, null, 3500);
    }
  }
  if ($("btnPrivacy")) $("btnPrivacy").onclick = () => togglePrivacy();
  if ($("privacyBanner")) $("privacyBanner").onclick = () => togglePrivacy(false);

  window.mcSys = async (action) => {
    try { await api(`/api/web/system/${encodeURIComponent(action)}`, { method: "POST" }); }
    catch (e) { console.warn(e); }
  };

  $("btnScreenshot").onclick = () => { window.open("/api/web/screenshot", "_blank"); };
  $("pausedBanner").onclick = async () => {
    const r = await api("/api/web/system/enable_control", { method: "POST" }).catch(() => null);
    if (r && r.ok) { ctrlEnabled = true; $("pausedBanner").classList.add("hidden"); }
  };

  $("btnLockPc").onclick = async () => {
    if (!confirm("Lock your Windows PC screen now? (Only use this if MyConnectService is installed, otherwise you cannot unlock remotely!)")) return;
    await api("/api/web/system/lock", { method: "POST" });
  };
  if ($("btnMonOff")) {
    $("btnMonOff").onclick = async () => {
      await api("/api/web/system/monitor_off", { method: "POST" });
      showToast("Physical laptop screen turned off (session stays live)", null, 2600);
    };
  }
  if ($("btnRestartPc")) {
    $("btnRestartPc").onclick = async () => {
      if (!confirm("Restart your Windows PC in 5 seconds?\n\nOnly do this when MyConnectService is installed (or someone is at home) so it reconnects automatically.")) return;
      await api("/api/web/system/restart", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ confirm: true }),
      });
    };
  }

  // ---- Files ----
  async function loadFiles() {
    try {
      const data = await api("/api/web/files/list");
      const el = $("filesList");
      if (!data.files.length) { el.textContent = "No files yet."; return; }
      el.innerHTML = data.files.slice(0, 12).map((f) => {
        const kb = f.size > 1048576 ? `${(f.size / 1048576).toFixed(1)} MB` : `${Math.max(1, Math.round(f.size / 1024))} KB`;
        return `<div class="file-row"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${escapeHtml(f.name)} (${kb})</span><a href="/api/web/files/download/${encodeURIComponent(f.name)}">Download</a></div>`;
      }).join("");
    } catch {}
  }

  function escapeHtml(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  let activeUploadXhr = null;
  async function uploadFile(file) {
    if (!file) return;
    if (activeUploadXhr) { try { activeUploadXhr.abort(); } catch {} }
    $("uploadProgRow").classList.remove("hidden");
    $("uploadProgBar").style.width = "0%";
    $("uploadStatus").textContent = `Uploading ${file.name} (0%)...`;
    const vu = $("viewerUpload"), vuLbl = $("vuLabel"), vuBar = $("vuBar");
    const inViewer = !$("viewerView").classList.contains("hidden");
    if (inViewer && vu) { vu.classList.remove("hidden"); vuLbl.textContent = `Sending ${file.name} · 0%`; vuBar.style.width = "0%"; }
    const t0 = performance.now();
    const fd = new FormData();
    fd.append("file", file);
    const xhr = new XMLHttpRequest();
    activeUploadXhr = xhr;
    xhr.open("POST", "/api/web/files/upload");
    xhr.withCredentials = true;
    xhr.upload.onprogress = (ev) => {
      if (!ev.lengthComputable) return;
      const pct = Math.round((ev.loaded / ev.total) * 100);
      const sec = Math.max(0.1, (performance.now() - t0) / 1000);
      const mbps = (ev.loaded / (1024 * 1024) / sec).toFixed(1);
      $("uploadProgBar").style.width = `${pct}%`;
      $("uploadStatus").textContent = `Uploading ${file.name} · ${pct}% (${mbps} MB/s)`;
      if (inViewer && vu) { vuBar.style.width = `${pct}%`; vuLbl.textContent = `Sending ${file.name} · ${pct}% (${mbps} MB/s)`; }
    };
    xhr.onload = () => {
      activeUploadXhr = null;
      try {
        const r = JSON.parse(xhr.responseText);
        if (xhr.status === 200 && r.ok) {
          $("uploadProgBar").style.width = "100%";
          $("uploadStatus").textContent = `Sent ${r.name} ✓ (sha256:${r.sha256})`;
          if (inViewer && vu) { vuBar.style.width = "100%"; vuLbl.textContent = `Sent ${r.name} ✓`; }
          loadFiles();
        } else {
          $("uploadStatus").textContent = "Upload failed: " + (r.detail || xhr.status);
          if (inViewer && vu) vuLbl.textContent = `Upload failed`;
        }
      } catch {
        $("uploadStatus").textContent = "Upload failed";
        if (inViewer && vu) vuLbl.textContent = `Upload failed`;
      }
      setTimeout(() => { $("uploadProgRow").classList.add("hidden"); if (vu) vu.classList.add("hidden"); }, 1800);
    };
    xhr.onabort = () => {
      activeUploadXhr = null;
      $("uploadStatus").textContent = "Upload cancelled";
      $("uploadProgRow").classList.add("hidden");
      if (vu) vu.classList.add("hidden");
    };
    xhr.onerror = () => {
      activeUploadXhr = null;
      $("uploadStatus").textContent = "Upload network error";
      $("uploadProgRow").classList.add("hidden");
      if (vu) vu.classList.add("hidden");
    };
    xhr.send(fd);
  }
  $("btnCancelUpload").onclick = () => { if (activeUploadXhr) activeUploadXhr.abort(); };

  $("dropzone").onclick = () => $("fileInput").click();
  $("fileInput").onchange = (e) => { uploadFile(e.target.files[0]); e.target.value = ""; };
  $("dropzone").ondragover = (e) => { e.preventDefault(); $("dropzone").style.borderColor = "#fff"; };
  $("dropzone").ondragleave = () => { $("dropzone").style.borderColor = "rgba(96,165,250,.55)"; };
  $("dropzone").ondrop = (e) => { e.preventDefault(); $("dropzone").style.borderColor = "rgba(96,165,250,.55)"; uploadFile(e.dataTransfer.files[0]); };

  // ---- Clipboard ----
  $("btnPushClip").onclick = async () => {
    try {
      await api("/api/web/clipboard", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text: $("clipText").value }),
      });
      $("clipStatus").textContent = "Sent to PC clipboard!";
    } catch (e) { $("clipStatus").textContent = e.message; }
  };
  $("btnPullClip").onclick = async () => {
    try {
      const r = await api("/api/web/clipboard");
      $("clipText").value = r.text || "";
      if (navigator.clipboard && r.text) navigator.clipboard.writeText(r.text).catch(() => {});
      $("clipStatus").textContent = "Pulled from PC clipboard!";
    } catch (e) { $("clipStatus").textContent = e.message; }
  };

  // ---- WebRTC Remote PC Viewer ----
  const videoEl = $("pcVideo");
  const hud = $("hudBadge");
  const arrowEl = $("arrowCursor");
  const tapDot = $("tapDot");

  function computeFitRect() {
    const vw = videoEl.clientWidth || window.innerWidth;
    const vh = videoEl.clientHeight || window.innerHeight;
    const vAsp = videoW / Math.max(1, videoH);
    const eAsp = vw / Math.max(1, vh);
    let fw, fh, fl, ft;
    if (eAsp > vAsp) { fh = vh; fw = vh * vAsp; fl = (vw - fw) / 2; ft = 0; }
    else { fw = vw; fh = vw / vAsp; fl = 0; ft = (vh - fh) / 2; }
    return { vw, vh, fw, fh, fl, ft };
  }

  function applyTransform() {
    const { vw, vh } = computeFitRect();
    const maxPanX = Math.max(0, vw * (zoom - 1));
    const maxPanY = Math.max(0, vh * (zoom - 1));
    panX = Math.max(-maxPanX, Math.min(0, panX));
    panY = Math.max(-maxPanY, Math.min(0, panY));
    videoEl.style.transform = `translate(${panX}px, ${panY}px) scale(${zoom})`;
    if (virtualMouseOn || trackpadMode) updateArrow();
  }

  function clientToNorm(clientX, clientY) {
    const rect = videoEl.getBoundingClientRect();
    const { fw, fh, fl, ft } = computeFitRect();
    // Exact mapping accounting for fullscreen cutout/offset + zoom/pan!
    const lx = (clientX - rect.left) / zoom;
    const ly = (clientY - rect.top) / zoom;
    const nx = (lx - fl) / Math.max(1, fw);
    const ny = (ly - ft) / Math.max(1, fh);
    if (nx < 0 || nx > 1 || ny < 0 || ny > 1) return null;
    return [nx, ny];
  }

  function normToClient(nx, ny) {
    const rect = videoEl.getBoundingClientRect();
    const { fw, fh, fl, ft } = computeFitRect();
    const lx = fl + nx * fw;
    const ly = ft + ny * fh;
    return [rect.left + lx * zoom, rect.top + ly * zoom];
  }

  function updateArrow() {
    const [cx, cy] = normToClient(cursorX, cursorY);
    arrowEl.style.transform = `translate(${cx - 2}px, ${cy - 2}px)`;
    arrowEl.classList.remove("hidden");
  }

  function flashTap(nx, ny) {
    const [cx, cy] = normToClient(nx, ny);
    tapDot.style.left = `${cx}px`;
    tapDot.style.top = `${cy}px`;
    tapDot.classList.remove("hidden");
    clearTimeout(flashTap._t);
    flashTap._t = setTimeout(() => tapDot.classList.add("hidden"), 200);
  }

  function packUibc(type, btnCode, count, x, y, data = 0) {
    const buf = new ArrayBuffer(8);
    const dv = new DataView(buf);
    const xu = Math.max(0, Math.min(65535, Math.round(clamp01(x) * 65535)));
    const yu = Math.max(0, Math.min(65535, Math.round(clamp01(y) * 65535)));
    dv.setUint8(0, type);
    dv.setUint8(1, ((count & 0x0f) << 4) | (btnCode & 0x03));
    dv.setUint16(2, xu, false);
    dv.setUint16(4, yu, false);
    dv.setInt16(6, data, false);
    return buf;
  }

  function sendMove(x, y) {
    // Immediate zero-rAF-delay send over unordered UDP DataChannel (~80 Hz cap)
    const now = performance.now();
    if (now - lastMoveMs < 12) return;
    lastMoveMs = now;
    const pkt = packUibc(UIBC_MOVE, 0, 1, x, y, 0);
    if (moveCh && moveCh.readyState === "open") moveCh.send(pkt);
    else if (ctrlCh && ctrlCh.readyState === "open") ctrlCh.send(pkt);
  }

  function sendUibcReliable(type, btnCode, count, x, y, data = 0) {
    if (ctrlCh && ctrlCh.readyState === "open") {
      ctrlCh.send(packUibc(type, btnCode, count, x, y, data));
    }
  }

  // Smart single-tap / double-tap dispatcher:
  // Tap 1 sends count=1 immediately (zero lag on single click).
  // Tap 2 within 430ms (and near Tap 1) sends ONE extra click (count=1) pinned to Tap 1's
  // EXACT pixel so Windows sees exactly 2 clicks (never a triple-click!) inside SM_CXDOUBLECLK (4px).
  function fireSmartLeftTap(now, x, y, clientX, clientY, pinDistPx) {
    const gap = now - lastTapMs;
    const near = pinDistPx === null || Math.hypot(clientX - lastTapClientX, clientY - lastTapClientY) <= pinDistPx;
    if (lastTapMs > 0 && gap > 0 && gap < 430 && near) {
      lastTapMs = 0;
      sendUibcReliable(UIBC_CLICK, 0, 1, lastTapX, lastTapY);
      nativeHaptic("double");
      showToast("Double Click", null, 700);
      return true;
    }
    lastTapMs = now;
    lastTapX = x;
    lastTapY = y;
    lastTapClientX = clientX;
    lastTapClientY = clientY;
    sendUibcReliable(UIBC_CLICK, 0, 1, x, y);
    return false;
  }

  function sendCtrlJson(obj) {
    if (ctrlCh && ctrlCh.readyState === "open") ctrlCh.send(JSON.stringify(obj));
  }

  async function enterFullscreen() {
    try {
      const el = document.documentElement;
      if (!document.fullscreenElement && el.requestFullscreen) {
        await el.requestFullscreen({ navigationUI: "hide" });
      }
      if (screen.orientation && screen.orientation.lock) {
        await screen.orientation.lock("landscape").catch(() => {});
      }
    } catch {}
    setTimeout(applyTransform, 120);
  }

  async function exitFullscreen() {
    try {
      if (document.fullscreenElement && document.exitFullscreen) {
        await document.exitFullscreen();
      }
      if (screen.orientation && screen.orientation.unlock) {
        screen.orientation.unlock();
      }
    } catch {}
  }

  let activeProfile = "balanced";
  let userDisconnected = false;
  let reconnectTimer = null;
  let audioOn = localStorage.getItem("mc_audio_on") !== "0";
  let autoClipOn = localStorage.getItem("mc_auto_clip") !== "0";
  let autoQOn = localStorage.getItem("mc_auto_q") !== "0";
  let autoKbdOn = !isDesktop; // disable mobile auto-keyboard popups on desktop browsers!
  let lastAutoClipText = "";
  let toastTimer = null;
  let prevLost = 0, prevRecvPkts = 0, slowStreak = 0, lastAutoSwitchAt = 0;

  function showToast(msg, onClick = null, ms = 3200) {
    const el = $("viewerToast");
    if (!el) return;
    el.textContent = msg;
    el.onclick = onClick ? () => { onClick(); el.classList.add("hidden"); } : null;
    el.classList.remove("hidden");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add("hidden"), ms);
  }

  function renderMonitorRow(monitors, activeIdx) {
    const row = $("monitorRow");
    if (!row) return;
    if (!Array.isArray(monitors) || monitors.length <= 1) {
      row.classList.add("hidden");
      row.innerHTML = "";
      return;
    }
    row.classList.remove("hidden");
    row.innerHTML = monitors.map((m) =>
      `<button data-midx="${m.index}" class="${m.index === activeIdx ? "active" : ""}">Display ${m.index + 1}</button>`
    ).join("");
    row.querySelectorAll("button").forEach((b) => {
      b.onclick = async () => {
        const idx = Number(b.dataset.midx);
        closeAllOverlays();
        await api("/api/web/monitor", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ monitor_idx: idx }),
        }).catch(() => {});
        renderMonitorRow(monitors, idx);
        showToast(`Switched to Display ${idx + 1}`, null, 2000);
      };
    });
  }
  let pcTextActive = false;
  let kbdOpen = false;
  let manualKbdOpen = false;
  let lastTapAtMs = 0;
  let kbdMode = localStorage.getItem("mc_kbd_mode") || "mini"; // "mini" | "phone"
  let miniKbdOpen = false;
  let mkShift = false;
  let mkSym = false;
  let mkScale = parseFloat(localStorage.getItem("mc_mk_scale") || "1.0");
  if (isNaN(mkScale) || mkScale < 0.7 || mkScale > 1.5) mkScale = 1.0;

  const audioEl = $("pcAudio");
  const smartKeyEl = $("smartKeyInput");
  const kbdBtn = $("kbdBtn");
  const typePill = $("typePill");
  const kbdStatus = $("kbdStatus");
  const miniKbdEl = $("miniKbd");
  const KBD_ANCHOR = " "; // ASCII space sentinel — 100% reliable on Gboard/Realme/SwiftKey!

  function syncQualityButtons() {
    $("qLow").classList.toggle("active", activeProfile === "low");
    $("qBal").classList.toggle("active", activeProfile === "balanced");
    $("qSharp").classList.toggle("active", activeProfile === "sharp");
    $("qUltra").classList.toggle("active", activeProfile === "ultra");
  }

  function showTypePill() {
    if (typePill) typePill.classList.add("hidden");
  }

  function setKbdUI(open) {
    kbdOpen = open;
    if (kbdBtn) kbdBtn.classList.toggle("active", open);
    if (kbdStatus) kbdStatus.classList.add("hidden");
    showTypePill(false);
  }

  function applyMiniKbdSize(save = true) {
    if (!miniKbdEl) return;
    const baseW = Math.round(390 * mkScale);
    const maxW = Math.max(240, window.innerWidth - 16);
    const w = Math.max(240, Math.min(maxW, baseW));
    const keyH = Math.round(Math.max(23, Math.min(44, 29 * mkScale)));
    const fsz = Math.round(Math.max(10, Math.min(16, 12 * mkScale)));
    miniKbdEl.style.width = `${w}px`;
    miniKbdEl.querySelectorAll(".mk-key").forEach((b) => {
      b.style.height = `${keyH}px`;
      b.style.fontSize = b.classList.contains("fn") ? `${Math.max(9, fsz - 1)}px` : `${fsz}px`;
    });
    if (save) localStorage.setItem("mc_mk_scale", mkScale.toFixed(2));
  }

  function clampMiniKbdPos() {
    if (!miniKbdEl) return;
    const r = miniKbdEl.getBoundingClientRect();
    if (r.width === 0) return;
    const x = Math.max(4, Math.min(window.innerWidth - r.width - 4, r.left));
    const y = Math.max(4, Math.min(window.innerHeight - r.height - 4, r.top));
    miniKbdEl.style.left = `${x}px`;
    miniKbdEl.style.top = `${y}px`;
    miniKbdEl.style.bottom = "auto";
    miniKbdEl.style.transform = "none";
  }

  function restoreMiniKbdPos() {
    if (!miniKbdEl) return;
    try {
      const saved = JSON.parse(localStorage.getItem("mc_mk_pos") || "null");
      if (saved && typeof saved.x === "number" && typeof saved.y === "number") {
        miniKbdEl.style.left = `${saved.x}px`;
        miniKbdEl.style.top = `${saved.y}px`;
        miniKbdEl.style.bottom = "auto";
        miniKbdEl.style.transform = "none";
        clampMiniKbdPos();
        return;
      }
    } catch {}
    miniKbdEl.style.left = "50%";
    miniKbdEl.style.top = "auto";
    miniKbdEl.style.bottom = "8px";
    miniKbdEl.style.transform = "translateX(-50%)";
  }

  function openMiniKeyboard(manual = false) {
    if (!miniKbdEl) return false;
    if (manual) manualKbdOpen = true;
    // Blur native Android keyboard so it doesn't cover half the screen!
    if (smartKeyEl) { try { smartKeyEl.blur(); } catch {} }
    renderMiniKeys();
    miniKbdEl.classList.remove("hidden");
    miniKbdOpen = true;
    applyMiniKbdSize(false);
    restoreMiniKbdPos();
    setKbdUI(true);
    return true;
  }

  function closeMiniKeyboard() {
    miniKbdOpen = false;
    if (miniKbdEl) miniKbdEl.classList.add("hidden");
  }

  function openMobileKeyboard(manual = false, forcePhone = false) {
    if (!forcePhone && kbdMode === "mini") {
      return openMiniKeyboard(manual);
    }
    closeMiniKeyboard();
    if (!smartKeyEl) return false;
    if (manual) manualKbdOpen = true;
    smartKeyEl.value = KBD_ANCHOR;
    try {
      smartKeyEl.focus({ preventScroll: true });
      smartKeyEl.setSelectionRange(1, 1);
    } catch {
      try { smartKeyEl.focus(); } catch {}
    }
    const focused = document.activeElement === smartKeyEl;
    setKbdUI(focused);
    if (!focused) {
      showTypePill(true);
    }
    return focused;
  }

  function closeMobileKeyboard() {
    manualKbdOpen = false;
    closeMiniKeyboard();
    setKbdUI(false);
    showTypePill(false);
    if (smartKeyEl) {
      try { smartKeyEl.blur(); } catch {}
    }
  }

  async function connectViewer(overrideProfile) {
    userDisconnected = false;
    clearTimeout(reconnectTimer);
    await enterFullscreen();
    showView("viewer");
    hud.classList.add("hidden"); // Pure clean screen by default — toggle in ≡ menu!
    zoom = 1; panX = 0; panY = 0; applyTransform();
    hud.textContent = "Connecting WebRTC...";
    activeProfile = overrideProfile || $("hubQuality").value || "balanced";
    syncQualityButtons();
    const profile = activeProfile;

    // Fetch live ICE servers (includes Cloudflare TURN if configured on PC!)
    let iceServers = [
      { urls: ["stun:stun.cloudflare.com:3478"] },
      { urls: ["stun:stun.l.google.com:19302"] },
    ];
    try {
      const cfg = await api("/api/web/config");
      if (Array.isArray(cfg.ice_servers) && cfg.ice_servers.length > 0) {
        iceServers = cfg.ice_servers;
      }
      renderMonitorRow(cfg.monitors || [], cfg.monitor_idx || 0);
    } catch {}

    // Unlock audio element inside user gesture so live PC audio plays immediately
    if (audioEl) {
      audioEl.muted = !audioOn;
      audioEl.play().catch(() => {});
    }

    pc = new RTCPeerConnection({ iceServers });
    pc.addTransceiver("video", { direction: "recvonly" });
    pc.addTransceiver("audio", { direction: "recvonly" });

    // Unordered UDP DataChannel for buttery MOUSE_MOVE (zero head-of-line blocking!)
    moveCh = pc.createDataChannel("move", { ordered: false, maxRetransmits: 0 });
    moveCh.binaryType = "arraybuffer";

    // Reliable ordered DataChannel for clicks, keys, shortcuts, clipboard, auto-keyboard focus
    ctrlCh = pc.createDataChannel("ctrl", { ordered: true });
    ctrlCh.binaryType = "arraybuffer";
    ctrlCh.onmessage = (ev) => {
      if (typeof ev.data !== "string") return;
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === "CONTROL_STATE") {
          ctrlEnabled = !!msg.remote_control_enabled;
          $("pausedBanner").classList.toggle("hidden", ctrlEnabled);
        } else if (msg.type === "PRIVACY_STATE") {
          syncPrivacyUI(!!msg.privacy_mode);
        } else if (msg.type === "CLIPBOARD_DATA") {
          $("qmInput").value = msg.text || "";
          if (navigator.clipboard && msg.text) navigator.clipboard.writeText(msg.text).catch(() => {});
        } else if (msg.type === "CLIPBOARD_AUTO") {
          if (!autoClipOn || !msg.text) return;
          lastAutoClipText = msg.text;
          if ($("clipText")) $("clipText").value = msg.text;
          if (navigator.clipboard) {
            navigator.clipboard.writeText(msg.text).then(() => {
              showToast(`📋 Copied from PC (${msg.text.length} chars)`, null, 2400);
            }).catch(() => {
              showToast(`📋 PC copied text — tap to copy`, () => {
                if (navigator.clipboard) navigator.clipboard.writeText(lastAutoClipText).catch(() => {});
                if ($("qmInput")) {
                  $("qmTitle").textContent = "Copied from PC";
                  $("qmInput").value = lastAutoClipText;
                  $("qmPull").classList.remove("hidden");
                  $("quickModal").classList.remove("hidden");
                  $("scrim").classList.remove("hidden");
                }
              }, 5000);
            });
          } else {
            showToast(`📋 PC copied (${msg.text.length} chars)`, null, 3000);
          }
        } else if (msg.type === "INPUT_FOCUS") {
          pcTextActive = !!msg.active;
          if (!autoKbdOn) return;
          if (msg.active) {
            // Try immediate auto-open; if Android blocks async focus, show the instant 1-tap pill!
            if (!kbdOpen) {
              const ok = Date.now() - lastTapAtMs < 4000 ? openMobileKeyboard(false) : false;
              if (!ok) showTypePill(true);
            }
          } else if (!manualKbdOpen) {
            closeMobileKeyboard();
          }
        }
      } catch {}
    };

    pc.ontrack = (ev) => {
      const stream = (ev.streams && ev.streams[0]) ? ev.streams[0] : new MediaStream([ev.track]);
      if (ev.track.kind === "audio") {
        if (audioEl) {
          audioEl.srcObject = stream;
          audioEl.muted = !audioOn;
          audioEl.play().catch(() => {});
        }
        return;
      }
      videoEl.srcObject = stream;
      videoEl.play().catch(() => {});
    };
    pc.onconnectionstatechange = () => {
      if (!pc) return;
      if (pc.connectionState === "failed" || pc.connectionState === "disconnected") {
        hud.classList.remove("hidden");
        hud.textContent = `Reconnecting WebRTC...`;
        if (!userDisconnected) {
          clearTimeout(reconnectTimer);
          reconnectTimer = setTimeout(() => {
            if (!userDisconnected) {
              try { if (pc) pc.close(); } catch {}
              pc = null;
              connectViewer(activeProfile);
            }
          }, 1500);
        }
      } else if (pc.connectionState === "connected") {
        // Keep user's clean screen preference
        if (hud.textContent.startsWith("Reconnecting")) hud.classList.add("hidden");
        updateMediaNotification(true, $("hubDeviceName") ? $("hubDeviceName").textContent : "Windows PC");
      }
    };

    const offer = await pc.createOffer();
    // Ask WebRTC for crisp interactive bitrate + low latency
    offer.sdp = offer.sdp.replace(
      /m=video (.*)\r\n/,
      "m=video $1\r\nb=AS:3500\r\n"
    );
    await pc.setLocalDescription(offer);
    await new Promise((resolve) => {
      if (pc.iceGatheringState === "complete") return resolve();
      const t = setTimeout(resolve, 1500);
      pc.onicegatheringstatechange = () => {
        if (pc.iceGatheringState === "complete") { clearTimeout(t); resolve(); }
      };
    });

    try {
      const ans = await api("/api/web/offer", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ sdp: pc.localDescription.sdp, type: pc.localDescription.type, profile }),
      });
      videoW = ans.width || 1280;
      videoH = ans.height || 720;
      captureKind = ans.capture || "ddagrab";
      ctrlEnabled = ans.remote_control_enabled !== false;
      $("pausedBanner").classList.toggle("hidden", ctrlEnabled);
      await pc.setRemoteDescription({ sdp: ans.sdp, type: ans.type });
      applyTransform();
      startStats();
    } catch (e) {
      hud.textContent = "Connect error: " + e.message;
    }
  }

  function startStats() {
    clearInterval(statsTimer);
    prevBytes = 0; prevFrames = 0; prevLost = 0; prevRecvPkts = 0; slowStreak = 0;
    statsTimer = setInterval(async () => {
      if (!pc) return;
      const stats = await pc.getStats().catch(() => null);
      let fps = 0, kbps = 0, lossPct = 0;
      if (stats) {
        stats.forEach((s) => {
          if (s.type === "inbound-rtp" && s.kind === "video") {
            const frames = s.framesDecoded || 0;
            const bytes = s.bytesReceived || 0;
            const lost = s.packetsLost || 0;
            const recv = s.packetsReceived || 0;
            fps = Math.max(0, frames - prevFrames);
            kbps = Math.max(0, Math.round(((bytes - prevBytes) * 8) / 1024));
            const dLost = Math.max(0, lost - prevLost);
            const dRecv = Math.max(0, recv - prevRecvPkts);
            if (dLost + dRecv > 0) lossPct = Math.round((dLost / (dLost + dRecv)) * 100);
            prevFrames = frames; prevBytes = bytes;
            prevLost = lost; prevRecvPkts = recv;
          }
        });
      }
      const pause = ctrlEnabled ? "" : " · PAUSED ON PC";
      hud.textContent = `${videoW}×${videoH} · ${fps}fps · ${kbps}kbps · loss ${lossPct}% · ${zoom.toFixed(1)}× · ${captureKind}${pause}`;
      hud.style.color = ctrlEnabled ? "#e2e8f0" : "#fde68a";

      // Adaptive Quality Guard: step down smoothly on sustained lag/loss (20s cooldown)
      if (autoQOn && activeProfile !== "low" && pc.connectionState === "connected" && Date.now() - lastAutoSwitchAt > 20000) {
        if ((fps > 0 && fps < 12) || lossPct > 12) {
          slowStreak++;
          if (slowStreak >= 3) {
            slowStreak = 0;
            lastAutoSwitchAt = Date.now();
            const nextProf = (activeProfile === "sharp" || activeProfile === "ultra") ? "balanced" : "low";
            const label = nextProf === "balanced" ? "720p" : "540p";
            showToast(`Slow network — switching to ${label} for smoothness`, null, 3500);
            try { pc.close(); } catch {}
            pc = null;
            connectViewer(nextProf);
          }
        } else {
          slowStreak = 0;
        }
      }
    }, 1000);
  }

  async function disconnectViewer() {
    userDisconnected = true;
    clearTimeout(reconnectTimer);
    clearInterval(statsTimer);
    closeMobileKeyboard();
    updateMediaNotification(false);
    if (dragLocked) { dragLocked = false; sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY); }
    if (pc) { try { pc.close(); } catch {} pc = null; }
    moveCh = null; ctrlCh = null;
    videoEl.srcObject = null;
    if (audioEl) audioEl.srcObject = null;
    await api("/api/web/disconnect", { method: "POST" }).catch(() => {});
    await exitFullscreen();
    closeAllOverlays();
    showView("hub");
  }

  $("btnConnectScreen").onclick = () => {
    if (isSameHostPC && !confirm("You appear to be on your Host PC.\n\nConnecting here will mirror this laptop into itself. Continue anyway?\n\n(Tip: Click Cancel and use 'Open PC Dashboard' instead.)")) {
      return;
    }
    connectViewer();
  };

  ["qLow", "qBal", "qSharp", "qUltra"].forEach((id) => {
    $(id).onclick = () => {
      const next = $(id).dataset.q;
      if (next === activeProfile) return;
      closeAllOverlays();
      if (pc) { try { pc.close(); } catch {} pc = null; }
      connectViewer(next);
    };
  });

  // ---- Video Touch, O+ Multi-Touch Gestures, Pinch-to-Zoom & Pan ----
  const UIBC_SCROLL_H = 0x06;
  const activePointers = new Map();
  let pinchStartDist = 0, pinchStartZoom = 1, pinchMid = [0, 0], panStart = [0, 0];
  let downInfo = null, dragging = false, lpTimer = null;
  let twoState = null;   // tracks 2-finger tap vs scroll vs pinch
  let threeState = null; // tracks 3-finger swipe & tap

  function avgCenter(pts) {
    let sx = 0, sy = 0;
    pts.forEach((p) => { sx += p.x; sy += p.y; });
    return [sx / Math.max(1, pts.length), sy / Math.max(1, pts.length)];
  }

  videoEl.addEventListener("pointerdown", (e) => {
    closeAllOverlays();
    videoEl.setPointerCapture(e.pointerId);
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    if (activePointers.size === 3) {
      clearTimeout(lpTimer);
      twoState = null;
      const pts = [...activePointers.values()];
      const [cx, cy] = avgCenter(pts);
      threeState = { sx: cx, sy: cy, t: Date.now(), fired: false };
      return;
    }

    if (activePointers.size === 2) {
      clearTimeout(lpTimer);
      if (dragging) { sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY); dragging = false; }
      const entries = [...activePointers.entries()];
      const [id1, a] = entries[0];
      const [id2, b] = entries[1];
      const dist = Math.hypot(b.x - a.x, b.y - a.y) || 1;
      const [cx, cy] = avgCenter([a, b]);
      pinchStartDist = dist;
      pinchStartZoom = zoom;
      pinchMid = [cx, cy];
      panStart = [panX, panY];
      twoState = {
        mode: "undecided", // "scroll" | "pinch"
        id1, id2,
        s1x: a.x, s1y: a.y,
        s2x: b.x, s2y: b.y,
        t: Date.now(),
        startDist: dist,
        scx: cx, scy: cy,
        lcx: cx, lcy: cy,
        accX: 0, accY: 0,
        moved: false,
      };
      return;
    }

    if (trackpadMode) {
      const now = Date.now();
      // Laptop-style Double-Tap & Drag: tapping twice and sliding selects text or drags windows!
      const doubleReady = lastTapMs > 0 && (now - lastTapMs) < 430;
      downInfo = { x: e.clientX, y: e.clientY, lx: e.clientX, ly: e.clientY, t: now, doubleReady, tpDragging: false };
      lpTimer = setTimeout(() => {
        if (downInfo && !downInfo.tpDragging && activePointers.size === 1) {
          const moved = Math.hypot(downInfo.lx - downInfo.x, downInfo.ly - downInfo.y);
          if (moved < 10) {
            sendUibcReliable(UIBC_CLICK, 1, 1, cursorX, cursorY);
            showToast("Right Click", null, 900);
            downInfo.rightFired = true;
          }
        }
      }, 520);
      return;
    }

    const n = clientToNorm(e.clientX, e.clientY);
    if (!n) return;
    cursorX = n[0]; cursorY = n[1];
    flashTap(cursorX, cursorY);
    if (virtualMouseOn) updateArrow();
    const now = Date.now();
    const doubleReady = lastTapMs > 0 && (now - lastTapMs) < 430 && Math.hypot(e.clientX - lastTapClientX, e.clientY - lastTapClientY) <= 30;
    downInfo = { x: e.clientX, y: e.clientY, nx: cursorX, ny: cursorY, t: now, doubleReady };
    dragging = false;
    lpTimer = setTimeout(() => {
      if (!dragging && activePointers.size === 1) {
        sendUibcReliable(UIBC_CLICK, 1, 1, cursorX, cursorY);
        dragging = true;
      }
    }, 520);
  });

  videoEl.addEventListener("pointermove", (e) => {
    if (!activePointers.has(e.pointerId)) return;
    activePointers.set(e.pointerId, { x: e.clientX, y: e.clientY });

    // 3-Finger Swipe Gestures (Task View / Show Desktop / Switch App)
    if (activePointers.size === 3 && threeState && !threeState.fired) {
      const [cx, cy] = avgCenter([...activePointers.values()]);
      const dx = cx - threeState.sx;
      const dy = cy - threeState.sy;
      if (Math.hypot(dx, dy) > 45) {
        threeState.fired = true;
        if (Math.abs(dy) > Math.abs(dx)) {
          if (dy < 0) {
            sendCtrlJson({ type: "HOTKEY", keys: ["win", "tab"] });
            showToast("Task View", null, 1300);
          } else {
            sendCtrlJson({ type: "HOTKEY", keys: ["win", "d"] });
            showToast("Show Desktop", null, 1300);
          }
        } else {
          if (dx > 0) {
            sendCtrlJson({ type: "HOTKEY", keys: ["alt", "tab"] });
            showToast("Switch App →", null, 1300);
          } else {
            sendCtrlJson({ type: "HOTKEY", keys: ["alt", "shift", "tab"] });
            showToast("← Prev App", null, 1300);
          }
        }
      }
      return;
    }

    // 2-Finger Smart Gesture: Scroll (parallel fingers) vs Pinch-to-Zoom (opposite fingers).
    // NEVER zooms while undecided — eliminates accidental zoom when scrolling!
    if (activePointers.size === 2 && twoState) {
      const a = activePointers.get(twoState.id1);
      const b = activePointers.get(twoState.id2);
      if (!a || !b) return;
      const dist = Math.hypot(b.x - a.x, b.y - a.y) || 1;
      const [cx, cy] = avgCenter([a, b]);
      const distDelta = Math.abs(dist - twoState.startDist);
      const centerDelta = Math.hypot(cx - twoState.scx, cy - twoState.scy);
      if (distDelta > 20 || centerDelta > 20) twoState.moved = true;

      if (twoState.mode === "undecided") {
        const dx1 = a.x - twoState.s1x, dy1 = a.y - twoState.s1y;
        const dx2 = b.x - twoState.s2x, dy2 = b.y - twoState.s2y;
        const m1 = Math.hypot(dx1, dy1);
        const m2 = Math.hypot(dx2, dy2);

        // Both fingers moving noticeably -> compare direction via dot product
        if (m1 > 8 && m2 > 8) {
          const dot = (dx1 * dx2 + dy1 * dy2) / (m1 * m2);
          if (dot > 0.20) {
            twoState.mode = "scroll";
            twoState.lcx = cx; twoState.lcy = cy;
          } else if (dot < -0.25 && distDelta > 26) {
            twoState.mode = "pinch";
            // Rebase pinch baseline cleanly so zoom never jumps
            pinchStartDist = dist;
            pinchStartZoom = zoom;
            pinchMid = [cx, cy];
            panStart = [panX, panY];
          }
        }
        // Fallback when one finger drags smoothly while the other pivots slightly
        if (twoState.mode === "undecided") {
          if (centerDelta > 18 && distDelta < 34) {
            twoState.mode = "scroll";
            twoState.lcx = cx; twoState.lcy = cy;
          } else if (distDelta > 42 && distDelta > centerDelta * 1.4) {
            twoState.mode = "pinch";
            pinchStartDist = dist;
            pinchStartZoom = zoom;
            pinchMid = [cx, cy];
            panStart = [panX, panY];
          }
        }
        // Do NOT zoom or scroll until locked in!
        if (twoState.mode === "undecided") return;
      }

      if (twoState.mode === "scroll") {
        // Aim Windows cursor directly under the two fingers so the RIGHT pane/window scrolls!
        const mn = clientToNorm(cx, cy);
        if (mn) {
          cursorX = mn[0]; cursorY = mn[1];
          if (!twoState.aimed) {
            twoState.aimed = true;
            if (moveCh && moveCh.readyState === "open") moveCh.send(packUibc(UIBC_MOVE, 0, 1, cursorX, cursorY, 0));
            else if (ctrlCh && ctrlCh.readyState === "open") ctrlCh.send(packUibc(UIBC_MOVE, 0, 1, cursorX, cursorY, 0));
          }
        }
        const stepY = cy - twoState.lcy;
        const stepX = cx - twoState.lcx;
        twoState.accY += stepY;
        // Axis lock: suppress accidental horizontal wobble during vertical scroll
        if (Math.abs(stepX) > Math.abs(stepY) * 1.4) {
          twoState.accX += stepX;
        }
        if (Math.abs(twoState.accY) >= 12) {
          const ticks = Math.max(-4, Math.min(4, Math.round(twoState.accY / 12)));
          twoState.accY -= ticks * 12;
          sendUibcReliable(UIBC_SCROLL_V, 0, 1, cursorX, cursorY, ticks);
        }
        if (Math.abs(twoState.accX) >= 22) {
          const hticks = Math.max(-3, Math.min(3, Math.round(twoState.accX / 22)));
          twoState.accX -= hticks * 22;
          sendUibcReliable(UIBC_SCROLL_H, 0, 1, cursorX, cursorY, -hticks);
        }
        twoState.lcx = cx; twoState.lcy = cy;
        return;
      }

      // Locked in "pinch" mode
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, pinchStartZoom * (dist / pinchStartDist)));
      const factor = nextZoom / pinchStartZoom;
      panX = (panStart[0] - pinchMid[0]) * factor + cx;
      panY = (panStart[1] - pinchMid[1]) * factor + cy;
      zoom = nextZoom;
      applyTransform();
      twoState.lcx = cx; twoState.lcy = cy;
      return;
    }

    if (!downInfo) return;
    if (trackpadMode) {
      const { vw, vh } = computeFitRect();
      const moveFromStart = Math.hypot(e.clientX - downInfo.x, e.clientY - downInfo.y);
      if (downInfo.doubleReady && !downInfo.tpDragging && moveFromStart > 6) {
        clearTimeout(lpTimer);
        downInfo.tpDragging = true;
        sendUibcReliable(UIBC_DOWN, 0, 1, cursorX, cursorY);
        showToast("Selecting / Dragging...", null, 900);
      }
      if (moveFromStart > 10) clearTimeout(lpTimer);
      const dx = ((e.clientX - downInfo.lx) * sens) / (Math.max(1, vw) * 0.65 * zoom);
      const dy = ((e.clientY - downInfo.ly) * sens) / (Math.max(1, vh) * 0.65 * zoom);
      downInfo.lx = e.clientX; downInfo.ly = e.clientY;
      cursorX = clamp01(cursorX + dx);
      cursorY = clamp01(cursorY + dy);
      updateArrow();
      sendMove(cursorX, cursorY);
      return;
    }

    const n = clientToNorm(e.clientX, e.clientY);
    if (!n) return;
    cursorX = n[0]; cursorY = n[1];
    if (virtualMouseOn) updateArrow();
    const dist = Math.hypot(e.clientX - downInfo.x, e.clientY - downInfo.y);
    if (dist > 10) clearTimeout(lpTimer);
    if (downInfo.doubleReady && dist > 14 && !dragging) {
      dragging = true;
      sendUibcReliable(UIBC_DOWN, 0, 1, lastTapX, lastTapY);
    } else if (dragging) {
      sendMove(cursorX, cursorY);
    } else {
      // Single-finger slide ONLY moves cursor — NEVER holds Left Click down (zero accidental selection!)
      sendMove(cursorX, cursorY);
    }
  });

  function endPointer(e) {
    const hadThree = activePointers.size === 3 && threeState;
    const hadTwo = activePointers.size === 2 && twoState;
    activePointers.delete(e.pointerId);

    if (hadThree) {
      const ts = threeState;
      if (!ts.fired && Date.now() - ts.t < 320) {
        // 3-finger tap: open circular radial menu right on screen!
        openRadialMenu();
      }
      threeState = null;
      downInfo = null;
      return;
    }
    if (hadTwo) {
      if (e.type === "pointerup" && !twoState.moved && Date.now() - twoState.t < 380) {
        lastTapMs = 0;
        sendUibcReliable(UIBC_CLICK, 0, 2, cursorX, cursorY);
        showToast("Double Click", null, 900);
      }
      twoState = null;
      downInfo = null;
      return;
    }
    if (activePointers.size >= 1) return;
    clearTimeout(lpTimer);
    if (!downInfo) return;
    if (trackpadMode) {
      if (downInfo.tpDragging) {
        sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY);
        lastTapMs = 0;
      } else if (!downInfo.rightFired) {
        const dt = Date.now() - downInfo.t;
        const dist = Math.hypot(e.clientX - downInfo.x, e.clientY - downInfo.y);
        if (dt < 360 && dist < 16) {
          const now = Date.now();
          lastTapAtMs = now;
          fireSmartLeftTap(now, cursorX, cursorY, e.clientX, e.clientY, null);
          if (autoKbdOn && pcTextActive && !kbdOpen) openMobileKeyboard(false);
        }
      }
    } else if (dragging) {
      sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY);
      lastTapMs = 0;
    } else {
      const now = Date.now();
      const dt = now - downInfo.t;
      const dist = Math.hypot(e.clientX - downInfo.x, e.clientY - downInfo.y);
      // Only click on genuine taps — sliding never triggers stray clicks or text selection!
      if (dt < 360 && dist < 18) {
        lastTapAtMs = now;
        fireSmartLeftTap(now, cursorX, cursorY, e.clientX, e.clientY, 30);
        if (autoKbdOn && pcTextActive && !kbdOpen) {
          openMobileKeyboard(false);
        }
      }
    }
    dragging = false; downInfo = null;
  }
  videoEl.addEventListener("pointerup", endPointer);
  videoEl.addEventListener("pointercancel", endPointer);
  // Stop Android Chrome from hijacking 2-finger / 3-finger touch gestures!
  videoEl.addEventListener("touchstart", (e) => { if (e.touches.length >= 2) e.preventDefault(); }, { passive: false });
  videoEl.addEventListener("touchmove", (e) => { e.preventDefault(); }, { passive: false });

  // Desktop mouse wheel on viewer too
  videoEl.addEventListener("wheel", (e) => {
    e.preventDefault();
    sendUibcReliable(UIBC_SCROLL_V, 0, 1, cursorX, cursorY, e.deltaY < 0 ? 3 : -3);
  }, { passive: false });

  // ---- Realistic Ergonomic Translucent Virtual Mouse with Linked Arrow ----
  const vMouse = $("vMouse");
  const vmLeft = $("vmLeft");
  const vmRight = $("vmRight");
  const vmLockBadge = $("vmLockBadge");
  const vmTether = $("vmTether");

  const VM_SIZES = [
    { label: "XS", w: 74, h: 110 },
    { label: "S", w: 86, h: 128 },
    { label: "M", w: 102, h: 152 },
  ];
  const VM_DISTS = [18, 28, 42];        // tighter arrow distance ahead of nose (px)
  const VM_ALPHAS = [0.28, 0.42, 0.62]; // sleek glass opacity steps

  let vmSizeIdx = parseInt(localStorage.getItem("mc_vm_size") || "0", 10);
  if (isNaN(vmSizeIdx) || vmSizeIdx < 0 || vmSizeIdx > 2) vmSizeIdx = 0;
  let vmDistIdx = parseInt(localStorage.getItem("mc_vm_dist") || "1", 10);
  if (isNaN(vmDistIdx) || vmDistIdx < 0 || vmDistIdx > 2) vmDistIdx = 1;
  let vmAlphaIdx = parseInt(localStorage.getItem("mc_vm_alpha") || "1", 10);
  if (isNaN(vmAlphaIdx) || vmAlphaIdx < 0 || vmAlphaIdx > 2) vmAlphaIdx = 1;
  let vmLinked = localStorage.getItem("mc_vm_linked") !== "0"; // default TRUE: arrow moves WITH the mouse!

  function applyVmPrefs() {
    if (!vMouse) return;
    const sz = VM_SIZES[vmSizeIdx];
    const alpha = VM_ALPHAS[vmAlphaIdx];
    vMouse.style.width = `${sz.w}px`;
    vMouse.style.height = `${sz.h}px`;
    vMouse.style.background = `radial-gradient(circle at 50% 18%, rgba(96,165,250,${(alpha * 0.48).toFixed(2)}), transparent 55%), linear-gradient(180deg, rgba(16,24,42,${alpha.toFixed(2)}), rgba(6,10,18,${Math.max(0.22, alpha - 0.04).toFixed(2)}))`;
    if ($("vmSizeBtn")) $("vmSizeBtn").textContent = sz.label;
    if ($("vmLinkBtn")) $("vmLinkBtn").classList.toggle("on", vmLinked);
    if ($("vmHint")) $("vmHint").textContent = vmLinked ? "Move" : "Slide";
  }

  function restoreVmPos() {
    try {
      const saved = JSON.parse(localStorage.getItem("mc_vm_pos") || "null");
      if (saved && typeof saved.left === "number" && typeof saved.top === "number") {
        vMouse.style.left = `${saved.left}px`;
        vMouse.style.top = `${saved.top}px`;
        vMouse.style.bottom = "auto";
        vMouse.style.transform = "none";
        return;
      }
    } catch {}
    const sz = VM_SIZES[vmSizeIdx];
    vMouse.style.left = `${Math.round(window.innerWidth / 2 - sz.w / 2)}px`;
    vMouse.style.top = `${Math.round(window.innerHeight * 0.56)}px`;
    vMouse.style.bottom = "auto";
    vMouse.style.transform = "none";
  }

  // Sync the real Windows PC arrow cursor to the fixed distance ahead of the mouse nose!
  function syncArrowToMouse(sendMoveNow = true) {
    if (!vMouse || !virtualMouseOn || !vmLinked) {
      if (vmTether) vmTether.classList.add("hidden");
      return;
    }
    const r = vMouse.getBoundingClientRect();
    const noseX = r.left + r.width / 2;
    const noseY = r.top;
    const dist = VM_DISTS[vmDistIdx];
    const arrowX = Math.max(1, Math.min(window.innerWidth - 2, noseX));
    const arrowY = Math.max(1, Math.min(window.innerHeight - 2, noseY - dist));

    // Draw subtle glowing hairline tether from nose to arrow tip
    if (vmTether) {
      const h = Math.max(0, noseY - arrowY);
      vmTether.style.left = `${noseX - 0.75}px`;
      vmTether.style.top = `${arrowY}px`;
      vmTether.style.height = `${h}px`;
      vmTether.classList.toggle("hidden", h < 4);
    }

    // Place crisp SVG arrow directly at tip
    arrowEl.style.transform = `translate(${arrowX - 2}px, ${arrowY - 2}px)`;
    arrowEl.classList.remove("hidden");

    // Map screen pixel to exact normalized Windows PC coordinate (handles letterbox + zoom/pan!)
    const n = clientToNorm(arrowX, arrowY);
    if (n) {
      cursorX = n[0];
      cursorY = n[1];
      if (sendMoveNow) sendMove(cursorX, cursorY);
    }
  }

  function setVirtualMouse(on) {
    virtualMouseOn = on;
    vMouse.classList.toggle("hidden", !on);
    if ($("mVirtualMouse")) $("mVirtualMouse").textContent = on ? "Virtual Mouse: ON" : "Virtual Mouse: OFF";
    if ($("mouseBtn")) $("mouseBtn").classList.toggle("active", !!on);
    if (on) {
      applyVmPrefs();
      restoreVmPos();
      if (vmLinked) syncArrowToMouse(true);
      else updateArrow();
    } else {
      if (vmTether) vmTether.classList.add("hidden");
      if (dragLocked) { dragLocked = false; vmLeft.classList.remove("active"); vmLockBadge.classList.add("hidden"); sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY); }
      if (!trackpadMode) arrowEl.classList.add("hidden");
    }
  }

  // Stop mini-bar buttons from triggering body drag
  document.querySelectorAll(".vm-mini-btn").forEach((b) => {
    b.addEventListener("pointerdown", (e) => { e.stopPropagation(); });
  });
  $("vmClose").onclick = (e) => { e.stopPropagation(); setVirtualMouse(false); };
  $("vmSizeBtn").onclick = (e) => {
    e.stopPropagation();
    vmSizeIdx = (vmSizeIdx + 1) % VM_SIZES.length;
    localStorage.setItem("mc_vm_size", String(vmSizeIdx));
    applyVmPrefs();
    syncArrowToMouse(false);
  };
  $("vmDistBtn").onclick = (e) => {
    e.stopPropagation();
    vmDistIdx = (vmDistIdx + 1) % VM_DISTS.length;
    localStorage.setItem("mc_vm_dist", String(vmDistIdx));
    syncArrowToMouse(true);
    showToast(`Arrow distance: ${VM_DISTS[vmDistIdx]}px`, null, 1200);
  };
  $("vmAlphaBtn").onclick = (e) => {
    e.stopPropagation();
    vmAlphaIdx = (vmAlphaIdx + 1) % VM_ALPHAS.length;
    localStorage.setItem("mc_vm_alpha", String(vmAlphaIdx));
    applyVmPrefs();
  };
  $("vmLinkBtn").onclick = (e) => {
    e.stopPropagation();
    vmLinked = !vmLinked;
    localStorage.setItem("mc_vm_linked", vmLinked ? "1" : "0");
    applyVmPrefs();
    if (vmLinked) syncArrowToMouse(true);
    else if (vmTether) vmTether.classList.add("hidden");
    showToast(vmLinked ? "Linked Arrow: ON (move mouse = move arrow)" : "Trackpad Mode: ON (slide palm)", null, 1800);
  };

  // Left Button — TRUE real-mouse behavior:
  //   • Tap: Left Click (double-tap = Double Click)
  //   • Press & Drag directly on L: Holds Left Button down + moves mouse & arrow to highlight text or drag windows!
  //   • Press & Hold STILL (520ms): Toggles DRAG LOCK for one-hand convenience.
  let lHold = null, lHeld = false, lDrag = null;
  vmLeft.addEventListener("contextmenu", (e) => e.preventDefault());
  vmLeft.addEventListener("pointerdown", (e) => {
    e.preventDefault(); e.stopPropagation();
    vmLeft.setPointerCapture(e.pointerId);
    const inDoubleWindow = lastTapMs > 0 && (Date.now() - lastTapMs) < 430;
    if (vmLinked && !inDoubleWindow) syncArrowToMouse(true);
    const r = vMouse.getBoundingClientRect();
    lHeld = false;
    lDrag = {
      sx: e.clientX, sy: e.clientY,
      lx: e.clientX, ly: e.clientY,
      startLeft: r.left, startTop: r.top,
      dragging: false,
      downSent: false,
    };
    vmLeft.classList.add("active");
    lHold = setTimeout(() => {
      if (!lDrag || lDrag.dragging) return;
      lHeld = true;
      dragLocked = !dragLocked;
      vmLeft.classList.toggle("active", dragLocked);
      vmLockBadge.classList.toggle("hidden", !dragLocked);
      sendUibcReliable(dragLocked ? UIBC_DOWN : UIBC_UP, 0, 1, cursorX, cursorY);
    }, 520);
  });
  vmLeft.addEventListener("pointermove", (e) => {
    if (!lDrag) return;
    e.preventDefault(); e.stopPropagation();
    const moveDist = Math.hypot(e.clientX - lDrag.sx, e.clientY - lDrag.sy);
    if (!lDrag.dragging && moveDist > 12) {
      clearTimeout(lHold);
      lDrag.dragging = true;
      // Hold Windows Left Mouse Button down immediately if not already locked!
      if (!dragLocked && !lDrag.downSent) {
        lDrag.downSent = true;
        sendUibcReliable(UIBC_DOWN, 0, 1, cursorX, cursorY);
      }
    }
    if (!lDrag.dragging) return;
    if (vmLinked) {
      const r = vMouse.getBoundingClientRect();
      const minX = -r.width * 0.42;
      const maxX = window.innerWidth - r.width * 0.58;
      const minY = VM_DISTS[vmDistIdx] * 0.3;
      const maxY = window.innerHeight - 28;
      const nx = Math.max(minX, Math.min(maxX, lDrag.startLeft + (e.clientX - lDrag.sx)));
      const ny = Math.max(minY, Math.min(maxY, lDrag.startTop + (e.clientY - lDrag.sy)));
      vMouse.style.left = `${nx}px`;
      vMouse.style.top = `${ny}px`;
      syncArrowToMouse(true);
    } else {
      const dx = ((e.clientX - lDrag.lx) * sens) / (170 * zoom);
      const dy = ((e.clientY - lDrag.ly) * sens) / (110 * zoom);
      lDrag.lx = e.clientX; lDrag.ly = e.clientY;
      cursorX = clamp01(cursorX + dx);
      cursorY = clamp01(cursorY + dy);
      updateArrow();
      sendMove(cursorX, cursorY);
    }
  });
  function endVmLeft(e) {
    if (!lDrag) return;
    e.preventDefault(); e.stopPropagation();
    clearTimeout(lHold);
    const st = lDrag;
    lDrag = null;
    if (st.dragging) {
      if (vmLinked) {
        const r = vMouse.getBoundingClientRect();
        localStorage.setItem("mc_vm_pos", JSON.stringify({ left: Math.round(r.left), top: Math.round(r.top) }));
      }
      if (st.downSent && !dragLocked) {
        sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY);
      }
      if (!dragLocked) vmLeft.classList.remove("active");
      return;
    }
    if (lHeld) return;
    if (dragLocked) {
      dragLocked = false; vmLeft.classList.remove("active"); vmLockBadge.classList.add("hidden");
      sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY);
    } else {
      const now = Date.now();
      fireSmartLeftTap(now, cursorX, cursorY, e.clientX, e.clientY, null);
      setTimeout(() => { if (!dragLocked && !lDrag) vmLeft.classList.remove("active"); }, 90);
    }
  }
  vmLeft.addEventListener("pointerup", endVmLeft);
  vmLeft.addEventListener("pointercancel", () => {
    clearTimeout(lHold);
    if (lDrag && lDrag.downSent && !dragLocked) {
      sendUibcReliable(UIBC_UP, 0, 1, cursorX, cursorY);
    }
    lDrag = null;
    if (!dragLocked) vmLeft.classList.remove("active");
  });

  // Right click
  vmRight.addEventListener("contextmenu", (e) => e.preventDefault());
  vmRight.addEventListener("pointerdown", (e) => {
    e.preventDefault(); e.stopPropagation();
    if (vmLinked) syncArrowToMouse(true);
    sendUibcReliable(UIBC_CLICK, 1, 1, cursorX, cursorY);
    vmRight.classList.add("ractive");
    setTimeout(() => vmRight.classList.remove("ractive"), 90);
  });

  // Center Scroll Wheel
  let wLastY = 0, wAccum = 0;
  $("vmWheel").addEventListener("pointerdown", (e) => {
    e.preventDefault(); e.stopPropagation();
    $("vmWheel").setPointerCapture(e.pointerId);
    if (vmLinked) syncArrowToMouse(true);
    wLastY = e.clientY; wAccum = 0;
  });
  $("vmWheel").addEventListener("pointermove", (e) => {
    if (!e.buttons) return;
    e.stopPropagation();
    wAccum += wLastY - e.clientY; wLastY = e.clientY;
    if (Math.abs(wAccum) >= 10) {
      const ticks = Math.round(wAccum / 10);
      wAccum -= ticks * 10;
      sendUibcReliable(UIBC_SCROLL_V, 0, 1, cursorX, cursorY, ticks);
    }
  });

  // Mouse Body Palm:
  //   - Linked Mode (default): dragging moves the WHOLE virtual mouse AND glides the arrow right ahead of its nose!
  //   - Trackpad Mode: sliding glides cursor relatively while mouse body stays parked.
  let pTouch = null;
  $("vmPad").addEventListener("pointerdown", (e) => {
    if (e.target.closest(".vm-mini-btn")) return;
    e.preventDefault(); e.stopPropagation();
    $("vmPad").setPointerCapture(e.pointerId);
    const r = vMouse.getBoundingClientRect();
    pTouch = {
      lx: e.clientX, ly: e.clientY,
      sx: e.clientX, sy: e.clientY,
      startLeft: r.left, startTop: r.top,
      t: Date.now(),
    };
  });
  $("vmPad").addEventListener("pointermove", (e) => {
    if (!pTouch) return;
    e.stopPropagation();
    if (vmLinked) {
      const r = vMouse.getBoundingClientRect();
      // Allow tail to tuck slightly past bottom/sides so arrow tip can hit EVERY pixel & taskbar!
      const minX = -r.width * 0.42;
      const maxX = window.innerWidth - r.width * 0.58;
      const minY = VM_DISTS[vmDistIdx] * 0.3;
      const maxY = window.innerHeight - 28;
      const nx = Math.max(minX, Math.min(maxX, pTouch.startLeft + (e.clientX - pTouch.sx)));
      const ny = Math.max(minY, Math.min(maxY, pTouch.startTop + (e.clientY - pTouch.sy)));
      vMouse.style.left = `${nx}px`;
      vMouse.style.top = `${ny}px`;
      syncArrowToMouse(true);
    } else {
      const dx = ((e.clientX - pTouch.lx) * sens) / (170 * zoom);
      const dy = ((e.clientY - pTouch.ly) * sens) / (110 * zoom);
      pTouch.lx = e.clientX; pTouch.ly = e.clientY;
      cursorX = clamp01(cursorX + dx);
      cursorY = clamp01(cursorY + dy);
      updateArrow();
      sendMove(cursorX, cursorY);
    }
  });
  $("vmPad").addEventListener("pointerup", (e) => {
    if (!pTouch) return;
    e.stopPropagation();
    const dt = Date.now() - pTouch.t;
    const dist = Math.hypot(e.clientX - pTouch.sx, e.clientY - pTouch.sy);
    if (vmLinked) {
      const r = vMouse.getBoundingClientRect();
      localStorage.setItem("mc_vm_pos", JSON.stringify({ left: Math.round(r.left), top: Math.round(r.top) }));
    }
    if (dt < 320 && dist < 14) {
      fireSmartLeftTap(Date.now(), cursorX, cursorY, e.clientX, e.clientY, null);
    }
    pTouch = null;
  });

  // ---- O+ Connect Floating Ball & Circular Radial Menu ----
  function closeAllOverlays() {
    if ($("radialMenu")) $("radialMenu").classList.add("hidden");
    if ($("qualitySheet")) $("qualitySheet").classList.add("hidden");
    if ($("mediaSheet")) $("mediaSheet").classList.add("hidden");
    if ($("gestureSheet")) $("gestureSheet").classList.add("hidden");
    $("menuBox").classList.add("hidden");
    $("shortcutsBox").classList.add("hidden");
    $("quickModal").classList.add("hidden");
    $("scrim").classList.add("hidden");
  }

  function openRadialMenu() {
    const box = $("menuBox");
    if (!box) return;
    const isHidden = box.classList.contains("hidden");
    closeAllOverlays();
    if (isHidden) {
      syncOplusSettingsUI();
      box.classList.remove("hidden");
      if ($("scrim")) $("scrim").classList.remove("hidden");
    }
  }

  // Wire bottom-right floating Mouse button (Keyboard #kbdBtn is wired below)
  const mouseBtn = $("mouseBtn");
  if (mouseBtn) {
    mouseBtn.addEventListener("pointerdown", (e) => { e.stopPropagation(); });
    mouseBtn.addEventListener("click", (e) => {
      e.stopPropagation();
      setVirtualMouse(!virtualMouseOn);
    });
  }

  // Draggable floating ≡ ball (tap = open Circular Menu, drag = move anywhere!)
  let fabDrag = null, fabMoved = false;
  $("menuBtn").addEventListener("pointerdown", (e) => {
    e.stopPropagation();
    $("menuBtn").setPointerCapture(e.pointerId);
    const r = $("menuBtn").getBoundingClientRect();
    fabDrag = { sx: e.clientX, sy: e.clientY, left: r.left, top: r.top };
    fabMoved = false;
  });
  $("menuBtn").addEventListener("pointermove", (e) => {
    if (!fabDrag) return;
    if (Math.hypot(e.clientX - fabDrag.sx, e.clientY - fabDrag.sy) > 8) fabMoved = true;
    if (!fabMoved) return;
    const x = Math.max(4, Math.min(window.innerWidth - 50, fabDrag.left + (e.clientX - fabDrag.sx)));
    const y = Math.max(4, Math.min(window.innerHeight - 50, fabDrag.top + (e.clientY - fabDrag.sy)));
    $("menuBtn").style.left = `${x}px`; $("menuBtn").style.right = "auto";
    $("menuBtn").style.top = `${y}px`; $("menuBtn").style.transform = "none";
  });
  $("menuBtn").addEventListener("pointerup", () => {
    const moved = fabMoved;
    fabDrag = null; fabMoved = false;
    if (!moved) openRadialMenu();
  });

  // Wire all 8 circular bubbles + center close + sub-sheets
  if ($("radClose")) $("radClose").onclick = closeAllOverlays;
  if ($("radKbd")) $("radKbd").onclick = () => { closeAllOverlays(); openMobileKeyboard(true); };
  if ($("radMouse")) $("radMouse").onclick = () => { closeAllOverlays(); setVirtualMouse(!virtualMouseOn); };
  if ($("radShortcuts")) $("radShortcuts").onclick = () => {
    closeAllOverlays(); $("shortcutsBox").classList.remove("hidden"); $("scrim").classList.remove("hidden");
  };
  if ($("radQuality")) $("radQuality").onclick = () => {
    closeAllOverlays(); $("qualitySheet").classList.remove("hidden"); $("scrim").classList.remove("hidden");
  };
  if ($("radAudio")) $("radAudio").onclick = () => {
    closeAllOverlays(); $("mediaSheet").classList.remove("hidden"); $("scrim").classList.remove("hidden");
  };
  if ($("radClip")) $("radClip").onclick = () => { $("mClipboard").click(); };
  if ($("radFile")) $("radFile").onclick = () => { closeAllOverlays(); $("fileInput").click(); };
  if ($("radMore")) $("radMore").onclick = () => {
    closeAllOverlays();
    syncOplusSettingsUI();
    $("menuBox").classList.remove("hidden");
  };
  if ($("osBackBtn")) $("osBackBtn").onclick = closeAllOverlays;

  let kbdSoundOn = localStorage.getItem("mc_kbd_sound") === "1";
  let orientLandscape = false;
  function syncOplusSettingsUI() {
    if ($("mPrivacy")) $("mPrivacy").classList.toggle("active", !!privacyOn);
    if ($("mAudio")) $("mAudio").classList.toggle("active", !!audioOn);
    if ($("osHd")) $("osHd").classList.toggle("active", activeProfile === "sharp" || activeProfile === "ultra");
    if ($("osKeySound")) $("osKeySound").classList.toggle("active", !!kbdSoundOn);
    if ($("mTrackpad")) $("mTrackpad").classList.toggle("active", !trackpadMode);
    if ($("osOrientation")) $("osOrientation").classList.toggle("active", !!orientLandscape);
  }

  // Quick actions (exact O+ Connect buttons)
  if ($("osTaskMgr")) $("osTaskMgr").onclick = () => {
    closeAllOverlays();
    sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "shift", "esc"] });
    showToast("Opening Task Manager...", null, 1800);
  };
  if ($("osSwitchDisplay")) $("osSwitchDisplay").onclick = () => {
    closeAllOverlays();
    sendCtrlJson({ type: "HOTKEY", keys: ["win", "p"] });
    showToast("Switch display (Win+P)", null, 1800);
  };
  if ($("osSwitchWindow")) $("osSwitchWindow").onclick = () => {
    closeAllOverlays();
    sendCtrlJson({ type: "HOTKEY", keys: ["alt", "tab"] });
    showToast("Switch window (Alt+Tab)", null, 1600);
  };
  if ($("mLockWin")) $("mLockWin").onclick = async () => {
    closeAllOverlays();
    if (!confirm("Lock your Windows PC now?")) return;
    await api("/api/web/system/lock", { method: "POST" }).catch(() => {});
    showToast("PC locked — Lock Screen active", null, 2600);
  };
  if ($("osRestart")) $("osRestart").onclick = async () => {
    closeAllOverlays();
    if (!confirm("Restart your Windows PC in 5 seconds?")) return;
    await api("/api/web/system/restart", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ confirm: true }),
    }).catch(() => {});
    showToast("Restarting PC in 5 seconds...", null, 3000);
  };
  if ($("osPowerOff")) $("osPowerOff").onclick = async () => {
    closeAllOverlays();
    if (!confirm("Power off your Windows PC in 5 seconds?")) return;
    try {
      await api("/api/web/system/shutdown", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ confirm: true }),
      });
      showToast("Powering off PC in 5 seconds...", null, 3000);
    } catch (e) {
      showToast("Restart MyConnectService to enable Power off", null, 3200);
    }
  };

  // Remote control settings (exact O+ Connect buttons)
  if ($("mPrivacy")) $("mPrivacy").onclick = async () => {
    await togglePrivacy();
    syncOplusSettingsUI();
  };
  if ($("osUnlockPc")) $("osUnlockPc").onclick = async () => {
    closeAllOverlays();
    try {
      await api("/api/web/system/unlock", { method: "POST" });
      showToast("Unlocking PC automatically...", null, 2400);
    } catch (e) {
      showToast("Rebuild & restart MyConnectService to enable auto-unlock", null, 3400);
    }
  };
  if ($("osOrientation")) $("osOrientation").onclick = async () => {
    orientLandscape = !orientLandscape;
    const b = nativeBridge();
    if (b && b.setOrientation) {
      b.setOrientation(orientLandscape ? "landscape" : "portrait");
    } else if (screen.orientation && screen.orientation.lock) {
      try { await screen.orientation.lock(orientLandscape ? "landscape" : "portrait"); } catch {}
    }
    syncOplusSettingsUI();
    showToast(orientLandscape ? "Orientation: Landscape" : "Orientation: Portrait", null, 1800);
  };
  if ($("osHd")) $("osHd").onclick = () => {
    const isHd = activeProfile === "sharp" || activeProfile === "ultra";
    const next = isHd ? "balanced" : "sharp";
    if (pc) { try { pc.close(); } catch {} pc = null; }
    connectViewer(next);
    syncOplusSettingsUI();
    showToast(next === "sharp" ? "HD Quality (900p)" : "Standard Quality (720p)", null, 1800);
  };
  if ($("osKeySound")) $("osKeySound").onclick = () => {
    kbdSoundOn = !kbdSoundOn;
    localStorage.setItem("mc_kbd_sound", kbdSoundOn ? "1" : "0");
    syncOplusSettingsUI();
    showToast(kbdSoundOn ? "Key sound: ON" : "Key sound: OFF", null, 1600);
  };

  if ($("mGestures")) $("mGestures").onclick = () => {
    closeAllOverlays(); $("gestureSheet").classList.remove("hidden"); $("scrim").classList.remove("hidden");
  };
  if ($("mScreenOff")) $("mScreenOff").onclick = async () => {
    closeAllOverlays();
    await api("/api/web/system/monitor_off", { method: "POST" }).catch(() => {});
    showToast("Physical laptop screen turned off", null, 2400);
  };
  document.querySelectorAll(".sub-close").forEach((el) => { el.onclick = closeAllOverlays; });
  $("scrim").onclick = closeAllOverlays;
  $("scClose").onclick = closeAllOverlays;
  $("qmClose").onclick = closeAllOverlays;

  if ($("mAudio")) {
    $("mAudio").classList.toggle("active", !!audioOn);
    $("mAudio").onclick = () => {
      audioOn = !audioOn;
      localStorage.setItem("mc_audio_on", audioOn ? "1" : "0");
      if (audioEl) {
        audioEl.muted = !audioOn;
        if (audioOn) audioEl.play().catch(() => {});
      }
      syncOplusSettingsUI();
      showToast(audioOn ? "PC audio: ON" : "PC audio: OFF", null, 1600);
    };
  }
  if ($("mAutoClip")) {
    $("mAutoClip").textContent = autoClipOn ? "Auto-Clipboard: ON" : "Auto-Clipboard: OFF";
    $("mAutoClip").onclick = () => {
      autoClipOn = !autoClipOn;
      localStorage.setItem("mc_auto_clip", autoClipOn ? "1" : "0");
      $("mAutoClip").textContent = autoClipOn ? "Auto-Clipboard: ON" : "Auto-Clipboard: OFF";
    };
  }
  if ($("mAutoQ")) {
    $("mAutoQ").textContent = autoQOn ? "Auto-Quality: ON" : "Auto-Quality: OFF";
    $("mAutoQ").onclick = () => {
      autoQOn = !autoQOn;
      localStorage.setItem("mc_auto_q", autoQOn ? "1" : "0");
      $("mAutoQ").textContent = autoQOn ? "Auto-Quality: ON" : "Auto-Quality: OFF";
    };
  }
  if ($("mAutoKbd")) {
    $("mAutoKbd").onclick = () => {
      autoKbdOn = !autoKbdOn;
      $("mAutoKbd").textContent = autoKbdOn ? "Auto-Keyboard: ON" : "Auto-Keyboard: OFF";
      if (!autoKbdOn) closeMobileKeyboard();
    };
  }
  if ($("mKbdType")) {
    $("mKbdType").textContent = kbdMode === "mini" ? "Keyboard: Mini Floating" : "Keyboard: Phone Native";
    $("mKbdType").onclick = () => {
      kbdMode = kbdMode === "mini" ? "phone" : "mini";
      localStorage.setItem("mc_kbd_mode", kbdMode);
      $("mKbdType").textContent = kbdMode === "mini" ? "Keyboard: Mini Floating" : "Keyboard: Phone Native";
      closeAllOverlays();
      if (kbdOpen) openMobileKeyboard(true, kbdMode === "phone");
    };
  }
  if ($("mFullscreen")) {
    $("mFullscreen").onclick = async () => {
      if (document.fullscreenElement) await exitFullscreen();
      else await enterFullscreen();
      closeAllOverlays();
    };
  }
  if ($("mHudToggle")) {
    $("mHudToggle").onclick = () => {
      hud.classList.toggle("hidden");
      closeAllOverlays();
    };
  }
  if ($("mVirtualMouse")) {
    $("mVirtualMouse").onclick = () => { setVirtualMouse(!virtualMouseOn); closeAllOverlays(); };
  }
  if ($("mTrackpad")) {
    $("mTrackpad").onclick = () => {
      trackpadMode = !trackpadMode;
      if (trackpadMode || virtualMouseOn) updateArrow(); else arrowEl.classList.add("hidden");
      syncOplusSettingsUI();
      showToast(trackpadMode ? "Mode: Trackpad" : "Mode: Direct Touch", null, 1600);
    };
  }
  if ($("mSpeed")) {
    $("mSpeed").onclick = () => {
      sensIdx = (sensIdx + 1) % 3;
      sens = sensIdx === 0 ? 0.6 : sensIdx === 1 ? 1.0 : 1.6;
      $("mSpeed").textContent = `Mouse Speed: ${sensIdx === 0 ? "Slow" : sensIdx === 1 ? "Normal" : "Fast"}`;
    };
  }
  if ($("mRightClick")) {
    $("mRightClick").onclick = () => { sendUibcReliable(UIBC_CLICK, 1, 1, cursorX, cursorY); closeAllOverlays(); };
  }
  if ($("mResetZoom")) {
    $("mResetZoom").onclick = () => { zoom = 1; panX = 0; panY = 0; applyTransform(); closeAllOverlays(); };
  }
  if ($("mDisconnect")) $("mDisconnect").onclick = disconnectViewer;
  if ($("mSendFile")) $("mSendFile").onclick = () => { closeAllOverlays(); $("fileInput").click(); };
  syncOplusSettingsUI();
  $("mShot").onclick = () => { closeAllOverlays(); window.open("/api/web/screenshot", "_blank"); };
  $("mMediaRow").onclick = () => window.mcSys("media_play");
  $("mVolDown").onclick = () => window.mcSys("vol_down");
  $("mVolMute").onclick = () => window.mcSys("vol_mute");
  $("mVolUp").onclick = () => window.mcSys("vol_up");

  // Drag-and-drop files DIRECTLY onto the live remote PC screen (O+ Connect feel!)
  $("viewerView").addEventListener("dragover", (e) => e.preventDefault());
  $("viewerView").addEventListener("drop", (e) => {
    e.preventDefault();
    if (e.dataTransfer.files && e.dataTransfer.files[0]) uploadFile(e.dataTransfer.files[0]);
  });

  // ---- Floating Draggable & Resizable Compact Mini-Keyboard ----
  const mkRowsEl = $("mkRows");
  const MK_ALPHA = [
    ["q","w","e","r","t","y","u","i","o","p"],
    ["a","s","d","f","g","h","j","k","l"],
    ["SHIFT","z","x","c","v","b","n","m","BKSP"],
    ["SYM","TAB","SPACE",".","LEFT","RIGHT","ENTER"],
  ];
  const MK_SYM = [
    ["1","2","3","4","5","6","7","8","9","0"],
    ["@","#","$","%","&","-","+","(",")","/"],
    ["UP","DOWN",":",";","'","\"","?","!","BKSP"],
    ["ABC","_","SPACE",",","LEFT","RIGHT","ENTER"],
  ];

  function renderMiniKeys() {
    if (!mkRowsEl) return;
    const layout = mkSym ? MK_SYM : MK_ALPHA;
    mkRowsEl.innerHTML = "";
    layout.forEach((row) => {
      const rEl = document.createElement("div");
      rEl.className = "mk-row";
      row.forEach((code) => {
        // Use div[role=button] instead of <button> so Android doesn't play system touch-click sounds!
        const b = document.createElement("div");
        b.setAttribute("role", "button");
        b.className = "mk-key";
        let label = code;
        if (code === "SHIFT") { label = "⇧"; b.classList.add("fn"); if (mkShift) b.classList.add("active"); }
        else if (code === "BKSP") { label = "⌫"; b.classList.add("fn"); }
        else if (code === "SYM") { label = "123"; b.classList.add("fn"); }
        else if (code === "ABC") { label = "ABC"; b.classList.add("fn", "active"); }
        else if (code === "TAB") { label = "Tab"; b.classList.add("fn"); }
        else if (code === "SPACE") { label = "space"; b.classList.add("space"); }
        else if (code === "ENTER") { label = "↵"; b.classList.add("enter"); }
        else if (code === "LEFT") { label = "←"; b.classList.add("fn"); }
        else if (code === "RIGHT") { label = "→"; b.classList.add("fn"); }
        else if (code === "UP") { label = "↑"; b.classList.add("fn"); }
        else if (code === "DOWN") { label = "↓"; b.classList.add("fn"); }
        else if (code.length === 1 && !mkSym) { label = mkShift ? code.toUpperCase() : code; }
        b.textContent = label;

        let repTimer = null, repInterval = null;
        const fire = () => {
          if (code === "SHIFT") { mkShift = !mkShift; renderMiniKeys(); applyMiniKbdSize(false); return; }
          if (code === "SYM") { mkSym = true; renderMiniKeys(); applyMiniKbdSize(false); return; }
          if (code === "ABC") { mkSym = false; renderMiniKeys(); applyMiniKbdSize(false); return; }
          if (code === "BKSP") { sendCtrlJson({ type: "KEY_PRESS", key: "backspace" }); return; }
          if (code === "ENTER") { sendCtrlJson({ type: "KEY_PRESS", key: "enter" }); return; }
          if (code === "TAB") { sendCtrlJson({ type: "KEY_PRESS", key: "tab" }); return; }
          if (code === "LEFT") { sendCtrlJson({ type: "KEY_PRESS", key: "left" }); return; }
          if (code === "RIGHT") { sendCtrlJson({ type: "KEY_PRESS", key: "right" }); return; }
          if (code === "UP") { sendCtrlJson({ type: "KEY_PRESS", key: "up" }); return; }
          if (code === "DOWN") { sendCtrlJson({ type: "KEY_PRESS", key: "down" }); return; }
          if (code === "SPACE") { sendCtrlJson({ type: "KEY_TYPE", text: " " }); return; }
          const ch = (!mkSym && mkShift) ? code.toUpperCase() : code;
          sendCtrlJson({ type: "KEY_TYPE", text: ch });
          if (mkShift && !mkSym) { mkShift = false; renderMiniKeys(); applyMiniKbdSize(false); }
        };
        const stopRep = () => { clearTimeout(repTimer); clearInterval(repInterval); b.classList.remove("pressed"); };
        b.addEventListener("pointerdown", (e) => {
          e.preventDefault(); e.stopPropagation();
          b.classList.add("pressed");
          fire();
          if (["BKSP", "LEFT", "RIGHT", "UP", "DOWN"].includes(code)) {
            repTimer = setTimeout(() => { repInterval = setInterval(fire, 65); }, 380);
          }
        });
        b.addEventListener("pointerup", stopRep);
        b.addEventListener("pointercancel", stopRep);
        b.addEventListener("pointerleave", stopRep);
        b.addEventListener("touchstart", (e) => { e.preventDefault(); }, { passive: false });
        b.addEventListener("click", (e) => { e.preventDefault(); e.stopPropagation(); });
        rEl.appendChild(b);
      });
      mkRowsEl.appendChild(rEl);
    });
  }

  if (miniKbdEl) {
    // Drag anywhere on screen via header bar
    let mkDrag = null;
    $("mkBar").addEventListener("pointerdown", (e) => {
      if (e.target.closest(".mk-tbtn")) return;
      e.preventDefault(); e.stopPropagation();
      $("mkBar").setPointerCapture(e.pointerId);
      const r = miniKbdEl.getBoundingClientRect();
      mkDrag = { sx: e.clientX, sy: e.clientY, left: r.left, top: r.top };
      miniKbdEl.style.transform = "none";
      miniKbdEl.style.bottom = "auto";
      miniKbdEl.style.left = `${r.left}px`;
      miniKbdEl.style.top = `${r.top}px`;
    });
    $("mkBar").addEventListener("pointermove", (e) => {
      if (!mkDrag) return;
      const r = miniKbdEl.getBoundingClientRect();
      const x = Math.max(4, Math.min(window.innerWidth - r.width - 4, mkDrag.left + (e.clientX - mkDrag.sx)));
      const y = Math.max(4, Math.min(window.innerHeight - r.height - 4, mkDrag.top + (e.clientY - mkDrag.sy)));
      miniKbdEl.style.left = `${x}px`;
      miniKbdEl.style.top = `${y}px`;
    });
    $("mkBar").addEventListener("pointerup", () => {
      if (!mkDrag) return;
      mkDrag = null;
      const r = miniKbdEl.getBoundingClientRect();
      localStorage.setItem("mc_mk_pos", JSON.stringify({ x: Math.round(r.left), y: Math.round(r.top) }));
    });

    // Resize via bottom-right corner drag handle
    let mkRes = null;
    $("mkResize").addEventListener("pointerdown", (e) => {
      e.preventDefault(); e.stopPropagation();
      $("mkResize").setPointerCapture(e.pointerId);
      const r = miniKbdEl.getBoundingClientRect();
      miniKbdEl.style.transform = "none";
      miniKbdEl.style.bottom = "auto";
      miniKbdEl.style.left = `${r.left}px`;
      miniKbdEl.style.top = `${r.top}px`;
      mkRes = { sx: e.clientX, sy: e.clientY, startW: r.width };
    });
    $("mkResize").addEventListener("pointermove", (e) => {
      if (!mkRes) return;
      const nextW = Math.max(240, Math.min(window.innerWidth - 16, mkRes.startW + (e.clientX - mkRes.sx)));
      mkScale = Math.max(0.65, Math.min(1.5, nextW / 390));
      applyMiniKbdSize(false);
    });
    $("mkResize").addEventListener("pointerup", () => {
      if (!mkRes) return;
      mkRes = null;
      localStorage.setItem("mc_mk_scale", mkScale.toFixed(2));
      clampMiniKbdPos();
    });

    // Instant +/- size buttons, Phone Native toggle & Close
    $("mkSmaller").onclick = (e) => { e.stopPropagation(); mkScale = Math.max(0.65, mkScale - 0.12); applyMiniKbdSize(true); clampMiniKbdPos(); };
    $("mkLarger").onclick = (e) => { e.stopPropagation(); mkScale = Math.min(1.5, mkScale + 0.12); applyMiniKbdSize(true); clampMiniKbdPos(); };
    $("mkSys").onclick = (e) => { e.stopPropagation(); openMobileKeyboard(true, true); };
    $("mkClose").onclick = (e) => { e.stopPropagation(); closeMobileKeyboard(); };

    // Prevent clicks on mini-keyboard from leaking to video
    miniKbdEl.addEventListener("pointerdown", (e) => e.stopPropagation());
  }

  // Floating ⌨ Keyboard button — guaranteed synchronous popup on Android & iOS!
  if (kbdBtn) {
    kbdBtn.addEventListener("pointerdown", (e) => { e.stopPropagation(); });
    kbdBtn.addEventListener("click", (e) => {
      e.preventDefault(); e.stopPropagation();
      closeAllOverlays();
      if (kbdOpen || miniKbdOpen) closeMobileKeyboard();
      else openMobileKeyboard(true);
    });
  }

  // Floating "⌨ Tap to type on PC" pill — 100% synchronous user gesture!
  if (typePill) {
    typePill.addEventListener("pointerdown", (e) => { e.stopPropagation(); });
    typePill.addEventListener("click", (e) => {
      e.preventDefault(); e.stopPropagation();
      openMobileKeyboard(true);
    });
  }

  // Live typing engine on #smartKeyInput (works with Gboard, Realme Keyboard, SwiftKey & Bluetooth keyboards!)
  if (smartKeyEl) {
    let composing = false;
    smartKeyEl.addEventListener("focus", () => {
      setKbdUI(true);
      if (!smartKeyEl.value) smartKeyEl.value = KBD_ANCHOR;
      try { smartKeyEl.setSelectionRange(smartKeyEl.value.length, smartKeyEl.value.length); } catch {}
    });
    smartKeyEl.addEventListener("blur", () => {
      if (miniKbdOpen) return;
      manualKbdOpen = false;
      setKbdUI(false);
    });
    smartKeyEl.addEventListener("compositionstart", () => { composing = true; });
    smartKeyEl.addEventListener("compositionend", () => {
      composing = false;
      const val = smartKeyEl.value;
      const clean = val.startsWith(KBD_ANCHOR) ? val.slice(1) : val;
      if (clean.length > 0) sendCtrlJson({ type: "KEY_TYPE", text: clean });
      smartKeyEl.value = KBD_ANCHOR;
      try { smartKeyEl.setSelectionRange(1, 1); } catch {}
    });
    smartKeyEl.addEventListener("beforeinput", (e) => {
      if (e.inputType === "insertLineBreak" || e.inputType === "insertParagraph") {
        e.preventDefault();
        sendCtrlJson({ type: "KEY_PRESS", key: "enter" });
      } else if (e.inputType === "deleteContentBackward" && smartKeyEl.value.length <= 1) {
        e.preventDefault();
        sendCtrlJson({ type: "KEY_PRESS", key: "backspace" });
        smartKeyEl.value = KBD_ANCHOR;
      }
    });
    smartKeyEl.addEventListener("input", () => {
      if (composing) return;
      const val = smartKeyEl.value;
      if (val.length === 0) {
        sendCtrlJson({ type: "KEY_PRESS", key: "backspace" });
      } else {
        const clean = val.startsWith(KBD_ANCHOR) ? val.slice(1) : val;
        if (clean.length > 0) sendCtrlJson({ type: "KEY_TYPE", text: clean });
      }
      smartKeyEl.value = KBD_ANCHOR;
      try { smartKeyEl.setSelectionRange(1, 1); } catch {}
    });
    smartKeyEl.addEventListener("keydown", (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key.length === 1) {
        const k = e.key.toLowerCase();
        if (["c", "v", "x", "z", "y", "a", "s", "w", "t", "l", "f", "r"].includes(k)) {
          e.preventDefault();
          sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", k] });
          return;
        }
      }
      const map = {
        Enter: "enter", Backspace: "backspace", Tab: "tab", Escape: "esc",
        ArrowLeft: "left", ArrowRight: "right", ArrowUp: "up", ArrowDown: "down",
        Delete: "delete", Home: "home", End: "end",
      };
      if (map[e.key]) {
        if (e.key === "Backspace" && composing) return;
        e.preventDefault();
        sendCtrlJson({ type: "KEY_PRESS", key: map[e.key] });
        if (e.key === "Backspace") smartKeyEl.value = KBD_ANCHOR;
      }
    });
  }

  let qmMode = "keyboard";
  $("mKeyboard").onclick = () => {
    qmMode = "keyboard"; closeAllOverlays();
    $("qmTitle").textContent = "Type Text to PC";
    $("qmInput").value = "";
    $("qmInput").placeholder = "Type text to send to PC...";
    $("qmPull").classList.add("hidden");
    $("quickModal").classList.remove("hidden");
    $("scrim").classList.remove("hidden");
    // Synchronous focus inside user click gesture so Android Chrome opens keyboard immediately!
    try { $("qmInput").focus({ preventScroll: true }); } catch { $("qmInput").focus(); }
  };
  $("qmInput").addEventListener("keydown", (e) => {
    if (qmMode === "keyboard" && e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      $("qmSend").click();
    } else if (e.key === "Escape") {
      closeAllOverlays();
    }
  });
  $("mClipboard").onclick = () => {
    qmMode = "clipboard"; closeAllOverlays();
    $("qmTitle").textContent = "Clipboard Sync";
    $("qmInput").value = "";
    $("qmInput").placeholder = "Paste text to send to PC clipboard...";
    $("qmPull").classList.remove("hidden");
    $("quickModal").classList.remove("hidden");
    $("scrim").classList.remove("hidden");
  };
  $("qmPull").onclick = () => sendCtrlJson({ type: "CLIPBOARD_GET" });
  $("qmSend").onclick = () => {
    const text = $("qmInput").value;
    if (!text) return;
    if (qmMode === "keyboard") sendCtrlJson({ type: "KEY_TYPE", text });
    else sendCtrlJson({ type: "CLIPBOARD_SET", text });
    closeAllOverlays();
  };

  // Direct 1-tap Copy/Paste helpers (works in Chrome, Antigravity, VS Code & terminals!)
  async function directCopyFromPC(terminalMode = false, selectAll = false) {
    closeAllOverlays();
    if (selectAll) {
      sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "a"] });
      await new Promise((r) => setTimeout(r, 80));
    }
    sendCtrlJson({ type: "HOTKEY", keys: terminalMode ? ["ctrl", "shift", "c"] : ["ctrl", "c"] });
    await new Promise((r) => setTimeout(r, 170));
    try {
      const res = await api("/api/web/clipboard");
      const txt = res.text || "";
      if (!txt) { showToast("PC clipboard is empty", null, 1800); return; }
      if ($("clipText")) $("clipText").value = txt;
      if (navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(txt);
        showToast(`Copied ${txt.length} chars to phone!`, null, 2200);
      } else {
        throw new Error("no clipboard api");
      }
    } catch {
      const res = await api("/api/web/clipboard").catch(() => ({ text: "" }));
      if (res.text) {
        $("qmTitle").textContent = "Copied from PC — Copy below";
        $("qmInput").value = res.text;
        $("qmPull").classList.remove("hidden");
        $("quickModal").classList.remove("hidden");
        $("scrim").classList.remove("hidden");
        try { $("qmInput").select(); } catch {}
      }
    }
  }

  async function directPasteToPC(terminalMode = false) {
    closeAllOverlays();
    let txt = "";
    try {
      if (navigator.clipboard && navigator.clipboard.readText) {
        txt = await navigator.clipboard.readText();
      }
    } catch {}
    if (!txt) {
      showToast("Allow clipboard or use Clip box", null, 2200);
      $("mClipboard").click();
      return;
    }
    await api("/api/web/clipboard", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: txt }),
    }).catch(() => {});
    await new Promise((r) => setTimeout(r, 60));
    sendCtrlJson({ type: "HOTKEY", keys: terminalMode ? ["ctrl", "shift", "v"] : ["ctrl", "v"] });
    showToast(`Pasted ${txt.length} chars to PC!`, null, 1800);
  }

  // Build circular Shortcuts popup grid (includes 1-tap Direct Copy/Paste!)
  const shortcuts = [
    ["📥 Copy", () => directCopyFromPC(false, false)],
    ["📤 Paste", () => directPasteToPC(false)],
    ["Term Copy", () => directCopyFromPC(true, false)],
    ["All+Copy", () => directCopyFromPC(false, true)],
    ["Esc", () => sendCtrlJson({ type: "KEY_PRESS", key: "esc" })],
    ["Enter", () => sendCtrlJson({ type: "KEY_PRESS", key: "enter" })],
    ["Bksp", () => sendCtrlJson({ type: "KEY_PRESS", key: "backspace" })],
    ["Tab", () => sendCtrlJson({ type: "KEY_PRESS", key: "tab" })],
    ["Ctrl+C", () => sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "c"] })],
    ["Ctrl+V", () => sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "v"] })],
    ["Ctrl+Z", () => sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "z"] })],
    ["Ctrl+A", () => sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", "a"] })],
    ["Win+D", () => sendCtrlJson({ type: "HOTKEY", keys: ["win", "d"] })],
    ["Alt+Tab", () => sendCtrlJson({ type: "HOTKEY", keys: ["alt", "tab"] })],
    ["Term Paste", () => directPasteToPC(true)],
    ["F11", () => sendCtrlJson({ type: "KEY_PRESS", key: "f11" })],
    ["←", () => sendCtrlJson({ type: "KEY_PRESS", key: "left" })],
    ["↑", () => sendCtrlJson({ type: "KEY_PRESS", key: "up" })],
    ["↓", () => sendCtrlJson({ type: "KEY_PRESS", key: "down" })],
    ["→", () => sendCtrlJson({ type: "KEY_PRESS", key: "right" })],
  ];
  const grid = $("shortcutsGrid");
  shortcuts.forEach(([label, fn]) => {
    const b = document.createElement("button");
    b.className = "sk-btn";
    b.textContent = label;
    b.onclick = fn;
    grid.appendChild(b);
  });
  if ($("mShortcutsOpen")) {
    $("mShortcutsOpen").onclick = () => {
      $("menuBox").classList.add("hidden");
      $("shortcutsBox").classList.remove("hidden");
      $("scrim").classList.remove("hidden");
    };
  }

  // Desktop physical keyboard forwarding inside viewer (no Virtual Keyboard needed on laptops!)
  window.addEventListener("keydown", (e) => {
    if (!isDesktop || $("viewerView").classList.contains("hidden")) return;
    if (document.activeElement && ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName)) return;
    if ((e.ctrlKey || e.metaKey) && e.key.length === 1) {
      const k = e.key.toLowerCase();
      if (["c", "v", "x", "z", "y", "a", "s", "w", "t", "l", "f", "r"].includes(k)) {
        e.preventDefault();
        sendCtrlJson({ type: "HOTKEY", keys: ["ctrl", k] });
        return;
      }
    }
    const special = {
      Enter: "enter", Backspace: "backspace", Tab: "tab", Escape: "esc",
      ArrowLeft: "left", ArrowRight: "right", ArrowUp: "up", ArrowDown: "down",
      Delete: "delete", Home: "home", End: "end", PageUp: "pageup", PageDown: "pagedown",
    };
    if (special[e.key]) {
      e.preventDefault();
      sendCtrlJson({ type: "KEY_PRESS", key: special[e.key] });
    } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault();
      sendCtrlJson({ type: "KEY_TYPE", text: e.key });
    }
  });

  window.addEventListener("resize", () => { applyTransform(); if (miniKbdOpen) clampMiniKbdPos(); });

  // Load public OAuth config (shows Continue with Google button automatically when google_client_id is set)
  fetch("/api/public/config").then((r) => r.json()).then((cfg) => {
    if (cfg && cfg.google_oauth_configured && cfg.google_client_id) {
      const s = document.createElement("script");
      s.src = "https://accounts.google.com/gsi/client";
      s.async = true;
      s.onload = () => {
        if (!window.google || !window.google.accounts) return;
        window.google.accounts.id.initialize({
          client_id: cfg.google_client_id,
          callback: async (resp) => {
            try {
              await api("/api/auth/google", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ id_token: resp.credential, role: "mobile", device: navigator.userAgent.includes("Android") ? "Android Phone" : "Web Browser" }),
              });
              await boot();
            } catch (e) { $("loginErr").textContent = e.message; }
          },
        });
        window.google.accounts.id.renderButton($("googleBtnWrap"), { theme: "filled_black", size: "large", width: 320 });
      };
      document.head.appendChild(s);
    }
  }).catch(() => {});

  // Native Android APK hooks (used by Quick Settings tile, Notification buttons, & Back button)
  window.__mcTogglePrivacy = () => togglePrivacy();
  window.__mcDisconnect = () => disconnectViewer();
  window.__mcEnsureFullscreen = () => {
    try { const b = nativeBridge(); if (b && b.setFullscreen) b.setFullscreen(true); } catch {}
  };
  window.__mcHandleBack = () => {
    const anyOpen = ["radialMenu", "qualitySheet", "mediaSheet", "gestureSheet", "menuBox", "shortcutsBox", "quickModal"]
      .some((id) => $(id) && !$(id).classList.contains("hidden"));
    if (anyOpen) { closeAllOverlays(); return true; }
    if (kbdOpen || miniKbdOpen) { closeMobileKeyboard(); return true; }
    return false;
  };

  boot();
})();
