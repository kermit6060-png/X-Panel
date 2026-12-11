<script setup lang="ts">
import type { ResolvedLang } from '@/shared/types'
import { translate } from '@/shared/i18n'

const props = defineProps<{
  lang: ResolvedLang
  versionLabel: string
}>()

const emit = defineEmits<{
  (e: 'reload'): void
}>()

const t = (key: Parameters<typeof translate>[1], params?: Record<string, string | number>) =>
  translate(props.lang, key, params)
</script>

<template>
  <div v-if="versionLabel" class="disk-reload-banner" role="status">
    <div class="disk-reload-left">
      <svg class="disk-reload-svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M21 12a9 9 0 1 1-2.64-6.36" />
        <polyline points="21 3 21 9 15 9" />
      </svg>
      <span class="disk-reload-text">{{ t('pendingReloadBanner', { version: versionLabel }) }}</span>
    </div>
    <button
      type="button"
      class="disk-reload-btn"
      :title="t('reloadNowTip')"
      @click="emit('reload')"
    >
      {{ t('reloadNowBtn') }}
    </button>
  </div>
</template>

<style scoped>
.disk-reload-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--sp-border);
  background-color: var(--sp-accent-tint);
  flex-shrink: 0;
}

.disk-reload-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.disk-reload-svg {
  width: 13.5px;
  height: 13.5px;
  color: var(--sp-accent);
  flex-shrink: 0;
}

.disk-reload-text {
  font-size: 12px;
  font-weight: 500;
  color: var(--sp-ink);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.disk-reload-btn {
  height: 24px;
  padding: 0 10px;
  border-radius: var(--sp-ui-radius-xs);
  border: 1px solid var(--sp-btn-primary-border);
  background-color: var(--sp-btn-primary-bg);
  color: var(--sp-btn-primary-text);
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  white-space: nowrap;
  flex-shrink: 0;
  box-shadow: var(--sp-btn-primary-shadow);
  transition:
    background-color var(--sp-dur-fast) var(--sp-ease),
    border-color var(--sp-dur-fast) var(--sp-ease),
    transform var(--sp-dur-fast) var(--sp-ease);
}

.disk-reload-btn:hover {
  background-color: var(--sp-btn-primary-hover);
  border-color: var(--sp-btn-primary-border-hover);
  color: #FFFFFF;
}

.disk-reload-btn:active {
  background-color: var(--sp-btn-primary-pressed);
  transform: scale(0.97);
}
</style>
