import { state, el, canStorage } from '../state.js';
import { t } from '../i18n.js';
import { gpGet, gpSet, logRemote, rememberEnabled, hlsSessionIdFromUrl, stopHlsSession } from '../api.js';
import { saveProgress } from './seek.js';
import { streamUrl, getCfg } from '../utils.js';
import { cleanupAudioTrackHandling } from './audio-track.js';
import { icon } from '../icons.js';

// Module-level refs for symmetric cleanup
let plyrStallTimer = 0;
let volumeChangeHandler = null;
let rateChangeHandler = null;
let lastSavedAt = 0;
let hlsModulePromise = null;
let hlsAttachToken = 0;
let plyrBundlePromise = null;
let plyrInitToken = 0;
// 播放进度保存节流间隔（毫秒）：timeupdate 高频触发，每 10s 落一次
const PROGRESS_SAVE_INTERVAL = 10000;

function loadPlyrBundle() {
  if (!plyrBundlePromise) {
    plyrBundlePromise = import('./plyr-bundle.js');
  }
  return plyrBundlePromise;
}

function loadHls() {
  if (!hlsModulePromise) {
    hlsModulePromise = import('hls.js').then(m => m.default || m);
  }
  return hlsModulePromise;
}

export function destroyPlyr() {
  hlsAttachToken++;
  plyrInitToken++;
  if (state.plyr) {
    try { state.plyr.destroy(); } catch { }
    state.plyr = null;
  }
  try {
    if (state.hls) {
      state.hls.destroy();
      state.hls = null;
    }
  } catch { }
  if (state.hlsSessionId) {
    const sid = state.hlsSessionId;
    state.hlsSessionId = null;
    stopHlsSession(sid);
  }
  try {
    if (plyrStallTimer) {
      clearInterval(plyrStallTimer);
      plyrStallTimer = 0;
    }
  } catch { }
  try { delete window.plyrPlayer; } catch { }
  try { delete window.callPlyr; } catch { }
  try {
    if (volumeChangeHandler) {
      el("videoEl")?.removeEventListener("volumechange", volumeChangeHandler);
      el("audioEl")?.removeEventListener("volumechange", volumeChangeHandler);
      volumeChangeHandler = null;
    }
  } catch { }
  try {
    if (rateChangeHandler) {
      el("videoEl")?.removeEventListener("ratechange", rateChangeHandler);
      el("audioEl")?.removeEventListener("ratechange", rateChangeHandler);
      rateChangeHandler = null;
    }
  } catch { }
  cleanupAudioTrackHandling();
}

export function resetMediaEl(mediaEl) {
  if (!mediaEl) return;
  try { mediaEl.pause(); } catch { }
  try { mediaEl.currentTime = 0; } catch { }
  try { mediaEl.srcObject = null; } catch { }
  try { mediaEl.removeAttribute("src"); } catch { }
  try {
    const sources = Array.from(mediaEl.querySelectorAll("source"));
    for (const s of sources) s.remove();
  } catch { }
  try { mediaEl.load(); } catch { }
}

export function getVideoEl() {
  if (state.plyr && state.plyr.type === "video" && state.plyr.media) {
    return state.plyr.media;
  }
  return el("videoEl") || document.querySelector("#playerBox video") || null;
}

export function hideAllMedia() {
  destroyPlyr();
  const box = el("playerBox");
  if (box) {
    box.style.removeProperty("--video-ar");
    const plyrs = Array.from(box.querySelectorAll(".plyr"));
    for (const p of plyrs) p.style.display = "none";
  }
  const ambient = el("audioAmbient");
  if (ambient) {
    ambient.classList.remove("is-active");
    ambient.style.backgroundImage = "";
  }
  const video = getVideoEl();
  const audio = el("audioEl");
  const img = el("imgEl");
  const cover = el("audioCover");
  const meta = el("audioMeta");
  const empty = el("emptyEl");
  resetMediaEl(video);
  resetMediaEl(audio);
  try { img?.removeAttribute("src"); } catch { }
  try { cover?.removeAttribute("src"); } catch { }
  if (video) video.style.display = "none";
  if (audio) {
    audio.style.display = "none";
    audio.hidden = true;
  }
  if (meta) meta.style.display = "none";
  if (img) img.style.display = "none";
  if (empty) empty.style.display = "none";
}

