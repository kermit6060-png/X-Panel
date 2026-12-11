import type { PageToastAction, PageToastPayload, PageToastVariant, ThemeMode } from '@/shared/types'
import { computeGlobalRadiusTokens } from '@/shared/radius'

const TOAST_HOST_ID = 'ange-panel-page-toast-host'
const SVG_NS = 'http://www.w3.org/2000/svg'

const DEFAULT_DURATION_MS: Record<PageToastVariant, number> = {
  loading: 15000,
  success: 3000,
  warning: 3800,
  error: 4500,
}

interface ActiveToastController {
  host: HTMLDivElement
  shadow: ShadowRoot
  card: HTMLDivElement
  iconSlot: HTMLSpanElement
  messageEl: HTMLSpanElement
  dividerEl: HTMLSpanElement
  detailEl: HTMLSpanElement
  actionBtn: HTMLButtonElement
  closeBtn: HTMLButtonElement
  dismissTimer: number | null
  removeTimer: number | null
  hovering: boolean
  currentDuration: number
  currentAction: PageToastAction | undefined
  onAction: ((action: PageToastAction) => void) | null
}

let activeCtrl: ActiveToastController | null = null

function resolveDarkTheme(theme: ThemeMode): boolean {
  if (theme === 'dark')
    return true
  if (theme === 'light')
    return false
  try {
    return Boolean(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches)
  }
  catch {
    return false
  }
}

function buildToastRadiusCss(enabled: boolean, rawPx: number): { card: string; btn: string } {
  const r = computeGlobalRadiusTokens(enabled, rawPx)
  if (r.base === 0) {
    return { card: '0px', btn: '0px' }
  }
  return {
    card: r.base >= 14 ? '999px' : `${r.sm}px`,
    btn: r.base >= 14 ? '999px' : `${r.xs}px`,
  }
}

function createSvgIcon(variant: PageToastVariant): SVGSVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('width', '17')
  svg.setAttribute('height', '17')
  svg.setAttribute('fill', 'none')
  svg.setAttribute('stroke', 'currentColor')
  svg.setAttribute('stroke-width', '1.85')
  svg.setAttribute('stroke-linecap', 'round')
  svg.setAttribute('stroke-linejoin', 'round')
  svg.setAttribute('aria-hidden', 'true')

  if (variant === 'loading') {
    svg.classList.add('sp-spin')
    const track = document.createElementNS(SVG_NS, 'circle')
    track.setAttribute('cx', '12')
    track.setAttribute('cy', '12')
    track.setAttribute('r', '8.5')
    track.setAttribute('opacity', '0.22')
    svg.appendChild(track)

    const arc = document.createElementNS(SVG_NS, 'path')
    arc.setAttribute('d', 'M12 3.5a8.5 8.5 0 0 1 8.5 8.5')
    svg.appendChild(arc)
    return svg
  }

  const ring = document.createElementNS(SVG_NS, 'circle')
  ring.setAttribute('cx', '12')
  ring.setAttribute('cy', '12')
  ring.setAttribute('r', '9.25')
  svg.appendChild(ring)

  if (variant === 'success') {
    const check = document.createElementNS(SVG_NS, 'path')
    check.setAttribute('d', 'M8.4 12.2l2.35 2.35 4.85-4.95')
    svg.appendChild(check)
  }
  else if (variant === 'warning') {
    const stem = document.createElementNS(SVG_NS, 'line')
    stem.setAttribute('x1', '12')
    stem.setAttribute('y1', '7.8')
    stem.setAttribute('x2', '12')
    stem.setAttribute('y2', '12.8')
    svg.appendChild(stem)

    const dot = document.createElementNS(SVG_NS, 'circle')
    dot.setAttribute('cx', '12')
    dot.setAttribute('cy', '16')
    dot.setAttribute('r', '0.9')
    dot.setAttribute('fill', 'currentColor')
    dot.setAttribute('stroke', 'none')
    svg.appendChild(dot)
  }
  else {
    const cross1 = document.createElementNS(SVG_NS, 'path')
    cross1.setAttribute('d', 'M9.2 9.2l5.6 5.6')
    svg.appendChild(cross1)

    const cross2 = document.createElementNS(SVG_NS, 'path')
    cross2.setAttribute('d', 'M14.8 9.2l-5.6 5.6')
    svg.appendChild(cross2)
  }

  return svg
}

