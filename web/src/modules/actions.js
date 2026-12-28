import { registerSW } from 'virtual:pwa-register';
import { state, el, lsSet, LS, lsGet } from './state.js';
import { t, initLang } from './i18n.js';
import { apiGet, apiRetry, loadPrefs, loadFavorites, rememberEnabled, stopHlsSession } from './api.js';
import { hideAllMedia, bindGlobalHotkeys, resumeLast, saveProgress } from './player.js';
import { initTheme } from './theme.js';
import { bindPinDialog, fetchAuthAndConfig, showPinDialog } from './pin.js';
import { bus } from './eventbus.js';
import { showToast } from './ui/toast.js';

function applyConfigData(data) {
  state.config = data.config;
  state.configUrls = data.urls || [];
  state.accessLevel = data.accessLevel || 'remote';
  if (state.accessLevel !== 'remote') {
    const urls = (state.configUrls).slice(0, 3).join("  ");
    bus.emit('meta:update', urls ? t("meta_urls", urls) : t("meta_noip"));
  }
  bus.emit('config:loaded');
}

export async function loadConfig() {
  try {
    const data = await apiGet("/api/config");
    applyConfigData(data);
  } catch (e) {
    console.error("Failed to load config:", e);
    bus.emit('meta:update', t("meta_fail"));
    state.config = {};
    bus.emit('config:loaded');
  }
}

