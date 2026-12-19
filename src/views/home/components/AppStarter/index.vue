<script setup lang="ts">
import { useDialog, useMessage } from 'naive-ui'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useAuthStore } from '@/store'
import { AppLoader, RoundCardModal, SvgIcon } from '@/components/common'
import { logoutAccountSession } from '@/utils/cmn'
import { t } from '@/locales'

interface AppItem {
  name: string
  componentName: string
  icon: string
  adminOnly?: boolean
}

const props = defineProps<{
  visible: boolean
}>()

const emit = defineEmits<{
  (e: 'update:visible', visible: boolean): void
}>()

const authStore = useAuthStore()
const ms = useMessage()
const dialog = useDialog()
const activeComponent = ref('ThemeLanguage')
const mobileMenuOpen = ref(false)
const isCompact = ref(false)
const loggingOut = ref(false)

// v3.5 #22：AI 设置只有管理员能看到这个入口（在下面 adminApps 里）；后端同样只允许管理员读写
const regularApps = computed<AppItem[]>(() => [
  {
    name: t('apps.themeLanguage.appName'),
    componentName: 'ThemeLanguage',
    icon: 'lucide:palette',
  },
  {
    name: t('apps.baseSettings.appName'),
    componentName: 'Style',
    icon: 'lucide:sliders-horizontal',
  },
  {
    name: t('apps.apiKeys.appName'),
    componentName: 'ApiKeys',
    icon: 'lucide:key-square',
  },
  {
    name: t('apps.itemGroupManage.appName'),
    componentName: 'ItemGroupManage',
    icon: 'lucide:folders',
  },
  {
    name: t('apps.uploadsFileManager.appName'),
    componentName: 'UploadFileManager',
    icon: 'lucide:folder-up',
  },
  {
    name: t('apps.linkSlotManage.appName'),
    componentName: 'LinkSlotManage',
    icon: 'lucide:network',
  },
  {
    name: t('apps.browserExtension.appName'),
    componentName: 'BrowserExtension',
    icon: 'lucide:puzzle',
  },
  {
    name: t('apps.exportImport.appName'),
    componentName: 'ImportExport',
    icon: 'lucide:arrow-left-right',
  },
  // v3.5 #35：回收站（最近 30 天删除的站，可恢复）
  {
    name: '回收站',
    componentName: 'Trash',
    icon: 'lucide:trash-2',
  },
  {
    name: t('apps.userInfo.appName'),
    componentName: 'UserInfo',
    icon: 'lucide:user-pen',
  },
  {
    name: t('apps.about.appName'),
    componentName: 'About',
    icon: 'lucide:info',
  },
])

const adminApps = computed<AppItem[]>(() => {
  if (authStore.userInfo?.role !== 1)
    return []
  return [
    {
      // AI 设置是面板级全局配置（含 API Key），只有管理员能看能改
      name: t('apps.aiSettings.appName'),
      componentName: 'AISettings',
      icon: 'lucide:key-round',
      adminOnly: true,
    },
    {
      name: t('adminSettingUsers.appName'),
      componentName: 'Users',
      icon: 'lucide:users',
      adminOnly: true,
    },
  ]
})

const allApps = computed<AppItem[]>(() => [
  ...regularApps.value,
  ...adminApps.value,
])

const isAdminRole = computed(() => authStore.userInfo?.role === 1)

const currentUserRoleText = computed(() =>
  isAdminRole.value ? t('common.role.admin') : t('common.role.regularUser'),
)

const currentAppTitle = computed(() => {
  const found = allApps.value.find(a => a.componentName === activeComponent.value)
  return found?.name || t('appLauncher.title')
})

const show = computed({
  get: () => props.visible,
  set: (visible: boolean) => {
    emit('update:visible', visible)
  },
})

function handleSelectApp(item: AppItem) {
  activeComponent.value = item.componentName
  if (isCompact.value)
    mobileMenuOpen.value = false
}

async function logoutApi() {
  if (loggingOut.value)
    return
  loggingOut.value = true
  try {
    const key = authStore.currentAccount?.key || ''
    const res = await logoutAccountSession(key)
    if (!res.reloaded && (res.wasActive || res.removed)) {
      if (res.nextAction === 'switched' && res.nextAccountName)
        ms.success(t('panelHome.switchedAccountToast', { name: res.nextAccountName }))
      else
        ms.success(t('settingUserInfo.logoutSuccess'))
    }
  }
  finally {
    loggingOut.value = false
  }
}

function handleLogout() {
  if (loggingOut.value)
    return
  dialog.warning({
    title: t('common.warning'),
    content: t('settingUserInfo.confirmLogoutText'),
    positiveText: t('common.confirm'),
    negativeText: t('common.cancel'),
    transformOrigin: 'center',
    onPositiveClick: () => {
      logoutApi()
    },
  })
}

