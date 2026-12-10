<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'

const IGNORED_TAGS = new Set(['HTML', 'HEAD', 'BODY', 'IFRAME', 'LINK', 'STYLE', 'SCRIPT', 'META', 'TITLE'])
const TOOLTIP_ID = 'sp-global-tooltip'
const SHOW_DELAY_COLD = 500
const SHOW_DELAY_WARM = 500
const FOCUS_SHOW_DELAY = 80
const HIDE_DELAY_MS = 110
const WARM_WINDOW_MS = 280
const VIEWPORT_PADDING = 12
const OFFSET_GAP = 8
const CURSOR_OFFSET_X = 14
const CURSOR_OFFSET_Y = 18
const CURSOR_FLIP_OFFSET_Y = 12

const visible = ref(false)
const tipText = ref('')
const placement = ref<'top' | 'bottom'>('bottom')
const posX = ref(0)
const posY = ref(0)
const tipRef = ref<HTMLElement | null>(null)

let activeEl: Element | null = null
let describedEl: Element | null = null
let triggerSource: 'pointer' | 'focus' | null = null
let showTimer: ReturnType<typeof setTimeout> | null = null
let hideTimer: ReturnType<typeof setTimeout> | null = null
let moveRafId: number | null = null
let hasPointerCoords = false
let lastPointerX = 0
let lastPointerY = 0
let lastHiddenAt = 0
let observer: MutationObserver | null = null

function clearShowTimer() {
  if (showTimer !== null) {
    clearTimeout(showTimer)
    showTimer = null
  }
}

function clearHideTimer() {
  if (hideTimer !== null) {
    clearTimeout(hideTimer)
    hideTimer = null
  }
}

function clearMoveRaf() {
  if (moveRafId !== null) {
    window.cancelAnimationFrame(moveRafId)
    moveRafId = null
  }
}

function normalizeLabel(text?: string | null): string {
  return (text || '').replace(/\s+/g, ' ').trim().toLowerCase()
}

function detachDescribedBy() {
  if (!describedEl)
    return
  if (describedEl.getAttribute('aria-describedby') === TOOLTIP_ID)
    describedEl.removeAttribute('aria-describedby')
  describedEl = null
}

function attachDescribedBy(target: Element, text: string) {
  detachDescribedBy()
  if (target.hasAttribute('aria-describedby'))
    return
  // 提示文本与元素自身可读名称一致时不重复关联 aria-describedby，避免读屏器重复朗读
  const existingName = normalizeLabel(target.getAttribute('aria-label') || target.textContent)
  if (existingName && existingName === normalizeLabel(text))
    return
  target.setAttribute('aria-describedby', TOOLTIP_ID)
  describedEl = target
}

function isTooltipSuppressed(el: Element | null): boolean {
  if (!el)
    return false
  return Boolean(el.closest('[data-sp-no-tooltip], .n-modal.n-card:has(.sp-starter-shell)'))
}

function absorbElementTitle(el: Element) {
  if (IGNORED_TAGS.has(el.tagName))
    return
  if (!el.hasAttribute('title'))
    return
  const raw = (el.getAttribute('title') || '').trim()
  el.removeAttribute('title')
  const isInteractive = el.tagName === 'BUTTON' || el.tagName === 'A'
  const hasAutoAria = el.getAttribute('data-sp-auto-aria') === '1'
  if (isTooltipSuppressed(el)) {
    el.removeAttribute('data-sp-tip')
    if (raw && isInteractive && !normalizeLabel(el.textContent) && (!el.hasAttribute('aria-label') || hasAutoAria)) {
      el.setAttribute('aria-label', raw)
      el.setAttribute('data-sp-auto-aria', '1')
    }
    if (el === activeEl)
      hideTooltip()
    return
  }
  if (raw) {
    el.setAttribute('data-sp-tip', raw)
    if (isInteractive && !normalizeLabel(el.textContent) && (!el.hasAttribute('aria-label') || hasAutoAria)) {
      el.setAttribute('aria-label', raw)
      el.setAttribute('data-sp-auto-aria', '1')
    }
    if (el === activeEl && visible.value) {
      tipText.value = raw
      nextTick(() => {
        if (activeEl === el && visible.value)
          updatePosition(el)
      })
    }
  }
  else {
    el.removeAttribute('data-sp-tip')
    if (hasAutoAria) {
      el.removeAttribute('aria-label')
      el.removeAttribute('data-sp-auto-aria')
    }
    if (el === activeEl)
      hideTooltip()
  }
}

