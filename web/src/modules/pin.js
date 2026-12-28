import { el } from './state.js';
import { t } from './i18n.js';

export function showPinDialog() {
  const backdrop = el("pinBackdrop");
  const dialog = el("pinDlg");
  const input = el("pinInput");
  const errorEl = el("pinError");

  backdrop.classList.add("dialog--open");
  dialog.classList.add("dialog--open");

  // Update i18n
  el("pinDlgTitle").textContent = t("pin_title");
  el("pinDlgNote").textContent = t("pin_note");
  input.placeholder = t("pin_placeholder");
  el("btnSubmitPin").textContent = t("pin_submit");
  errorEl.textContent = "";

  // Focus input
  setTimeout(() => input.focus(), 100);
}

function hidePinDialog() {
  el("pinBackdrop").classList.remove("dialog--open");
  el("pinDlg").classList.remove("dialog--open");
  el("pinInput").value = "";
  el("pinError").textContent = "";
}

async function verifyPin(pin) {
  try {
    const res = await fetch("/api/pin", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ pin }),
      credentials: "include",
    });
    const data = await res.json().catch(() => ({}));
    if (res.status === 429 || data?.locked) {
      return { valid: false, locked: true };
    }
    return { valid: res.ok && data?.valid === true, locked: false };
  } catch (e) {
    console.error("PIN verification failed:", e);
    return { valid: false, locked: false };
  }
}

export async function fetchAuthAndConfig() {
  try {
    const response = await fetch("/api/config", { cache: "no-store", credentials: "include" });

    if (response.status === 401) {
      return { pinRequired: true, configData: null };
    }

    if (response.ok) {
      const configData = await response.json();
      if (configData?.config?.security?.pinEnabled) {
        // Probe a lightweight protected endpoint instead of pulling full /api/media
        const testResponse = await fetch("/api/prefs", { cache: "no-store", credentials: "include" });
        if (testResponse.status === 401) {
          return { pinRequired: true, configData };
        }
      }
      return { pinRequired: false, configData };
    }

    return { pinRequired: false, configData: null };
  } catch {
    return { pinRequired: false, configData: null };
  }
}

export async function checkPinRequired() {
  const { pinRequired } = await fetchAuthAndConfig();
  return pinRequired;
}

export function bindPinDialog() {
  const submitBtn = el("btnSubmitPin");
  const input = el("pinInput");
  const errorEl = el("pinError");
  const form = el("pinForm");

  const handleSubmit = async () => {
    const pin = input.value.trim();
    if (!pin) {
      errorEl.textContent = t("pin_error");
      return;
    }

    submitBtn.disabled = true;
    submitBtn.textContent = t("pin_checking");
    errorEl.textContent = "";

    const result = await verifyPin(pin);

    if (result.valid) {
      hidePinDialog();
      // Reload the page to start fresh with authenticated session
      window.location.reload();
    } else {
      errorEl.textContent = t(result.locked ? "pin_locked" : "pin_error");
      submitBtn.disabled = false;
      submitBtn.textContent = t("pin_submit");
      input.value = "";
      input.focus();
    }
  };

  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    handleSubmit();
  });
}