function handleResize() {
  isCompact.value = window.innerWidth < 720
  if (!isCompact.value)
    mobileMenuOpen.value = false
}

onMounted(() => {
  handleResize()
  window.addEventListener('resize', handleResize, { passive: true })
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
})
</script>

<template>
  <RoundCardModal
    v-model:show="show"
    :mask-closable="false"
    style="max-width: 960px; width: 94vw;"
    size="small"
    content-style="padding: 0;"
  >
    <template #header>
      <div class="sp-starter-header" data-sp-no-tooltip="true">
        <button
          v-if="isCompact"
          type="button"
          class="sp-starter-menu-toggle"
          :aria-expanded="mobileMenuOpen"
          :aria-label="$t('appLauncher.title')"
          @click="mobileMenuOpen = !mobileMenuOpen"
        >
          <SvgIcon icon="lucide:menu" class="text-[17px]" />
        </button>
        <div class="sp-starter-title-group">
          <span class="sp-starter-title">{{ $t('appLauncher.title') }}</span>
          <span class="sp-starter-sep">/</span>
          <span class="sp-starter-current">{{ currentAppTitle }}</span>
        </div>
      </div>
    </template>

    <div class="sp-starter-shell" :class="{ 'is-compact': isCompact }" data-sp-no-tooltip="true">
      <!-- 左侧导航栏 -->
      <aside v-show="!isCompact || mobileMenuOpen" class="sp-starter-rail">
        <nav class="sp-starter-nav" :aria-label="$t('appLauncher.title')">
          <button
            v-for="item in regularApps"
            :key="item.componentName"
            type="button"
            class="sp-nav-item"
            :class="{ 'is-active': activeComponent === item.componentName }"
            :aria-current="activeComponent === item.componentName ? 'page' : undefined"
            @click="handleSelectApp(item)"
          >
            <SvgIcon :icon="item.icon" class="sp-nav-icon" />
            <span class="sp-nav-label">{{ item.name }}</span>
          </button>

          <template v-if="adminApps.length > 0">
            <div class="sp-nav-divider" role="separator" />
            <button
              v-for="item in adminApps"
              :key="item.componentName"
              type="button"
              class="sp-nav-item"
              :class="{ 'is-active': activeComponent === item.componentName }"
              :aria-current="activeComponent === item.componentName ? 'page' : undefined"
              @click="handleSelectApp(item)"
            >
              <SvgIcon :icon="item.icon" class="sp-nav-icon" />
              <span class="sp-nav-label">{{ item.name }}</span>
            </button>
          </template>
        </nav>

        <div class="sp-starter-user">
          <div class="sp-user-identity">
            <span class="sp-user-name">{{ authStore.userInfo?.name || authStore.userInfo?.username }}</span>
            <span class="sp-user-role" :class="{ 'is-admin': isAdminRole }">{{ currentUserRoleText }}</span>
          </div>
          <button
            type="button"
            class="sp-user-logout-btn"
            :disabled="loggingOut"
            :aria-label="$t('settingUserInfo.logout')"
            @click="handleLogout"
          >
            <span>{{ $t('settingUserInfo.logoutShort') }}</span>
            <svg
              class="sp-user-logout-arrow"
              viewBox="0 0 12 12"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M4.25 2.5L7.75 6L4.25 9.5" />
            </svg>
          </button>
        </div>
      </aside>

      <!-- 右侧内容区 -->
      <section v-show="!isCompact || !mobileMenuOpen" class="sp-starter-body show-native-scrollbar">
        <AppLoader :component-name="activeComponent" class="sp-starter-loader" />
      </section>
    </div>
  </RoundCardModal>
</template>

<style scoped>
.sp-starter-header {
  display: flex;
  align-items: center;
  gap: 10px;
}

.sp-starter-menu-toggle {
  width: 30px;
  height: 30px;
  border-radius: var(--sp-ui-radius-xs);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-subtle);
  color: var(--sp-ink);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: border-color var(--sp-dur-fast) var(--sp-ease),
              color var(--sp-dur-fast) var(--sp-ease);
}

.sp-starter-menu-toggle:hover {
  border-color: var(--sp-hover-border);
  color: var(--sp-accent);
}

.sp-starter-title-group {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
}

.sp-starter-title {
  font-weight: 600;
  color: var(--sp-ink);
}

.sp-starter-sep {
  color: var(--sp-ink-muted);
}

.sp-starter-current {
  color: var(--sp-ink-secondary);
  font-weight: 500;
}

.sp-starter-shell {
  display: flex;
  height: min(84vh, 680px);
  height: min(84dvh, 680px);
  min-height: 460px;
  border-top: 1px solid var(--sp-border);
  overflow: hidden;
  border-bottom-left-radius: var(--sp-ui-radius-lg);
  border-bottom-right-radius: var(--sp-ui-radius-lg);
}

