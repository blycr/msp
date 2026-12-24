import { state, el } from '../state.js';
import { bus } from '../eventbus.js';
import { icon } from '../icons.js';
import { formatName } from '../utils.js';
import { t } from '../i18n.js';
import { playNext } from '../playlist.js';
import { isPhoneViewport, setMobileView } from './mobile.js';
import { getVideoEl } from '../player/core.js';

let currentView = 'stage';
let bound = false;

function getActiveMediaEl() {
  const kind = state.current?.kind;
  if (kind === 'audio') return el('audioEl');
  if (kind === 'video') return getVideoEl();
  return null;
}

function kindIcon(kind) {
  if (kind === 'video') return 'film';
  if (kind === 'audio') return 'musicNote';
  if (kind === 'image') return 'image';
  return 'playCircle';
}

export function updateMiniPlayer() {
  const bar = el('miniPlayer');
  if (!bar) return;

  const item = state.current;
  const shouldShow = isPhoneViewport() && currentView !== 'stage' && !!item && (item.kind === 'video' || item.kind === 'audio');
  bar.hidden = !shouldShow;
  if (!shouldShow) return;

  const titleEl = el('miniTitle');
  if (titleEl) titleEl.textContent = formatName(item);

  const subEl = el('miniSub');
  if (subEl) subEl.textContent = item.shareLabel || t(`kind_${item.kind}`);

  const thumb = el('miniThumb');
  const iconEl = el('miniIcon');
  const thumbSrc = item.kind === 'audio' && item.coverId
    ? `/api/stream?id=${encodeURIComponent(item.coverId)}`
    : (item.kind === 'video' ? `/api/thumbnail?id=${encodeURIComponent(item.id)}` : '');

  if (thumb && iconEl) {
    if (thumbSrc) {
      if (thumb.dataset.src !== thumbSrc) {
        thumb.dataset.src = thumbSrc;
        thumb.src = thumbSrc;
      }
      thumb.hidden = false;
      iconEl.hidden = true;
    } else {
      thumb.hidden = true;
      thumb.removeAttribute('src');
      delete thumb.dataset.src;
      iconEl.innerHTML = icon(kindIcon(item.kind), 18);
      iconEl.hidden = false;
    }
  }

  const playBtn = el('miniPlayBtn');
  const mediaEl = getActiveMediaEl();
  const isPlaying = !!(mediaEl && !mediaEl.paused && !mediaEl.ended);
  if (playBtn) {
    playBtn.innerHTML = icon(isPlaying ? 'pause' : 'play', 18);
  }

  const nextBtn = el('miniNextBtn');
  if (nextBtn) {
    const canNext = state.playlist.items.length > 0 && state.playlist.playIndex < state.playlist.playOrder.length - 1;
    nextBtn.disabled = !canNext;
    nextBtn.innerHTML = icon('skipForward', 17);
  }
}

export function bindMiniPlayer() {
  if (bound) return;
  bound = true;

  const thumb = el('miniThumb');
  const iconEl = el('miniIcon');
  if (thumb) {
    thumb.addEventListener('error', () => {
      thumb.hidden = true;
      thumb.removeAttribute('src');
      if (iconEl) {
        iconEl.innerHTML = icon(kindIcon(state.current?.kind), 18);
        iconEl.hidden = false;
      }
    });
  }

  el('miniOpenBtn')?.addEventListener('click', () => setMobileView('stage'));

  el('miniPlayBtn')?.addEventListener('click', () => {
    const mediaEl = getActiveMediaEl();
    if (!mediaEl) return;
    if (state.plyr && typeof state.plyr.togglePlay === 'function') {
      state.plyr.togglePlay();
    } else if (mediaEl.paused) {
      mediaEl.play().catch(() => { });
    } else {
      mediaEl.pause();
    }
  });

  el('miniNextBtn')?.addEventListener('click', () => {
    playNext(true);
  });

  const playerBox = el('playerBox');
  for (const evt of ['play', 'pause', 'ended']) {
    playerBox?.addEventListener(evt, updateMiniPlayer, true);
  }

  bus.on('mobile:view', (view) => {
    currentView = view || 'stage';
    updateMiniPlayer();
  });

  bus.on('player:current', updateMiniPlayer);
  bus.on('playlist:updated', updateMiniPlayer);
  window.addEventListener('resize', updateMiniPlayer);

  updateMiniPlayer();
}
