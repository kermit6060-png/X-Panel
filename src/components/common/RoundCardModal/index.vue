<script setup lang="ts">
import { computed } from 'vue'
import { NModal } from 'naive-ui'

const props = withDefaults(defineProps<{
  title?: string
  show: boolean
  size?: 'medium' | 'small' | 'large' | 'huge' | undefined
  maskClosable?: boolean
}>(), {
  maskClosable: true,
})

const emit = defineEmits<{
  (e: 'update:show', show: boolean): void
}>()

const showModal = computed({
  get: () => props.show,
  set: (show: boolean) => {
    emit('update:show', show)
  },
})
</script>

<template>
  <NModal
    v-model:show="showModal"
    preset="card"
    transform-origin="center"
    :size="size"
    :mask-closable="maskClosable"
    class="sp-modal-card"
    :title="title"
  >
    <template #cover>
      <slot name="cover" />
    </template>
    <template #header>
      <slot name="header" />
    </template>
    <template #header-extra>
      <slot name="header-extra" />
    </template>
    <template #footer>
      <slot name="footer" />
    </template>
    <template #action>
      <slot name="action" />
    </template>
    <slot />
  </NModal>
</template>
