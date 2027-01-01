// Prevents browser password managers (Bitwarden, 1Password, LastPass, Proton Pass,
// Dashlane) from misclassifying search boxes, Ant Design Select comboboxes, filter
// inputs, and non-login API token / secret fields as login or new-password fields,
// while strictly preserving real credential forms marked with data-allow-password-manager="true".

const ALLOWED_AUTOCOMPLETE_TOKENS = new Set([
  'username',
  'current-password',
  'new-password',
  'one-time-code',
])

const NON_TEXT_INPUT_TYPES = new Set([
  'hidden',
  'submit',
  'reset',
  'button',
  'checkbox',
  'radio',
  'file',
  'image',
  'range',
  'color',
])

function isComboboxInput(el: Element): boolean {
  return (
    el.classList.contains('ant-select-selection-search-input') ||
    el.getAttribute('role') === 'combobox'
  )
}

function shouldIgnoreForPasswordManagers(el: Element): el is HTMLInputElement | HTMLTextAreaElement {
  if (!(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement)) {
    return false
  }
  if (isComboboxInput(el)) {
    return true
  }
  if (el instanceof HTMLInputElement) {
    const inputType = (el.getAttribute('type') || 'text').toLowerCase()
    if (NON_TEXT_INPUT_TYPES.has(inputType)) {
      return false
    }
  }
  // Only allow password managers inside explicitly opted-in authentication/credential forms
  // (login form, admin password change & TOTP forms). All other password-masked fields such as
  // Telegram Bot Token, WebDAV/S3 secrets, MaxMind keys, and HMAC secrets are ignored so password
  // managers never offer to autofill or overwrite the administrator's login password.
  if (el.closest('[data-allow-password-manager="true"]')) {
    if (el instanceof HTMLInputElement && (el.getAttribute('type') || '').toLowerCase() === 'password') {
      return false
    }
    const ac = (el.getAttribute('autocomplete') || '').trim().toLowerCase()
    if (ac) {
      for (const token of ac.split(/\s+/)) {
        if (ALLOWED_AUTOCOMPLETE_TOKENS.has(token)) {
          return false
        }
      }
    }
  }
  return true
}

function applyIgnoreAttributes(el: Element): void {
  if (!shouldIgnoreForPasswordManagers(el)) return
  if (el.getAttribute('data-bwignore') !== 'true') {
    el.setAttribute('data-bwignore', 'true')
  }
  if (el.getAttribute('data-1p-ignore') !== 'true') {
    el.setAttribute('data-1p-ignore', 'true')
  }
  if (el.getAttribute('data-lpignore') !== 'true') {
    el.setAttribute('data-lpignore', 'true')
  }
  if (el.getAttribute('data-protonpass-ignore') !== 'true') {
    el.setAttribute('data-protonpass-ignore', 'true')
  }
  if (el.getAttribute('data-form-type') !== 'other') {
    el.setAttribute('data-form-type', 'other')
  }
  if (isComboboxInput(el) || !el.hasAttribute('autocomplete') || el.getAttribute('autocomplete') === 'new-password') {
    el.setAttribute('autocomplete', 'off')
  }
  if (isComboboxInput(el)) {
    el.setAttribute('spellcheck', 'false')
    el.setAttribute('autocorrect', 'off')
    el.setAttribute('autocapitalize', 'off')
  }
}

function scanSubtree(root: ParentNode): void {
  if (root instanceof Element && (root.tagName === 'INPUT' || root.tagName === 'TEXTAREA')) {
    applyIgnoreAttributes(root)
  }
  const fields = root.querySelectorAll('input, textarea')
  for (let i = 0; i < fields.length; i++) {
    applyIgnoreAttributes(fields[i])
  }
}

let installed = false

export function installAutofillGuard(): void {
  if (installed || typeof document === 'undefined') return
  installed = true

  scanSubtree(document)

  const target = document.documentElement || document.body
  if (target && typeof MutationObserver !== 'undefined') {
    const observer = new MutationObserver(mutations => {
      for (let i = 0; i < mutations.length; i++) {
        const added = mutations[i].addedNodes
        for (let j = 0; j < added.length; j++) {
          const node = added[j]
          if (node instanceof Element) {
            scanSubtree(node)
          }
        }
      }
    })
    observer.observe(target, { childList: true, subtree: true })
  }

  document.addEventListener(
    'focusin',
    event => {
      if (event.target instanceof Element) {
        applyIgnoreAttributes(event.target)
      }
    },
    true,
  )
}