function absorbAncestorTitles(startEl: Element): Element | null {
  const suppressed = isTooltipSuppressed(startEl)
  let curr: Element | null = startEl
  let nearest: Element | null = null
  while (curr && curr !== document.body && curr !== document.documentElement) {
    if (curr.hasAttribute('title'))
      absorbElementTitle(curr)
    if (!suppressed && !nearest) {
      const tip = (curr.getAttribute('data-sp-tip') || '').trim()
      if (tip)
        nearest = curr
    }
    curr = curr.parentElement
  }
  return suppressed ? null : nearest
}

function updatePosition(target: Element): boolean {
  const tipEl = tipRef.value
  if (!tipEl || !target.isConnected) {
    hideTooltip(false)
    return false
  }

  const tipWidth = tipEl.offsetWidth
  const tipHeight = tipEl.offsetHeight
  const vw = window.innerWidth
  const vh = window.innerHeight

  if (triggerSource === 'pointer' && hasPointerCoords) {
    let left = lastPointerX + CURSOR_OFFSET_X
    if (left + tipWidth > vw - VIEWPORT_PADDING)
      left = lastPointerX - tipWidth - CURSOR_OFFSET_X
    left = Math.max(VIEWPORT_PADDING, Math.min(vw - tipWidth - VIEWPORT_PADDING, left))

    let nextPlacement: 'top' | 'bottom' = 'bottom'
    let top = lastPointerY + CURSOR_OFFSET_Y
    if (top + tipHeight > vh - VIEWPORT_PADDING) {
      const flippedTop = lastPointerY - tipHeight - CURSOR_FLIP_OFFSET_Y
      if (flippedTop >= VIEWPORT_PADDING) {
        nextPlacement = 'top'
        top = flippedTop
      }
      else {
        top = Math.max(VIEWPORT_PADDING, vh - tipHeight - VIEWPORT_PADDING)
      }
    }

    placement.value = nextPlacement
    posX.value = Math.round(left)
    posY.value = Math.round(top)
    return true
  }

  const rect = target.getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0) {
    hideTooltip(false)
    return false
  }

  let nextPlacement: 'top' | 'bottom' = 'bottom'
  let top = rect.bottom + OFFSET_GAP
  if (top + tipHeight > vh - VIEWPORT_PADDING) {
    nextPlacement = 'top'
    top = rect.top - tipHeight - OFFSET_GAP
  }
  if (top < VIEWPORT_PADDING)
    top = Math.max(VIEWPORT_PADDING, vh - tipHeight - VIEWPORT_PADDING)

  let left = rect.left + rect.width / 2 - tipWidth / 2
  left = Math.max(VIEWPORT_PADDING, Math.min(vw - tipWidth - VIEWPORT_PADDING, left))

  placement.value = nextPlacement
  posX.value = Math.round(left)
  posY.value = Math.round(top)
  return true
}

function hideTooltip(recordTime = true) {
  clearShowTimer()
  clearHideTimer()
  clearMoveRaf()
  if (visible.value && recordTime)
    lastHiddenAt = Date.now()
  visible.value = false
  activeEl = null
  triggerSource = null
  detachDescribedBy()
}

function scheduleHide() {
  clearShowTimer()
  clearHideTimer()
  hideTimer = setTimeout(() => {
    hideTimer = null
    hideTooltip()
  }, HIDE_DELAY_MS)
}

function isBlockedByGlobalState(target?: Element | null): boolean {
  if (document.body.classList.contains('sp-is-sorting'))
    return true
  if (document.body.classList.contains('sp-desc-editing'))
    return !target?.closest('.sp-menu-desc-action-btn.is-save:not(.is-disabled)')
  return false
}

