const FLOATING_PANEL_SELECTOR = [
  '.n-dropdown-menu',
  '.n-popover:not(.n-tooltip)',
  '.n-base-select-menu',
  '.n-color-picker-panel',
  '.sp-engine-popover',
].join(', ')

function isElementLeaving(el: Element): boolean {
  let curr: Element | null = el
  while (curr && curr !== document.body && curr !== document.documentElement) {
    if (typeof curr.className === 'string' && curr.className.includes('-leave-active'))
      return true
    curr = curr.parentElement
  }
  return false
}

function isElementEntering(el: Element): boolean {
  let curr: Element | null = el
  while (curr && curr !== document.body && curr !== document.documentElement) {
    if (typeof curr.className === 'string' && (curr.className.includes('-enter-active') || curr.className.includes('-enter-from')))
      return true
    curr = curr.parentElement
  }
  return false
}

export function isFloatingPanelVisible(el: HTMLElement): boolean {
  if (!el.isConnected || isElementLeaving(el))
    return false
  const style = window.getComputedStyle(el)
  if (style.display === 'none' || style.visibility === 'hidden')
    return false
  if (!isElementEntering(el) && Number.parseFloat(style.opacity || '1') <= 0.01)
    return false
  const rect = el.getBoundingClientRect()
  return rect.width > 0 && rect.height > 0
}

export function getVisibleFloatingPanels(): HTMLElement[] {
  if (typeof document === 'undefined')
    return []
  const nodes = document.querySelectorAll<HTMLElement>(FLOATING_PANEL_SELECTOR)
  const visible: HTMLElement[] = []
  for (let i = 0; i < nodes.length; i++) {
    const el = nodes[i]
    if (isFloatingPanelVisible(el))
      visible.push(el)
  }
  return visible
}

export function hasVisibleFloatingPanel(): boolean {
  return getVisibleFloatingPanels().length > 0
}

/**
 * 全局弹层外部点击防穿透守卫：
 * 任意下拉菜单、气泡面板、选择器或取色面板展开时，在外部区域点击仅关闭对应浮层，
 * 拦截紧随其后的 click / dblclick / auxclick / contextmenu 与输入框聚焦，避免误触发底层图标或按钮。
 */
