import { bus } from '../eventbus.js';
import { icon } from '../icons.js';

const PHONE_QUERY = '(max-width: 767px), (max-width: 920px) and (max-height: 500px) and (orientation: landscape)';
const TABLET_QUERY = '(min-width: 768px) and (max-width: 1024px) and (min-height: 501px)';

const VIEW_IDS = {
  stage: 'stagePanel',
  playlist: 'playlistPanel',
  sidebar: 'filesPanel',
};

let activeView = 'stage';
let activeDrawer = 'sidebar';
let bound = false;
let phoneMQ = null;
let tabletMQ = null;

export function isPhoneViewport() {
  return phoneMQ?.matches ?? window.matchMedia(PHONE_QUERY).matches;
}

export function isTabletViewport() {
  return tabletMQ?.matches ?? window.matchMedia(TABLET_QUERY).matches;
}

function getPanel(view) {
  const id = VIEW_IDS[view];
  return id ? document.getElementById(id) : null;
}

export function updateMobileNav() {
  const layout = document.querySelector('.layout');
  const nav = document.querySelector('.mobile-nav');
  const tabletTabs = document.getElementById('tabletTabs');

  const phone = isPhoneViewport();
  const tablet = !phone && isTabletViewport();
  const mode = phone ? 'phone' : (tablet ? 'tablet' : 'desktop');
  if (layout) layout.dataset.layoutMode = mode;

  // Phone bottom tab bar state
  if (nav) {
    const buttons = Array.from(nav.querySelectorAll('[data-mobile-view]'));
    for (const button of buttons) {
      const view = button.dataset.mobileView;
      const panel = getPanel(view);
      const available = !!panel && !panel.hidden;
      button.hidden = !available;

      const active = available && view === activeView;
      button.classList.toggle('mobile-nav__item--active', phone && active);
      button.setAttribute('aria-selected', String(phone ? active : view === 'stage'));

      if (panel) {
        panel.classList.toggle('mobile-panel--active', phone && active);
      }
    }

    const activePanel = getPanel(activeView);
    if (phone && (!activePanel || activePanel.hidden)) {
      activeView = 'stage';
      updateMobileNav();
      return;
    }
  }

  // Tablet right-drawer switcher state
  if (tabletTabs) {
    const drawerBtns = Array.from(tabletTabs.querySelectorAll('[data-drawer-view]'));
    for (const button of drawerBtns) {
      const view = button.dataset.drawerView;
      const panel = getPanel(view);
      const available = !!panel && !panel.hidden;
      button.hidden = !available;

      const active = available && view === activeDrawer;
      button.classList.toggle('tablet-tabs__item--active', tablet && active);
      button.setAttribute('aria-selected', String(tablet && active));

      if (panel) {
        panel.classList.toggle('panel--drawer-active', tablet && active);
      }
    }

    const activeDrawerPanel = getPanel(activeDrawer);
    if (tablet && (!activeDrawerPanel || activeDrawerPanel.hidden)) {
      activeDrawer = 'sidebar';
      updateMobileNav();
      return;
    }
  }

  // Clear drawer/mobile flags and sync aria-hidden consistently per tier
  for (const [view, id] of Object.entries(VIEW_IDS)) {
    const panel = document.getElementById(id);
    if (!panel) continue;
    if (mode === 'desktop') {
      panel.classList.remove('mobile-panel--active', 'panel--drawer-active');
      panel.setAttribute('aria-hidden', String(panel.hidden));
    } else if (mode === 'tablet') {
      panel.classList.remove('mobile-panel--active');
      const visible = view === 'stage' || (view === activeDrawer && !panel.hidden);
      panel.setAttribute('aria-hidden', String(!visible));
    } else {
      panel.classList.remove('panel--drawer-active');
      const visible = view === activeView && !panel.hidden;
      panel.setAttribute('aria-hidden', String(!visible));
    }
  }

  bus.emit('mobile:view', activeView);
}

export function setMobileView(view) {
  if (!VIEW_IDS[view] || getPanel(view)?.hidden) return;
  if (isTabletViewport() && (view === 'sidebar' || view === 'playlist')) {
    activeDrawer = view;
  } else {
    activeView = view;
  }
  updateMobileNav();
}

export function bindMobileNav() {
  if (bound) return;
  bound = true;

  // Inject nav icons from central registry (no emoji)
  const navStage = document.getElementById('navIconStage');
  const navPlaylist = document.getElementById('navIconPlaylist');
  const navFiles = document.getElementById('navIconFiles');
  if (navStage) navStage.innerHTML = icon('playCircle', 20);
  if (navPlaylist) navPlaylist.innerHTML = icon('list', 20);
  if (navFiles) navFiles.innerHTML = icon('folder', 20);

  for (const span of document.querySelectorAll('#tabletTabs .tablet-tabs__icon[data-icon]')) {
    span.innerHTML = icon(span.dataset.icon, 15);
  }

  phoneMQ = window.matchMedia(PHONE_QUERY);
  tabletMQ = window.matchMedia(TABLET_QUERY);
  const onViewportChange = () => updateMobileNav();

  for (const mq of [phoneMQ, tabletMQ]) {
    if (mq.addEventListener) mq.addEventListener('change', onViewportChange);
    else mq.addListener(onViewportChange);
  }

  for (const button of document.querySelectorAll('.mobile-nav [data-mobile-view]')) {
    button.addEventListener('click', () => setMobileView(button.dataset.mobileView));
  }

  for (const button of document.querySelectorAll('#tabletTabs [data-drawer-view]')) {
    button.addEventListener('click', () => {
      activeDrawer = button.dataset.drawerView;
      updateMobileNav();
    });
  }

  document.getElementById('btnEmptyBrowse')?.addEventListener('click', () => {
    setMobileView('sidebar');
  });

  // Selecting a file takes phone users straight to the stage player.
  bus.on('play:request', () => {
    if (isPhoneViewport()) {
      setMobileView('stage');
      const stage = document.getElementById('stagePanel');
      if (stage) stage.scrollTop = 0;
    }
  });

  updateMobileNav();
}
