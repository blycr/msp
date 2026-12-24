import { el } from '../state.js';
import { icon } from '../icons.js';

const MAX_TOASTS = 3;

/**
 * Display a non-blocking toast notification (replaces native alert()).
 * @param {string} message
 * @param {{ type?: 'info'|'success'|'error', duration?: number }} [opts]
 */
export function showToast(message, opts = {}) {
  const root = el('toastRoot');
  const text = String(message || '').trim();
  if (!root || !text) return;

  const type = opts.type || 'info';
  const duration = Number.isFinite(opts.duration) ? opts.duration : (type === 'error' ? 4500 : 3000);

  // Deduplicate identical active message
  for (const existing of root.querySelectorAll('.toast')) {
    if (existing.dataset.msg === text) {
      return;
    }
  }

  while (root.children.length >= MAX_TOASTS) {
    root.firstElementChild?.remove();
  }

  const toast = document.createElement('div');
  toast.className = `toast toast--${type}`;
  toast.dataset.msg = text;
  toast.setAttribute('role', type === 'error' ? 'alert' : 'status');

  const iconName = type === 'error' ? 'alertCircle' : (type === 'success' ? 'check' : 'playCircle');
  const iconSpan = document.createElement('span');
  iconSpan.className = 'toast__icon';
  iconSpan.innerHTML = icon(iconName, 16);

  const label = document.createElement('span');
  label.textContent = text;

  toast.append(iconSpan, label);
  root.appendChild(toast);

  requestAnimationFrame(() => toast.classList.add('toast--open'));

  const dismiss = () => {
    toast.classList.remove('toast--open');
    setTimeout(() => toast.remove(), 220);
  };

  toast.addEventListener('click', dismiss);
  if (duration > 0) {
    setTimeout(dismiss, duration);
  }
}
