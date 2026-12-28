import { state } from '../state.js';
import { compareNames } from '../utils.js';
import { bus } from '../eventbus.js';

export function currentList() {
  if (!state.media) return [];
  if (state.tab === "favorites") {
    if (!state.favoriteIds?.size) return [];
    const all = [
      ...(state.media.videos || []),
      ...(state.media.audios || []),
      ...(state.media.images || []),
      ...(state.media.others || []),
    ];
    return all.filter(x => state.favoriteIds.has(x.id));
  }
  switch (state.tab) {
    case "video": return state.media.videos || [];
    case "audio": return state.media.audios || [];
    case "image": return state.media.images || [];
    default: return state.media.others || [];
  }
}

function getSortVal(item, field) {
  if (field === "size") return item.size || 0;
  if (field === "date") return item.modTime || 0;
  return String(item.name || "").toLowerCase();
}

let cachedSortSource = null;
let cachedSortField = "";
let cachedSortOrder = 1;
let cachedSortedList = [];

export function sortFiles(list) {
  const field = state.sort?.field || "name";
  const order = state.sort?.order || 1;
  if (list === cachedSortSource && field === cachedSortField && order === cachedSortOrder) {
    return cachedSortedList;
  }
  const sorted = [...list].sort((a, b) => {
    const va = getSortVal(a, field);
    const vb = getSortVal(b, field);
    if (field === "name") {
      return compareNames(a.name, b.name) * order;
    }
    if (va < vb) return -1 * order;
    if (va > vb) return 1 * order;
    return compareNames(a.name, b.name);
  });
  cachedSortSource = list;
  cachedSortField = field;
  cachedSortOrder = order;
  cachedSortedList = sorted;
  return sorted;
}

// 拼音匹配缓存：name -> { full, first }（无调全拼连写 + 首字母）。
// 缓存的是每个 name 的可匹配形式而非 match 结果（查询词每次都变）。
// state.media 引用变化时整体清空失效；由于 key 是 name 本身，残留条目也不会造成错误匹配。
const pinyinCache = new Map();
let pinyinCacheMedia = null;
let pinyinFn = null;
let pinyinPromise = null;

export function preloadPinyin() {
  if (pinyinFn || pinyinPromise) return pinyinPromise;
  pinyinPromise = import('pinyin-pro')
    .then((m) => {
      pinyinFn = m.pinyin;
      cachedFilterSource = null;
      cachedFilterQuery = '';
      bus.emit('search:pinyin-ready');
    })
    .catch(() => {
      pinyinPromise = null;
    });
  return pinyinPromise;
}

function getPinyinForms(name) {
  if (!pinyinFn) return { full: "", first: "" };
  let entry = pinyinCache.get(name);
  if (entry) return entry;
  try {
    const full = pinyinFn(name, { toneType: "none", type: "array" }).join("").toLowerCase();
    const first = pinyinFn(name, { pattern: "first", toneType: "none" }).replace(/\s+/g, "").toLowerCase();
    entry = { full, first };
  } catch {
    entry = { full: "", first: "" };
  }
  pinyinCache.set(name, entry);
  return entry;
}

let cachedFilterSource = null;
let cachedFilterQuery = "";
let cachedFilteredList = [];

export function filterFiles(list) {
  const q = (state.q || "").trim();
  if (!q) return list;
  if (list === cachedFilterSource && q === cachedFilterQuery) {
    return cachedFilteredList;
  }

  let result;
  if (q.startsWith("/") && q.length > 2) {
    const match = q.match(/^\/(.+)\/([a-z]*)$/);
    if (match) {
      try {
        const re = new RegExp(match[1], match[2] || "i");
        result = list.filter(x => re.test(x.name));
      } catch { }
    }
  }

  if (!result) {
    if (state.media !== pinyinCacheMedia) {
      pinyinCache.clear();
      pinyinCacheMedia = state.media;
    }
    const lower = q.toLowerCase();
    const qp = lower.replace(/\s+/g, "");
    if (qp && /[a-z]/i.test(qp) && !pinyinFn) {
      preloadPinyin();
    }
    result = list.filter(x => {
      const name = x.name || "";
      if (name.toLowerCase().includes(lower) || (x.shareLabel || "").toLowerCase().includes(lower)) return true;
      if (!qp) return false;
      const { full, first } = getPinyinForms(name);
      return full.includes(qp) || first.includes(qp);
    });
  }

  cachedFilterSource = list;
  cachedFilterQuery = q;
  cachedFilteredList = result;
  return result;
}