export async function loadMedia(refresh, limit, opts) {
  const isLimitedRequest = Number(limit || 0) > 0;
  const skipResume = !!opts?.skipResume;

  const headers = {};
  if (!refresh && !isLimitedRequest && !state.media?.limited) {
    const etag = lsGet(LS.mediaETag);
    if (etag) headers["If-None-Match"] = etag;
  }

  const params = new URLSearchParams();
  if (refresh) params.set("refresh", "1");
  if (isLimitedRequest) params.set("limit", String(Number(limit) || 0));
  let url = "/api/media";
  const qs = params.toString();
  if (qs) url += `?${qs}`;

  const res = await fetch(url, { cache: "no-store", headers, credentials: "include" });

  if (res.status === 304) {
    const hadLimited = !!state.media?.limited;
    if (state.config && state.media && !hadLimited) {
      bus.emit('config:loaded');
      // 不在 304 缓存命中分支覆盖 state.tab：上次活跃类型的恢复由 resumeLast()
      // 统一负责，且 resumeLast 现在用守卫只在首次启动执行一次，避免后台刷新
      // 推翻用户已选的 tab（曾导致点翻页后左侧列表类型被悄悄改写的脱节）。
      // 配合 renderList 的 tab 高亮自同步，视觉始终与 state.tab 一致。
      if (!state.tab) state.tab = "video";
      bus.emit('media:loaded');
      if (!skipResume) bus.emit('media:resume');
      return;
    }
    return loadMedia(true, 0, opts);
  }

  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`);

  if (!isLimitedRequest) {
    const newETag = res.headers.get("ETag");
    if (newETag) {
      lsSet(LS.mediaETag, newETag);
    }
  }

  const data = await res.json();
  state.media = data;
  state.scanning = !!data.scanning;
  bus.emit('scan:state', state.scanning);
  bus.emit('media:loaded');

  if (!refresh && !isLimitedRequest && !skipResume) {
    bus.emit('media:resume');
  }

  // If a refresh triggered a background scan, start polling
  if (refresh && state.scanning) {
    startMediaPolling();
  }
}

let mediaPollTimer = 0;

function startMediaPolling() {
  if (mediaPollTimer) {
    clearInterval(mediaPollTimer);
    mediaPollTimer = 0;
  }
  let polls = 0;
  mediaPollTimer = setInterval(async () => {
    polls++;
    if (polls > 15 || !state.scanning) {
      clearInterval(mediaPollTimer);
      mediaPollTimer = 0;
      return;
    }
    await loadMedia(false).catch(() => { });
    bus.emit('media:loaded');
  }, 1500);
}

let pendingSwReload = false;

function isMediaActivelyPlaying() {
  const v = el("videoEl");
  const a = el("audioEl");
  return (v && !v.paused && !v.ended) || (a && !a.paused && !a.ended);
}

export async function boot() {
  if ('serviceWorker' in navigator) {
    // eslint-disable-next-line
    registerSW({
      immediate: true,
      onNeedRefresh() {
        if (isMediaActivelyPlaying()) {
          pendingSwReload = true;
          return;
        }
        window.location.reload();
      },
    });
    const flushPendingReload = () => {
      if (pendingSwReload && !isMediaActivelyPlaying()) {
        pendingSwReload = false;
        window.location.reload();
      }
    };
    el("videoEl")?.addEventListener("pause", flushPendingReload);
    el("audioEl")?.addEventListener("pause", flushPendingReload);
    el("videoEl")?.addEventListener("ended", flushPendingReload);
    el("audioEl")?.addEventListener("ended", flushPendingReload);
  }

  initLang();
  initTheme();
  
  // Setup UI bindings
  bindGlobalHotkeys();
  bindPinDialog();

  // 卸载保底：直接关闭标签页时保存当前播放位置并通知后端停止活跃 HLS 会话
  window.addEventListener("pagehide", () => {
    if (state.hlsSessionId) {
      stopHlsSession(state.hlsSessionId, true);
      state.hlsSessionId = null;
    }
    const cur = state.current;
    if (!cur || (cur.kind !== "video" && cur.kind !== "audio")) return;
    if (!rememberEnabled(cur.kind)) return;
    const mediaEl = el(cur.kind === "audio" ? "audioEl" : "videoEl");
    if (!mediaEl || mediaEl.paused) return;
    const t = mediaEl.currentTime || 0;
    if (t > 0) saveProgress(cur.kind, cur.id, t);
  });
  bus.on('config:reload', () => loadConfig());
  bus.on('media:refresh', (limit) => loadMedia(true, limit));
  bus.emit('boot:init');

  // Reset UI state
  hideAllMedia();
  const emptyEl = el("emptyEl");
  const openRawBtn = el("btnOpenRaw");
  const prevBtn = el("btnPrev");
  const nextBtn = el("btnNext");
  const previewSub = el("previewSub");
  
  if (emptyEl) emptyEl.style.display = "block";
  if (openRawBtn) openRawBtn.disabled = true;
  if (prevBtn) prevBtn.disabled = true;
  if (nextBtn) nextBtn.disabled = true;
  if (previewSub) previewSub.textContent = "";

  // Check if PIN is required and reuse the initial /api/config response
  const { pinRequired, configData } = await fetchAuthAndConfig();
  if (pinRequired) {
    showPinDialog();
    return; // Stop boot process until PIN is verified
  }

  try {
    if (configData) {
      applyConfigData(configData);
    } else {
      await apiRetry(loadConfig).catch(e => console.warn("Load config failed", e));
    }

    const [, , favData] = await Promise.all([
      apiRetry(loadPrefs).catch(e => console.warn("Load prefs failed", e)),
      loadMedia(false, 200, { skipResume: true }).catch(() => { }),
      loadFavorites().catch(e => {
        console.warn("Failed to load favorites:", e);
        return null;
      }),
    ]);

    if (favData) {
      state.favoriteIds = new Set((favData.items || []).map(f => f.mediaId));
      if (state.favoriteIds.size > 0) {
        bus.emit('media:loaded');
      }
    }

    bus.emit('media:resume');

    // Full load in background only when truncated or still scanning
    if (state.media?.limited || state.scanning || !state.media) {
      setTimeout(async () => {
        await loadMedia(false, 0, { skipResume: true }).catch(() => { });
        if (state.scanning) {
          startMediaPolling();
        }
      }, 50);
    }
  } catch (e) {
    bus.emit('meta:update', t("meta_fail"));
    showToast(String(e?.message || e), { type: 'error' });
  }
}