.sp-starter-shell.is-compact {
  flex-direction: column;
  height: min(84vh, 680px);
  height: min(84dvh, 680px);
}

.sp-starter-rail {
  width: 216px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  padding: 16px 12px;
  background-color: rgba(15, 23, 42, 0.045);
  border-right: 1px solid var(--sp-border);
  box-sizing: border-box;
}

:global(.dark) .sp-starter-rail {
  background-color: rgba(10, 13, 18, 0.22);
}

.sp-starter-shell.is-compact .sp-starter-rail {
  width: 100%;
  height: 100%;
  border-right: none;
}

.sp-starter-nav {
  display: flex;
  flex-direction: column;
  gap: 4px;
  overflow-y: auto;
  scrollbar-gutter: stable;
}

@supports selector(::-webkit-scrollbar) {
  @media (hover: hover), (any-pointer: fine) {
    .sp-starter-nav {
      margin-right: calc(var(--sp-scrollbar-width, 10px) * -1);
    }
  }
}

.sp-nav-item {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 11px;
  border: 1px solid transparent;
  border-radius: var(--sp-ui-radius-sm);
  background: transparent;
  color: var(--sp-ink-secondary);
  font-size: 13px;
  font-weight: 500;
  text-align: left;
  cursor: pointer;
  transition: background-color var(--sp-dur-fast) var(--sp-ease),
              border-color var(--sp-dur-fast) var(--sp-ease),
              color var(--sp-dur-fast) var(--sp-ease);
}

.sp-nav-item:hover {
  background-color: var(--sp-surface);
  border-color: var(--sp-hover-border);
  color: var(--sp-ink);
}

.sp-nav-item.is-active {
  background-color: var(--sp-surface);
  border-color: var(--sp-border);
  color: var(--sp-accent);
}

.sp-nav-item.is-active:hover {
  border-color: var(--sp-hover-border);
  color: var(--sp-accent);
}

.sp-nav-icon {
  font-size: 17px;
  flex-shrink: 0;
}

.sp-nav-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-nav-divider {
  height: 0;
  margin: 6px 12px;
  border: 0;
  border-top: 1px solid var(--sp-border);
  background: transparent;
  flex-shrink: 0;
}

@media (-webkit-min-device-pixel-ratio: 2), (min-resolution: 2dppx) {
  .sp-nav-divider {
    transform: scaleY(0.5);
    transform-origin: top center;
  }
}

.sp-starter-user {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 4px 2px 6px;
  margin-top: 10px;
  border-top: 1px solid var(--sp-border);
}

.sp-user-identity {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.sp-user-name {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--sp-ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-user-role {
  display: inline-flex;
  align-items: center;
  height: 19px;
  padding: 0 7px;
  border-radius: var(--sp-ui-radius-pill);
  background-color: var(--sp-subtle);
  color: var(--sp-ink-secondary);
  font-size: 11px;
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
}

.sp-user-role.is-admin {
  background-color: var(--sp-accent-tint);
  color: var(--sp-accent);
}

.sp-user-logout-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
  min-height: 30px;
  padding: 0 10px 0 11px;
  border: 1px solid transparent;
  border-radius: var(--sp-ui-radius-xs);
  background: transparent;
  color: var(--sp-ink-secondary);
  font-size: 12.5px;
  font-weight: 500;
  line-height: 1.2;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--sp-dur-fast) var(--sp-ease),
              border-color var(--sp-dur-fast) var(--sp-ease),
              color var(--sp-dur-fast) var(--sp-ease);
}

.sp-user-logout-btn:hover:not(:disabled) {
  background-color: var(--sp-surface);
  border-color: var(--sp-hover-border);
  color: var(--sp-accent);
}

.sp-user-logout-btn:disabled {
  opacity: 0.5;
  cursor: wait;
}

.sp-user-logout-arrow {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
  opacity: 0.72;
  transition: transform var(--sp-dur-fast) var(--sp-ease), opacity var(--sp-dur-fast) var(--sp-ease);
}

.sp-user-logout-btn:hover:not(:disabled) .sp-user-logout-arrow {
  transform: translateX(1.5px);
  opacity: 1;
}

.sp-starter-body {
  flex: 1;
  min-width: 0;
  height: 100%;
  overflow-y: auto;
  scrollbar-gutter: stable;
  padding: 16px 16px 0;
  background-color: transparent;
  box-sizing: border-box;
}

.sp-starter-loader {
  min-height: 100%;
  padding-bottom: 16px;
  box-sizing: border-box;
}

@media (max-width: 640px) {
  .sp-starter-body {
    padding: 16px 16px 0;
  }

  .sp-starter-loader {
    padding-bottom: 16px;
  }
}
</style>