export function installFloatingDismissGuard(): () => void {
  if (typeof window === 'undefined' || typeof document === 'undefined')
    return () => {}

  let armedPanels: HTMLElement[] = []
  let armedButton: number | null = null
  let armedTouch = false
  let armedTouchMoved = false
  let armedTouchStartX = 0
  let armedTouchStartY = 0
  let armedContextMenuConsumed = false
  let suppressTailClickUntil = 0
  let suppressTailContextMenuUntil = 0
  let suppressTailDblClickUntil = 0
  let syncScheduled = false

  const isDescEditingActive = () => document.body.classList.contains('sp-desc-editing')

  const syncFloatingOpenState = () => {
    const panels = getVisibleFloatingPanels()
    const hasOpen = panels.length > 0
    document.body.classList.toggle('sp-floating-open', hasOpen)

    let activeGroup = ''
    for (let i = panels.length - 1; i >= 0; i--) {
      const g = panels[i].getAttribute('data-sp-floating-group')
      if (g) {
        activeGroup = g
        break
      }
    }
    if (activeGroup)
      document.body.setAttribute('data-sp-floating-active-group', activeGroup)
    else
      document.body.removeAttribute('data-sp-floating-active-group')
  }

  const scheduleSyncFloatingOpenState = () => {
    if (syncScheduled)
      return
    syncScheduled = true
    Promise.resolve().then(() => {
      syncScheduled = false
      syncFloatingOpenState()
    })
  }

  const isFloatingContainerNode = (node: Node | null): boolean => {
    if (!(node instanceof Element) || node === document.body || node === document.documentElement)
      return false
    return (
      node.matches(FLOATING_PANEL_SELECTOR)
      || node.matches('.v-binder-follower-container, .v-binder-follower-content, .n-dropdown-menu-wrapper, .sp-search-wrap')
      || Boolean(node.closest(FLOATING_PANEL_SELECTOR))
    )
  }

  const nodeContainsFloatingPanel = (node: Node): boolean => {
    if (!(node instanceof Element))
      return false
    return isFloatingContainerNode(node) || Boolean(node.querySelector(FLOATING_PANEL_SELECTOR))
  }

  const observer = typeof MutationObserver !== 'undefined'
    ? new MutationObserver((mutations) => {
      let relevant = false
      for (const m of mutations) {
        if (m.target === document.body && m.type === 'attributes')
          continue
        if (m.type === 'attributes') {
          if (isFloatingContainerNode(m.target)) {
            relevant = true
            break
          }
        }
        else if (m.type === 'childList') {
          if (m.target === document.body || isFloatingContainerNode(m.target)) {
            relevant = true
            break
          }
          for (let i = 0; i < m.addedNodes.length; i++) {
            if (nodeContainsFloatingPanel(m.addedNodes[i])) {
              relevant = true
              break
            }
          }
          if (relevant)
            break
          for (let i = 0; i < m.removedNodes.length; i++) {
            if (nodeContainsFloatingPanel(m.removedNodes[i])) {
              relevant = true
              break
            }
          }
          if (relevant)
            break
        }
      }
      if (relevant)
        scheduleSyncFloatingOpenState()
    })
    : null

  observer?.observe(document.body, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ['class', 'style'],
  })
  syncFloatingOpenState()

  const didAnyArmedPanelClose = () => armedPanels.some(panel => !isFloatingPanelVisible(panel))

  // 同一组件工具栏内的兄弟按钮（如顶栏 主题/语言/多链接/账号/折叠 胶囊或登录页 主题/语言 栏）支持直接点击切换
  const isSameFloatingGroupSiblingAction = (panels: HTMLElement[], target: EventTarget | null): boolean => {
    if (!(target instanceof Element))
      return false
    const targetGroupEl = target.closest('[data-sp-floating-group]')
    if (!targetGroupEl)
      return false
    const targetGroup = targetGroupEl.getAttribute('data-sp-floating-group')
    if (!targetGroup)
      return false
    if (!target.closest('button:not(:disabled), [role="button"]'))
      return false
    return panels.some(panel => panel.getAttribute('data-sp-floating-group') === targetGroup)
  }

  const clearArmed = (keepDblClickGuard = false) => {
    armedPanels = []
    armedButton = null
    armedTouch = false
    armedTouchMoved = false
    armedContextMenuConsumed = false
    suppressTailClickUntil = 0
    suppressTailContextMenuUntil = 0
    if (!keepDblClickGuard)
      suppressTailDblClickUntil = 0
  }

  const handleMouseDownCapture = (e: MouseEvent) => {
    if (isDescEditingActive())
      return

    clearArmed(true)

    // 排除浏览器原生滚动条轨道
    if (e.clientX >= document.documentElement.clientWidth || e.clientY >= document.documentElement.clientHeight)
      return

    const panels = getVisibleFloatingPanels()
    if (panels.length === 0)
      return

    const target = e.target as Node | null
    if (target && panels.some(panel => panel.contains(target)))
      return
    if (e.button === 0 && isSameFloatingGroupSiblingAction(panels, target))
      return

    armedPanels = panels
    armedButton = e.button
    armedContextMenuConsumed = false

    // 阻止 mousedown 触发底层输入框获焦或文本选中，但不中断冒泡以便各弹层自身 clickoutside 正常关闭
    const isInsideActiveSelectTrigger = target instanceof Element && Boolean(target.closest('.n-base-selection--active'))
    if (!isInsideActiveSelectTrigger)
      e.preventDefault()
  }

  const handleMouseUpBubble = (e: MouseEvent) => {
    if (isDescEditingActive())
      return
    if (armedPanels.length === 0 || armedButton === null || e.button !== armedButton)
      return

    const releasedBtn = armedButton
    armedButton = null
    const now = Date.now()
    suppressTailClickUntil = now + 350
    if (releasedBtn === 2 && !armedContextMenuConsumed)
      suppressTailContextMenuUntil = now + 350
    armedContextMenuConsumed = false
    scheduleSyncFloatingOpenState()
  }

  const handleTouchStartCapture = (e: TouchEvent) => {
    if (isDescEditingActive())
      return

    clearArmed(true)
    if (e.touches.length !== 1)
      return

    const panels = getVisibleFloatingPanels()
    if (panels.length === 0)
      return

    const target = e.target as Node | null
    if (target && panels.some(panel => panel.contains(target)))
      return
    if (isSameFloatingGroupSiblingAction(panels, target))
      return

    armedPanels = panels
    armedTouch = true
    armedTouchMoved = false
    armedTouchStartX = e.touches[0].clientX
    armedTouchStartY = e.touches[0].clientY
  }

  const handleTouchMoveCapture = (e: TouchEvent) => {
    if (!armedTouch)
      return
    if (e.touches.length !== 1) {
      armedTouchMoved = true
      return
    }
    const touch = e.touches[0]
    if (Math.hypot(touch.clientX - armedTouchStartX, touch.clientY - armedTouchStartY) > 10)
      armedTouchMoved = true
  }

  const handleTouchEndBubble = () => {
    if (!armedTouch)
      return
    const moved = armedTouchMoved
    armedTouch = false
    armedTouchMoved = false
    if (!moved && armedPanels.length > 0)
      suppressTailClickUntil = Date.now() + 600
  }

  const handleTouchCancel = () => {
    armedTouch = false
    armedTouchMoved = false
  }

  const handleClickCapture = (e: MouseEvent) => {
    if (isDescEditingActive())
      return
    if (armedPanels.length === 0)
      return
    if (armedButton === null && Date.now() >= suppressTailClickUntil) {
      clearArmed(true)
      return
    }

    const closed = didAnyArmedPanelClose()
    if (closed) {
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
      suppressTailDblClickUntil = Date.now() + 450
      clearArmed(true)
      return
    }

    // 若面板在 mouseup/touchend 后仍未关闭（例如点击了面板自身的触发按钮以切换收起），放行此次 click
    clearArmed(true)
  }

  const handleDblClickCapture = (e: MouseEvent) => {
    if (isDescEditingActive())
      return
    if (Date.now() < suppressTailDblClickUntil) {
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
      suppressTailDblClickUntil = 0
    }
  }

  const handleContextMenuCapture = (e: MouseEvent) => {
    if (isDescEditingActive())
      return

    if (armedPanels.length > 0 && armedButton === 2) {
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
      armedContextMenuConsumed = true
      return
    }

    if (Date.now() < suppressTailContextMenuUntil && (armedPanels.length === 0 || didAnyArmedPanelClose())) {
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
      suppressTailContextMenuUntil = 0
      armedPanels = []
      return
    }

    const panels = getVisibleFloatingPanels()
    if (panels.length > 0 && !(e.target instanceof Node && panels.some(panel => panel.contains(e.target as Node)))) {
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
    }
  }

  const handleWindowBlur = () => {
    clearArmed(false)
    scheduleSyncFloatingOpenState()
  }

  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'Escape')
      scheduleSyncFloatingOpenState()
  }

  window.addEventListener('mousedown', handleMouseDownCapture, true)
  window.addEventListener('mouseup', handleMouseUpBubble, false)
  window.addEventListener('touchstart', handleTouchStartCapture, { capture: true, passive: true })
  window.addEventListener('touchmove', handleTouchMoveCapture, { capture: true, passive: true })
  window.addEventListener('touchend', handleTouchEndBubble, { capture: false, passive: true })
  window.addEventListener('touchcancel', handleTouchCancel, { capture: true, passive: true })
  window.addEventListener('click', handleClickCapture, true)
  window.addEventListener('auxclick', handleClickCapture, true)
  window.addEventListener('dblclick', handleDblClickCapture, true)
  window.addEventListener('contextmenu', handleContextMenuCapture, true)
  window.addEventListener('keydown', handleKeyDown, true)
  window.addEventListener('blur', handleWindowBlur)

  return () => {
    clearArmed(false)
    observer?.disconnect()
    document.body.classList.remove('sp-floating-open')
    document.body.removeAttribute('data-sp-floating-active-group')
    window.removeEventListener('mousedown', handleMouseDownCapture, true)
    window.removeEventListener('mouseup', handleMouseUpBubble, false)
    window.removeEventListener('touchstart', handleTouchStartCapture, { capture: true })
    window.removeEventListener('touchmove', handleTouchMoveCapture, { capture: true })
    window.removeEventListener('touchend', handleTouchEndBubble, false)
    window.removeEventListener('touchcancel', handleTouchCancel, { capture: true })
    window.removeEventListener('click', handleClickCapture, true)
    window.removeEventListener('auxclick', handleClickCapture, true)
    window.removeEventListener('dblclick', handleDblClickCapture, true)
    window.removeEventListener('contextmenu', handleContextMenuCapture, true)
    window.removeEventListener('keydown', handleKeyDown, true)
    window.removeEventListener('blur', handleWindowBlur)
  }
}