function scheduleShow(target: Element, text: string, source: 'pointer' | 'focus', customDelay?: number) {
  clearShowTimer()
  clearHideTimer()
  const isWarm = visible.value || (Date.now() - lastHiddenAt) <= WARM_WINDOW_MS
  if (visible.value && activeEl !== target) {
    clearMoveRaf()
    visible.value = false
    detachDescribedBy()
  }
  activeEl = target
  triggerSource = source
  const delay = customDelay ?? (isWarm ? SHOW_DELAY_WARM : SHOW_DELAY_COLD)

  showTimer = setTimeout(() => {
    showTimer = null
    if (activeEl !== target || !target.isConnected)
      return
    if (isBlockedByGlobalState(target))
      return
    tipText.value = text
    attachDescribedBy(target, text)
    nextTick(() => {
      if (activeEl !== target || !target.isConnected)
        return
      if (updatePosition(target))
        visible.value = true
    })
  }, delay)
}

function handlePointerOver(e: PointerEvent) {
  if (e.pointerType === 'touch')
    return
  lastPointerX = e.clientX
  lastPointerY = e.clientY
  hasPointerCoords = true
  const target = e.target
  if (!(target instanceof Element))
    return
  if (isBlockedByGlobalState(target)) {
    hideTooltip(false)
    return
  }

  const tipEl = absorbAncestorTitles(target)
  if (!tipEl) {
    if (activeEl && triggerSource === 'pointer')
      scheduleHide()
    return
  }
  clearHideTimer()
  if (tipEl === activeEl && triggerSource === 'pointer')
    return
  const text = (tipEl.getAttribute('data-sp-tip') || '').trim()
  if (!text) {
    hideTooltip()
    return
  }
  scheduleShow(tipEl, text, 'pointer')
}

function handlePointerMove(e: PointerEvent) {
  if (e.pointerType === 'touch')
    return
  lastPointerX = e.clientX
  lastPointerY = e.clientY
  hasPointerCoords = true
  if (document.body.classList.contains('sp-desc-editing') && !activeEl?.closest('.sp-menu-desc-action-btn.is-save:not(.is-disabled)')) {
    if (visible.value || activeEl)
      hideTooltip(false)
    return
  }
  if (!activeEl || triggerSource !== 'pointer' || !visible.value)
    return
  if (moveRafId !== null)
    return
  moveRafId = window.requestAnimationFrame(() => {
    moveRafId = null
    if (activeEl && triggerSource === 'pointer' && visible.value)
      updatePosition(activeEl)
  })
}

function handlePointerOut(e: PointerEvent) {
  if (!activeEl || triggerSource !== 'pointer')
    return
  const related = e.relatedTarget
  if (related instanceof Node && activeEl.contains(related))
    return
  scheduleHide()
}

function handleFocusIn(e: FocusEvent) {
  const target = e.target
  if (!(target instanceof Element))
    return
  if (isBlockedByGlobalState(target))
    return
  // 仅当元素由键盘等方式清晰聚焦（:focus-visible）时显示视觉提示，避免鼠标点击弹窗自动聚焦时弹出多余提示
  let isFocusVisible = true
  try {
    isFocusVisible = target.matches(':focus-visible')
  }
  catch {
    isFocusVisible = true
  }
  if (!isFocusVisible)
    return

  const tipEl = absorbAncestorTitles(target)
  if (!tipEl) {
    if (activeEl && triggerSource === 'focus')
      hideTooltip(false)
    return
  }
  const text = (tipEl.getAttribute('data-sp-tip') || '').trim()
  if (!text)
    return
  scheduleShow(tipEl, text, 'focus', FOCUS_SHOW_DELAY)
}

function handleFocusOut(e: FocusEvent) {
  if (!activeEl || triggerSource !== 'focus')
    return
  const related = e.relatedTarget
  if (related instanceof Node && activeEl.contains(related))
    return
  hideTooltip(false)
}

function handlePointerDown() {
  hideTooltip(false)
}

function handleScroll() {
  if (visible.value || activeEl)
    hideTooltip(false)
}

function handleKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape')
    hideTooltip(false)
}

function handleWindowBlur() {
  hideTooltip(false)
}

function scanInitialTitles() {
  document.querySelectorAll('[title]').forEach(el => absorbElementTitle(el))
}

