import { state, el } from '../state.js';
import { bus } from '../eventbus.js';
import { formatName } from '../utils.js';
import { playAtIndex } from '../playlist.js';
import { setMobileView } from './mobile.js';

const MAX_INLINE_ITEMS = 30;
let bound = false;

/**
 * Pure helper: slice a bounded window of playlist entries centered near the current track
 * so mobile inline "Up Next" stays lightweight without duplicating a full pager.
 * @returns {Array<{ item: Object, actualIndex: number, playPos: number, isActive: boolean }>}
 */
export function computeStageQueueWindow(items, playOrder, playIndex, maxCount = MAX_INLINE_ITEMS) {
  if (!Array.isArray(items) || !items.length || !Array.isArray(playOrder) || !playOrder.length) {
    return [];
  }
  const total = playOrder.length;
  const safePlayIdx = Math.max(0, Math.min(total - 1, Number.isFinite(playIndex) ? playIndex : 0));
  const limit = Math.max(1, maxCount);

  let start = Math.max(0, safePlayIdx - 2);
  let end = Math.min(total, start + limit);
  if (end - start < limit) {
    start = Math.max(0, end - limit);
  }

  const out = [];
  for (let p = start; p < end; p++) {
    const actualIdx = playOrder[p];
    const item = items[actualIdx];
    if (!item) continue;
    out.push({
      item,
      actualIndex: actualIdx,
      playPos: p,
      isActive: p === safePlayIdx,
    });
  }
  return out;
}

export function renderStageQueue() {
  const section = el('stageQueue');
  const listEl = el('stageQueueList');
  const countEl = el('stageQueueCount');
  if (!section || !listEl) return;

  const cur = state.current;
  const items = state.playlist.items || [];
  const playOrder = state.playlist.playOrder || [];
  const shouldShow = !!cur && (cur.kind === 'video' || cur.kind === 'image') && items.length > 0 && playOrder.length > 0;

  section.hidden = !shouldShow;
  if (!shouldShow) {
    listEl.innerHTML = '';
    return;
  }

  const entries = computeStageQueueWindow(items, playOrder, state.playlist.playIndex, MAX_INLINE_ITEMS);
  if (countEl) {
    const curPos = Math.max(1, (state.playlist.playIndex >= 0 ? state.playlist.playIndex : 0) + 1);
    countEl.textContent = `${curPos}/${playOrder.length}`;
  }

  const frag = document.createDocumentFragment();
  for (const entry of entries) {
    const row = document.createElement('div');
    row.className = 'plitem' + (entry.isActive ? ' plitem--active' : '');
    row.setAttribute('role', 'button');
    row.tabIndex = 0;
    row.setAttribute('aria-current', String(entry.isActive));
    row.dataset.playPos = String(entry.playPos);

    if (entry.item.kind === 'video') {
      const thumb = document.createElement('img');
      thumb.className = 'plitem__thumb';
      thumb.loading = 'lazy';
      thumb.alt = '';
      thumb.src = `/api/thumbnail?id=${encodeURIComponent(entry.item.id)}`;
      thumb.addEventListener('error', () => thumb.removeAttribute('src'), { once: true });
      row.appendChild(thumb);
    } else {
      const idx = document.createElement('div');
      idx.className = 'plitem__idx';
      idx.textContent = String(entry.playPos + 1);
      row.appendChild(idx);
    }

    const main = document.createElement('div');
    main.className = 'plitem__main';

    const name = document.createElement('div');
    name.className = 'plitem__name';
    name.textContent = formatName(entry.item);

    const sub = document.createElement('div');
    sub.className = 'plitem__sub';
    sub.textContent = `${entry.item.shareLabel || ''} · ${(entry.item.ext || '').replace('.', '').toUpperCase()}`;

    main.append(name, sub);
    row.appendChild(main);
    frag.appendChild(row);
  }

  listEl.innerHTML = '';
  listEl.appendChild(frag);
}

export function bindStageQueue() {
  if (bound) return;
  bound = true;

  const listEl = el('stageQueueList');
  if (listEl) {
    listEl.addEventListener('click', (e) => {
      const row = e.target.closest('.plitem[data-play-pos]');
      if (!row) return;
      const playPos = Number(row.dataset.playPos);
      if (Number.isInteger(playPos) && playPos >= 0) {
        playAtIndex(playPos, true, true);
      }
    });
    listEl.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' && e.key !== ' ') return;
      const row = e.target.closest('.plitem[data-play-pos]');
      if (!row) return;
      e.preventDefault();
      const playPos = Number(row.dataset.playPos);
      if (Number.isInteger(playPos) && playPos >= 0) {
        playAtIndex(playPos, true, true);
      }
    });
  }

  el('stageQueueAll')?.addEventListener('click', () => {
    setMobileView('playlist');
  });

  bus.on('playlist:updated', renderStageQueue);
  bus.on('player:current', renderStageQueue);
  renderStageQueue();
}