function createCloseSvg(): SVGSVGElement {
  const svg = document.createElementNS(SVG_NS, 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('width', '13')
  svg.setAttribute('height', '13')
  svg.setAttribute('fill', 'none')
  svg.setAttribute('stroke', 'currentColor')
  svg.setAttribute('stroke-width', '2')
  svg.setAttribute('stroke-linecap', 'round')
  svg.setAttribute('stroke-linejoin', 'round')
  svg.setAttribute('aria-hidden', 'true')

  const p = document.createElementNS(SVG_NS, 'path')
  p.setAttribute('d', 'M6 6l12 12M18 6L6 18')
  svg.appendChild(p)
  return svg
}

const TOAST_STYLES = `
:host {
  all: initial;
  position: fixed !important;
  top: 16px !important;
  left: 50% !important;
  transform: translateX(-50%) !important;
  z-index: 2147483647 !important;
  pointer-events: none !important;
  max-width: calc(100vw - 32px) !important;
  display: block !important;
}

.sp-toast {
  --sp-bg: rgba(255, 255, 255, 0.94);
  --sp-bg-hover: rgba(255, 255, 255, 0.98);
  --sp-border: rgba(228, 228, 231, 0.95);
  --sp-ink: #18181B;
  --sp-muted: #71717A;
  --sp-divider: rgba(24, 24, 27, 0.12);
  --sp-shadow: 0 10px 28px rgba(15, 23, 42, 0.11), 0 2px 6px rgba(15, 23, 42, 0.05);
  --sp-accent: #0F766E;
  --sp-accent-hover-bg: rgba(15, 118, 110, 0.10);
  --sp-close-hover-bg: rgba(24, 24, 27, 0.07);
  --sp-icon-loading: #0F766E;
  --sp-icon-success: #15803D;
  --sp-icon-warning: #B45309;
  --sp-icon-error: #B91C1C;
  --sp-card-radius: 999px;
  --sp-btn-radius: 999px;

  box-sizing: border-box;
  pointer-events: auto;
  display: inline-flex;
  align-items: center;
  gap: 9px;
  min-height: 40px;
  max-width: min(560px, calc(100vw - 32px));
  padding: 8px 14px 8px 13px;
  border-radius: var(--sp-card-radius);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-bg);
  color: var(--sp-ink);
  backdrop-filter: blur(14px);
  -webkit-backdrop-filter: blur(14px);
  box-shadow: var(--sp-shadow);
  font-family: 'Geist', 'Satoshi', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Hiragino Sans GB', 'Noto Sans SC', 'Microsoft YaHei', sans-serif;
  font-size: 13.5px;
  font-weight: 500;
  line-height: 1.4;
  letter-spacing: -0.005em;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
  opacity: 0;
  transform: translateY(-10px) scale(0.98);
  transition:
    opacity 200ms cubic-bezier(0.16, 1, 0.3, 1),
    transform 200ms cubic-bezier(0.16, 1, 0.3, 1),
    background-color 160ms ease;
}

.sp-toast[data-theme='dark'] {
  --sp-bg: rgba(20, 21, 25, 0.94);
  --sp-bg-hover: rgba(26, 28, 34, 0.98);
  --sp-border: rgba(255, 255, 255, 0.12);
  --sp-ink: #F4F4F5;
  --sp-muted: #A1A1AA;
  --sp-divider: rgba(255, 255, 255, 0.14);
  --sp-shadow: 0 12px 32px rgba(0, 0, 0, 0.48), inset 0 1px 0 rgba(255, 255, 255, 0.06);
  --sp-accent: #2DD4BF;
  --sp-accent-hover-bg: rgba(45, 212, 191, 0.15);
  --sp-close-hover-bg: rgba(255, 255, 255, 0.10);
  --sp-icon-loading: #2DD4BF;
  --sp-icon-success: #4ADE80;
  --sp-icon-warning: #FBBF24;
  --sp-icon-error: #F87171;
}

.sp-toast.is-visible {
  opacity: 1;
  transform: translateY(0) scale(1);
}

.sp-toast:hover {
  background-color: var(--sp-bg-hover);
}

.sp-icon {
  width: 18px;
  height: 18px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.sp-toast[data-variant='loading'] .sp-icon { color: var(--sp-icon-loading); }
.sp-toast[data-variant='success'] .sp-icon { color: var(--sp-icon-success); }
.sp-toast[data-variant='warning'] .sp-icon { color: var(--sp-icon-warning); }
.sp-toast[data-variant='error'] .sp-icon { color: var(--sp-icon-error); }

.sp-spin {
  animation: sp-toast-spin 850ms linear infinite;
}

@keyframes sp-toast-spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}

.sp-msg {
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sp-divider {
  width: 1px;
  height: 12px;
  background-color: var(--sp-divider);
  flex-shrink: 0;
}

.sp-detail {
  min-width: 0;
  max-width: 180px;
  font-family: 'Geist Mono', 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  font-weight: 400;
  color: var(--sp-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sp-action {
  appearance: none;
  border: none;
  background: transparent;
  color: var(--sp-accent);
  font-family: inherit;
  font-size: 12.5px;
  font-weight: 600;
  line-height: 1.2;
  padding: 4px 9px;
  margin-left: 2px;
  border-radius: var(--sp-btn-radius);
  cursor: pointer;
  flex-shrink: 0;
  transition: background-color 150ms ease, transform 150ms cubic-bezier(0.16, 1, 0.3, 1);
}

.sp-action:hover {
  background-color: var(--sp-accent-hover-bg);
}

.sp-action:active {
  transform: scale(0.97);
}

.sp-action:focus-visible,
.sp-close:focus-visible {
  outline: 2px solid var(--sp-accent);
  outline-offset: 2px;
}

.sp-close {
  appearance: none;
  border: none;
  background: transparent;
  color: var(--sp-muted);
  width: 22px;
  height: 22px;
  margin-left: 1px;
  margin-right: -4px;
  padding: 0;
  border-radius: var(--sp-btn-radius);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  flex-shrink: 0;
  transition: color 150ms ease, background-color 150ms ease, transform 150ms cubic-bezier(0.16, 1, 0.3, 1);
}

.sp-close:hover {
  color: var(--sp-ink);
  background-color: var(--sp-close-hover-bg);
}

.sp-close:active {
  transform: scale(0.93);
}

.is-hidden {
  display: none !important;
}

@media (max-width: 540px) {
  .sp-divider,
  .sp-detail {
    display: none !important;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sp-toast,
  .sp-action,
  .sp-close {
    transition-duration: 0.01ms !important;
  }
  .sp-spin {
    animation-duration: 1600ms !important;
  }
}
`

function clearTimers(ctrl: ActiveToastController): void {
  if (ctrl.dismissTimer !== null) {
    window.clearTimeout(ctrl.dismissTimer)
    ctrl.dismissTimer = null
  }
  if (ctrl.removeTimer !== null) {
    window.clearTimeout(ctrl.removeTimer)
    ctrl.removeTimer = null
  }
}

function dismissToast(ctrl: ActiveToastController): void {
  clearTimers(ctrl)
  ctrl.hovering = false
  ctrl.card.classList.remove('is-visible')
  ctrl.removeTimer = window.setTimeout(() => {
    ctrl.removeTimer = null
    if (ctrl.host.parentNode) {
      ctrl.host.parentNode.removeChild(ctrl.host)
    }
    if (activeCtrl === ctrl) {
      activeCtrl = null
    }
  }, 210)
}

function scheduleDismiss(ctrl: ActiveToastController, delayMs: number): void {
  if (ctrl.dismissTimer !== null) {
    window.clearTimeout(ctrl.dismissTimer)
    ctrl.dismissTimer = null
  }
  if (ctrl.hovering || delayMs <= 0)
    return
  ctrl.dismissTimer = window.setTimeout(() => {
    ctrl.dismissTimer = null
    dismissToast(ctrl)
  }, delayMs)
}

function ensureToastController(): ActiveToastController | null {
  if (activeCtrl && activeCtrl.host.isConnected) {
    return activeCtrl
  }

  const mountTarget = document.documentElement || document.body
  if (!mountTarget)
    return null

  const stale = document.getElementById(TOAST_HOST_ID)
  if (stale && stale.parentNode) {
    stale.parentNode.removeChild(stale)
  }

  const host = document.createElement('div')
  host.id = TOAST_HOST_ID
  const shadow = host.attachShadow({ mode: 'open' })

  const style = document.createElement('style')
  style.textContent = TOAST_STYLES
  shadow.appendChild(style)

  const card = document.createElement('div')
  card.className = 'sp-toast'

  const iconSlot = document.createElement('span')
  iconSlot.className = 'sp-icon'
  iconSlot.setAttribute('aria-hidden', 'true')

  const messageEl = document.createElement('span')
  messageEl.className = 'sp-msg'

  const dividerEl = document.createElement('span')
  dividerEl.className = 'sp-divider is-hidden'
  dividerEl.setAttribute('aria-hidden', 'true')

  const detailEl = document.createElement('span')
  detailEl.className = 'sp-detail is-hidden'

  const actionBtn = document.createElement('button')
  actionBtn.type = 'button'
  actionBtn.className = 'sp-action is-hidden'

  const closeBtn = document.createElement('button')
  closeBtn.type = 'button'
  closeBtn.className = 'sp-close'
  closeBtn.appendChild(createCloseSvg())

  card.appendChild(iconSlot)
  card.appendChild(messageEl)
  card.appendChild(dividerEl)
  card.appendChild(detailEl)
  card.appendChild(actionBtn)
  card.appendChild(closeBtn)
  shadow.appendChild(card)

  const ctrl: ActiveToastController = {
    host,
    shadow,
    card,
    iconSlot,
    messageEl,
    dividerEl,
    detailEl,
    actionBtn,
    closeBtn,
    dismissTimer: null,
    removeTimer: null,
    hovering: false,
    currentDuration: DEFAULT_DURATION_MS.success,
    currentAction: undefined,
    onAction: null,
  }

  card.addEventListener('mouseenter', () => {
    ctrl.hovering = true
    if (ctrl.dismissTimer !== null) {
      window.clearTimeout(ctrl.dismissTimer)
      ctrl.dismissTimer = null
    }
  })

  card.addEventListener('mouseleave', () => {
    ctrl.hovering = false
    scheduleDismiss(ctrl, Math.min(ctrl.currentDuration, 1800))
  })

  actionBtn.addEventListener('click', () => {
    const act = ctrl.currentAction
    const handler = ctrl.onAction
    dismissToast(ctrl)
    if (act && handler) {
      handler(act)
    }
  })

  closeBtn.addEventListener('click', () => {
    dismissToast(ctrl)
  })

  mountTarget.appendChild(host)
  activeCtrl = ctrl
  return ctrl
}

/**
 * 在当前网页正上方展示统一风格悬浮提示（Shadow DOM 隔离，支持原地无缝更新状态）。
 */
export function showInPageToast(
  payload: PageToastPayload,
  onAction?: (action: PageToastAction) => void,
): boolean {
  const ctrl = ensureToastController()
  if (!ctrl)
    return false

  clearTimers(ctrl)

  const isDark = resolveDarkTheme(payload.theme)
  const radii = buildToastRadiusCss(payload.globalRadiusEnabled, payload.globalRadiusPx)

  ctrl.card.setAttribute('data-theme', isDark ? 'dark' : 'light')
  ctrl.card.setAttribute('data-variant', payload.variant)
  ctrl.card.setAttribute('role', payload.variant === 'error' ? 'alert' : 'status')
  ctrl.card.setAttribute('aria-live', payload.variant === 'error' ? 'assertive' : 'polite')
  ctrl.card.style.setProperty('--sp-card-radius', radii.card)
  ctrl.card.style.setProperty('--sp-btn-radius', radii.btn)

  ctrl.iconSlot.replaceChildren(createSvgIcon(payload.variant))
  ctrl.messageEl.textContent = payload.message

  const detail = (payload.detail || '').trim()
  if (detail && payload.variant !== 'loading') {
    ctrl.detailEl.textContent = detail
    ctrl.detailEl.title = detail
    ctrl.dividerEl.classList.remove('is-hidden')
    ctrl.detailEl.classList.remove('is-hidden')
  }
  else {
    ctrl.detailEl.textContent = ''
    ctrl.dividerEl.classList.add('is-hidden')
    ctrl.detailEl.classList.add('is-hidden')
  }

  const actionLabel = (payload.actionLabel || '').trim()
  if (actionLabel && payload.action) {
    ctrl.actionBtn.textContent = actionLabel
    ctrl.actionBtn.classList.remove('is-hidden')
    ctrl.currentAction = payload.action
    ctrl.onAction = onAction || null
  }
  else {
    ctrl.actionBtn.textContent = ''
    ctrl.actionBtn.classList.add('is-hidden')
    ctrl.currentAction = undefined
    ctrl.onAction = null
  }

  if (payload.variant === 'loading') {
    ctrl.closeBtn.classList.add('is-hidden')
  }
  else {
    ctrl.closeBtn.setAttribute('aria-label', payload.dismissLabel || 'Dismiss')
    ctrl.closeBtn.classList.remove('is-hidden')
  }

  ctrl.currentDuration = typeof payload.durationMs === 'number' && payload.durationMs > 0
    ? payload.durationMs
    : DEFAULT_DURATION_MS[payload.variant]

  window.requestAnimationFrame(() => {
    ctrl.card.classList.add('is-visible')
  })
  scheduleDismiss(ctrl, ctrl.currentDuration)
  return true
}