export function showPreviewError(text) {
  destroyPlyr();
  const video = getVideoEl();
  const audio = el("audioEl");
  if (video) video.style.display = "none";
  if (audio) {
    audio.style.display = "none";
    audio.hidden = true;
  }
  const meta = el("audioMeta");
  if (meta) meta.style.display = "none";
  const img = el("imgEl");
  if (img) img.style.display = "none";
  const emptyText = el("emptyText");
  if (emptyText) emptyText.textContent = text;
  const emptyEl = el("emptyEl");
  if (emptyEl) emptyEl.style.display = "flex";
}

export function setFitBtnVisible(visible) {
  const btn = el("btnToggleFit");
  if (!btn) return;
  btn.hidden = !visible;
  if (!visible) btn.disabled = true;
}

export function setFitBtnLabel(fit) {
  const btn = el("btnToggleFit");
  const label = el("labelToggleFit");
  const ic = el("iconToggleFit");
  const isCover = fit === "cover";
  const text = isCover ? t("fit_cover") : t("fit_contain");
  if (label) label.textContent = text;
  else if (btn) btn.textContent = text;
  if (ic) ic.innerHTML = icon(isCover ? "minimize" : "maximize", 15);
}

export function updateFitBtnFromVideo(videoEl) {
  const btn = el("btnToggleFit");
  if (!btn || !videoEl) return;
  btn.hidden = false;
  btn.disabled = false;
  let fit = videoEl.dataset.fit || gpGet("msp.video.fit") || "contain";
  try { videoEl.dataset.fit = fit; } catch { }
  setFitBtnLabel(fit);
}

export function setTracks(videoEl, subtitles) {
  const tracks = Array.from(videoEl.querySelectorAll("track"));
  for (const t of tracks) t.remove();

  if (!Array.isArray(subtitles) || subtitles.length === 0) return;

  const features = state.config?.features || {};
  if (!features.captions) return;

  for (const s of subtitles) {
    const tr = document.createElement("track");
    tr.kind = "subtitles";
    tr.label = s.label || t("label_subtitle");
    tr.srclang = s.lang || "zh";
    tr.src = s.src || streamUrl(s.id);
    if (s.default) tr.default = true;
    videoEl.appendChild(tr);
  }

  queueMicrotask(() => {
    try {
      const tt = videoEl.textTracks;
      if (!tt || tt.length === 0) return;
      for (let i = 0; i < tt.length; i++) tt[i].mode = "disabled";
      tt[0].mode = "showing";
    } catch { }
  });
}

export function getActivePlyr() {
  const p = state.plyr;
  if (!p || typeof p !== "object") return null;
  if (typeof p.play !== "function") return null;
  return p;
}

