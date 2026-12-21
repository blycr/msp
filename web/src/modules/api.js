import { state, lsSet, lsGet } from './state.js';
import { t } from './i18n.js';
import { getCfg } from './utils.js';
import { bus } from './eventbus.js';

// DB degradation contract: progress/prefs/favorites endpoints may answer
// 503 + {"error":"db_unavailable"} when the local DB is down. We flip
// state.dbAvailable once, notify the UI (disabled fav buttons + hint note),
// and mark the error so callers can degrade silently (no alerts, no retry).
function markDbUnavailable(res, data) {
  if (res.status === 503 && data && data.error === 'db_unavailable') {
    if (state.dbAvailable !== false) {
      state.dbAvailable = false;
      bus.emit('db:unavailable');
    }
    return true;
  }
  return false;
}

export async function apiRetry(fn, retries = 3, delay = 1000) {
  for (let i = 0; i < retries; i++) {
    try {
      return await fn();
    } catch (e) {
      if (e?.dbUnavailable) throw e; // 降级场景不重试
      if (i === retries - 1) throw e;
      await new Promise(r => setTimeout(r, delay));
    }
  }
}

export async function apiGet(url) {
  const res = await fetch(url, { cache: "no-store", credentials: "include" });
  const ct = res.headers.get("content-type") || "";
  if (!ct.includes("application/json")) {
    const text = await res.text().catch(() => "");
    throw new Error(`${res.status} ${res.statusText}: ${text.slice(0, 200)}`);
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error(data?.error?.message || `${res.status} ${res.statusText}`);
    if (markDbUnavailable(res, data)) err.dbUnavailable = true;
    throw err;
  }
  if (data?.error?.message) throw new Error(data.error.message);
  return data;
}

export async function apiPost(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    credentials: "include",
  });
  if (res.status === 204) return null;
  const ct = res.headers.get("content-type") || "";
  if (!ct.includes("application/json")) {
    const text = await res.text().catch(() => "");
    throw new Error(`${res.status} ${res.statusText}: ${text.slice(0, 200)}`);
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error(data?.error?.message || `${res.status} ${res.statusText}`);
    if (markDbUnavailable(res, data)) err.dbUnavailable = true;
    throw err;
  }
  if (data?.error?.message) throw new Error(data.error.message);
  return data;
}

export function logRemote(level, msg) {
  apiPost("/api/log", { level, msg }).catch(() => { });
}

const probeCache = new Map();

export function probePeek(id) {
  if (!id) return null;
  return probeCache.get(id) || null;
}

export async function probeItem(id) {
  if (!id) return null;
  if (probeCache.has(id)) return probeCache.get(id);
  try {
    const data = await apiGet(`/api/probe?id=${encodeURIComponent(id)}`);
    // Limit cache size to 500 items
    if (probeCache.size > 500) {
      const first = probeCache.keys().next().value;
      probeCache.delete(first);
    }
    probeCache.set(id, data);
    return data;
  } catch {
    return null;
  }
}

export function probeText(p) {
  if (!p) return "";
  const parts = [];
  if (p.container) parts.push(String(p.container).toUpperCase());
  if (p.video) parts.push(String(p.video));
  if (p.audio) parts.push(String(p.audio));
  return parts.length ? `${t("codec_info")}${parts.join(" / ")}` : "";
}

// 创建 HLS 转码会话（视频 seek/Range 支持）：
// 返回 { m3u8, start }，start 是服务端实际使用的起播偏移（秒）。
// 播放列表的时间线从 0 开始，落点应为 currentTime - start。
export async function startHlsSession(id, start) {
  if (!id) return null;
  try {
    const off = Number(start) > 0 ? Number(start) : 0;
    return await apiGet(`/api/stream?id=${encodeURIComponent(id)}&transcode=1&hls=1&start=${off}`);
  } catch {
    return null;
  }
}

export function hlsSessionIdFromUrl(url) {
  const m = String(url || "").match(/\/api\/hls\/([^/]+)\//);
  return m ? decodeURIComponent(m[1]) : null;
}

export function stopHlsSession(sessionId, beacon = false) {
  if (!sessionId) return;
  const sid = encodeURIComponent(sessionId);
  if (beacon && typeof navigator !== "undefined" && typeof navigator.sendBeacon === "function") {
    try {
      navigator.sendBeacon(`/api/hls/${sid}/stop`);
      return;
    } catch { }
  }
  fetch(`/api/hls/${sid}`, {
    method: "DELETE",
    credentials: "include",
    keepalive: true,
  }).catch(() => { });
}


let progressBatchQueue = {};
let progressBatchTimer = 0;

export function reportProgress(id, time) {
  if (!id) return;
  if (state.dbAvailable === false) return; // DB 不可用：静默跳过进度保存
  progressBatchQueue[id] = time;
  if (progressBatchTimer) return;
  progressBatchTimer = setTimeout(() => {
    const batch = { ...progressBatchQueue };
    progressBatchQueue = {};
    progressBatchTimer = 0;
    for (const [batchId, batchTime] of Object.entries(batch)) {
      apiPost("/api/progress", { id: batchId, time: batchTime }).catch(() => { });
    }
  }, 300);
}

export async function getProgress(id) {
  if (!id) return 0;
  if (state.dbAvailable === false) return 0; // DB 不可用：静默跳过进度恢复
  try {
    const res = await apiGet(`/api/progress?id=${encodeURIComponent(id)}`);
    return Number(res.time || 0);
  } catch {
    return 0;
  }
}

export async function loadFavorites() {
  return apiGet('/api/favorites');
}

export async function addFavorite(mediaId) {
  return apiPost('/api/favorites', { mediaId });
}

export async function removeFavorite(mediaId) {
  const res = await fetch(`/api/favorites?id=${encodeURIComponent(mediaId)}`, {
    method: 'DELETE', credentials: 'include',
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    const err = new Error(`${res.status}`);
    if (markDbUnavailable(res, data)) err.dbUnavailable = true;
    throw err;
  }
  return res.json();
}

// Prefs Logic
export async function loadPrefs() {
  try {
    const data = await apiGet("/api/prefs");
    state.prefs = data.prefs || {};
  } catch {
    state.prefs = {};
  }
}

export function gpGet(k) {
  const v = state.prefs?.[k];
  if (v !== undefined && v !== null) return v;
  return lsGet(k);
}

let gpBatchQueue = {};
let gpBatchTimer = 0;

export function gpSet(k, v) {
  state.prefs[k] = v;
  lsSet(k, v);
  if (state.dbAvailable === false) return; // DB 不可用：只落本地，静默跳过服务端同步
  gpBatchQueue[k] = v;
  if (gpBatchTimer) return;
  gpBatchTimer = setTimeout(async () => {
    const batch = { ...gpBatchQueue };
    gpBatchQueue = {};
    gpBatchTimer = 0;
    try {
      await apiPost("/api/prefs", { prefs: batch });
    } catch (e) {
      console.warn("Batch preference save failed", e);
    }
  }, 300); // 300ms batching windows
}

export function rememberEnabled(kind) {
  const override = gpGet(`msp.remember.${kind}`);
  if (override === "1") return true;
  if (override === "0") return false;
  if (kind === "audio") return !!getCfg("playback.audio.remember", true);
  if (kind === "video") return !!getCfg("playback.video.remember", true);
  if (kind === "image") return !!getCfg("playback.image.remember", true);
  return true;
}