onMounted(() => {
  scanInitialTitles()
  observer = new MutationObserver((mutations) => {
    for (const m of mutations) {
      if (m.type === 'attributes' && m.target instanceof Element) {
        if (m.attributeName === 'title') {
          absorbElementTitle(m.target)
        }
        else if (m.attributeName === 'data-sp-tip' && m.target === activeEl) {
          const nextTip = (m.target.getAttribute('data-sp-tip') || '').trim()
          if (!nextTip || isTooltipSuppressed(m.target)) {
            hideTooltip(false)
          }
          else if (visible.value) {
            tipText.value = nextTip
            nextTick(() => {
              if (activeEl === m.target && visible.value)
                updatePosition(m.target as Element)
            })
          }
        }
      }
      else if (m.type === 'childList') {
        m.addedNodes.forEach((node) => {
          if (node instanceof Element) {
            if (node.hasAttribute('title'))
              absorbElementTitle(node)
            node.querySelectorAll?.('[title]').forEach(child => absorbElementTitle(child))
          }
        })
      }
    }
  })
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ['title', 'data-sp-tip'],
  })

  document.addEventListener('pointerover', handlePointerOver, true)
  document.addEventListener('pointermove', handlePointerMove, { capture: true, passive: true })
  document.addEventListener('pointerout', handlePointerOut, true)
  document.addEventListener('pointerdown', handlePointerDown, true)
  document.addEventListener('focusin', handleFocusIn, true)
  document.addEventListener('focusout', handleFocusOut, true)
  window.addEventListener('scroll', handleScroll, true)
  window.addEventListener('keydown', handleKeyDown)
  window.addEventListener('blur', handleWindowBlur)
})

onBeforeUnmount(() => {
  hideTooltip(false)
  observer?.disconnect()
  observer = null
  document.removeEventListener('pointerover', handlePointerOver, true)
  document.removeEventListener('pointermove', handlePointerMove, true)
  document.removeEventListener('pointerout', handlePointerOut, true)
  document.removeEventListener('pointerdown', handlePointerDown, true)
  document.removeEventListener('focusin', handleFocusIn, true)
  document.removeEventListener('focusout', handleFocusOut, true)
  window.removeEventListener('scroll', handleScroll, true)
  window.removeEventListener('keydown', handleKeyDown)
  window.removeEventListener('blur', handleWindowBlur)
})
</script>

<template>
  <Teleport to="body">
    <div
      :id="TOOLTIP_ID"
      ref="tipRef"
      role="tooltip"
      class="sp-global-tooltip sp-global-tooltip-inner"
      :class="[
        visible ? 'is-visible' : '',
        placement === 'bottom' ? 'is-bottom' : 'is-top',
      ]"
      :style="{
        left: `${posX}px`,
        top: `${posY}px`,
      }"
      :aria-hidden="!visible"
    >
      {{ tipText }}
    </div>
  </Teleport>
</template>

<style scoped>
/* 单层直接挂载在 body 下，避免父容器 opacity / will-change 建立 Backdrop Root 导致 backdrop-filter 失效 */
.sp-global-tooltip {
  position: fixed;
  z-index: 9999;
  pointer-events: none;
  max-width: 280px;
  padding: 6px 11px;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-tooltip-border);
  background-color: var(--sp-tooltip-bg);
  color: var(--sp-tooltip-ink);
  backdrop-filter: var(--sp-floating-blur);
  -webkit-backdrop-filter: var(--sp-floating-blur);
  box-shadow: var(--sp-shadow-md);
  font-size: 12px;
  font-weight: 500;
  line-height: 1.45;
  white-space: pre-line;
  word-break: break-word;
  box-sizing: border-box;
  opacity: 0;
  visibility: hidden;
  transform: translateY(4px) scale(0.97);
  transition: opacity 130ms var(--sp-ease),
              visibility 130ms var(--sp-ease),
              transform 140ms var(--sp-ease),
              background-color var(--sp-dur-fast) var(--sp-ease);
}

.sp-global-tooltip.is-bottom {
  transform: translateY(-4px) scale(0.97);
}

.sp-global-tooltip.is-visible {
  opacity: 1;
  visibility: visible;
  transform: translateY(0) scale(1);
}
</style>