export async function applyPlyr(element, onMediaEnded) {
  destroyPlyr();
  const token = ++plyrInitToken;
  const { Plyr, plyrSvgUrl } = await loadPlyrBundle();
  if (token !== plyrInitToken || !element || !element.isConnected) return false;
  const isVideoElement = String(element?.tagName || "").toUpperCase() === "VIDEO";

  const features = state.config?.features || {};
  try {
    const vol = Number(gpGet("msp.volume") || "");
    if (!Number.isNaN(vol) && vol >= 0 && vol <= 1) element.volume = vol;
    const muted = gpGet("msp.muted");
    if (muted === "1") element.muted = true;
    const rate = Number(gpGet("msp.rate") || "");
    const opts = Array.isArray((state.config?.features || {}).speedOptions) ? state.config.features.speedOptions : null;
    if (!Number.isNaN(rate) && rate > 0.1 && rate <= 4) {
      if (opts && opts.length) {
        const has = opts.some(x => Number(x) === rate);
        if (has) element.playbackRate = rate;
      } else {
        element.playbackRate = rate;
      }
    }
  } catch { }
  const opts = {};

  opts.controls = [
    'play-large',
    'play',
    'progress',
    'current-time',
    'duration',
    'mute',
    'volume',
    'captions',
    'settings',
    'fullscreen'
  ];

  if (features.speed) {
    opts.speed = { selected: 1, options: Array.isArray(features.speedOptions) && features.speedOptions.length ? features.speedOptions : [0.5, 0.75, 1, 1.25, 1.5, 2] };
  }

  if (isVideoElement) {
    opts.captions = { active: true, update: true, language: "auto" };
  }

  opts.settings = ['captions', 'quality', 'speed', 'loop'];
  opts.iconUrl = plyrSvgUrl;
  opts.fullscreen = { enabled: true, fallback: true };
  opts.storage = { enabled: !!canStorage() };
  opts.tooltips = { controls: true, seek: true };
  try { opts.keyboard = { focused: true, global: true }; } catch { }
  state.plyr = new Plyr(element, opts);
  state.plyr.on("ended", onMediaEnded);

  let lastProgressTime = Date.now();
  state.plyr.on("timeupdate", (event) => {
    const instance = event.detail.plyr;
    if (!instance.paused && !instance.seeking) {
      lastProgressTime = Date.now();
      // 节流保存播放进度（视频/音频），遵守 remember 配置；
      // 与 plyrStallTimer 心跳共用本回调，避免额外定时器。
      const cur = state.current;
      if (cur && (cur.kind === "video" || cur.kind === "audio") && rememberEnabled(cur.kind)) {
        const now = Date.now();
        if (now - lastSavedAt >= PROGRESS_SAVE_INTERVAL) {
          lastSavedAt = now;
          saveProgress(cur.kind, cur.id, element.currentTime || 0);
        }
      }
    }
  });

  plyrStallTimer = setInterval(() => {
    if (!state.plyr || state.plyr.media !== element) {
      clearInterval(plyrStallTimer);
      plyrStallTimer = 0;
      return;
    }

    if (!element.paused && !element.seeking && element.readyState >= 3) {
      const now = Date.now();
      if (now - lastProgressTime > 15000) {
        console.warn(`Playback heartbeat stopped for 15s (Time: ${element.currentTime.toFixed(2)}) - forcing end state`);
        onMediaEnded();
      }
    } else {
      lastProgressTime = Date.now();
    }
  }, 1000);

  {
    let lastSeekTime = 0;
    state.plyr.on("seeking", () => {
      const currentSrc = element.currentSrc || element.src || "";
      if (!currentSrc.includes("transcode=1")) return;

      const now = Date.now();
      if (now - lastSeekTime < 1000) return;
      const targetTime = element.currentTime;
      if (targetTime < 0.1) return;

      logRemote("info", `Transcode seek detected: target=${targetTime}`);
      lastSeekTime = now;

      const url = streamUrl(state.current.id, targetTime) + "&transcode=1";
      const isPaused = element.paused;

      const newSource = {
        type: isVideoElement ? "video" : "audio",
        title: state.current.name || "",
        sources: [{ src: url, type: isVideoElement ? "video/mp4" : "audio/mpeg" }],
      };

      if (isVideoElement) {
        newSource.poster = state.current.coverId ? streamUrl(state.current.coverId) : undefined;
        newSource.tracks = (state.current.subtitles || []).map(s => ({
          kind: "subtitles",
          label: s.label || t("label_subtitle"),
          srclang: s.lang || "zh",
          src: s.src || streamUrl(s.id),
          default: !!s.default
        }));
      }

      state.plyr.source = newSource;

      // 服务端 -ss 偏移后的渐进式流时间线从 0 开始，切勿再用 targetTime 二次设置 currentTime。
      state.plyr.once("ready", () => {
        if (!isPaused && state.plyr) state.plyr.play().catch(() => { });
      });
    });
  }

  try {
    const wrap = element.closest?.(".plyr");
    if (wrap) wrap.style.display = "block";
  } catch { }
  try {
    if (String(element?.tagName || "").toUpperCase() === "VIDEO") {
      state.plyr.on("enterfullscreen", () => {
        const live = getVideoEl();
        try { if (live) live.dataset.fit = "cover"; } catch { }
        try { setFitBtnLabel("cover"); } catch { }
      });
      state.plyr.on("exitfullscreen", () => {
        const live = getVideoEl();
        const saved = gpGet("msp.video.fit") || "contain";
        try { if (live) live.dataset.fit = saved; } catch { }
        try { setFitBtnLabel(saved); } catch { }
      });
    }
  } catch { }
  window.plyrPlayer = state.plyr;
  window.callPlyr = (method, ...args) => {
    if (!state.plyr) throw new Error(t("err_plyr_init"));
    const fn = state.plyr[method];
    if (typeof fn !== "function") throw new Error(t("err_plyr_method", method));
    return fn.apply(state.plyr, args);
  };
  try {
    volumeChangeHandler = () => {
      gpSet("msp.volume", String(element.volume || 1), 500);
      gpSet("msp.muted", element.muted ? "1" : "0", 500);
    };
    element.addEventListener("volumechange", volumeChangeHandler);
  } catch { }
  try {
    rateChangeHandler = () => {
      try { gpSet("msp.rate", String(element.playbackRate || 1)); } catch { }
    };
    element.addEventListener("ratechange", rateChangeHandler);
  } catch { }
  return true;
}

// applySource 设置媒体元素的数据源。对 HLS 播放列表 URL（视频转码）优先走
// hls.js（MediaSource），Safari 回退原生 HLS；其余直连/渐进式 URL 直接设 src。
// 返回 true 表示已应用；HLS 不支持时返回 false 供调用方回退。
export function applySource(element, url, isVideo, onReady) {
  const token = ++hlsAttachToken;
  const nextSid = hlsSessionIdFromUrl(url);
  if (state.hlsSessionId && state.hlsSessionId !== nextSid) {
    stopHlsSession(state.hlsSessionId);
    state.hlsSessionId = null;
  }
  if (nextSid) {
    state.hlsSessionId = nextSid;
  }

  if (isVideo && url && (url.includes("/api/hls/") || url.includes(".m3u8"))) {
    const hasMSE = typeof MediaSource !== "undefined" || typeof ManagedMediaSource !== "undefined";
    if (hasMSE) {
      if (state.hls) {
        try { state.hls.destroy(); } catch { }
        state.hls = null;
      }
      loadHls().then((Hls) => {
        if (token !== hlsAttachToken) return;
        if (nextSid && state.hlsSessionId !== nextSid) return;
        if (Hls && Hls.isSupported()) {
          try {
            const hls = new Hls({ maxBufferLength: 30, maxMaxBufferLength: 60 });
            state.hls = hls;
            if (typeof onReady === "function") {
              hls.once(Hls.Events.MANIFEST_PARSED, () => onReady());
            }
            hls.loadSource(url);
            hls.attachMedia(element);
          } catch (err) {
            console.error("hls.js attach failed", err);
          }
          return;
        }
        // Safari 原生 HLS
        if (element.canPlayType && element.canPlayType("application/vnd.apple.mpegurl")) {
          if (typeof onReady === "function") {
            element.addEventListener("loadedmetadata", () => onReady(), { once: true });
          }
          element.src = url;
        }
      }).catch((err) => {
        console.error("hls.js load failed", err);
      });
      return true;
    }
    // Safari 原生 HLS
    if (element.canPlayType && element.canPlayType("application/vnd.apple.mpegurl")) {
      if (typeof onReady === "function") {
        element.addEventListener("loadedmetadata", () => onReady(), { once: true });
      }
      element.src = url;
      return true;
    }
    return false;
  }
  if (state.hls) {
    try { state.hls.destroy(); } catch { }
    state.hls = null;
  }
  element.src = url;
  if (typeof onReady === "function") {
    element.addEventListener("loadedmetadata", () => onReady(), { once: true });
  }
  return true;
}
