<script setup lang="ts">
defineProps<{
  title: string
  description?: string
}>()
</script>

<template>
  <div class="page-header">
    <div class="page-header__main">
      <h2 class="page-header__title">{{ title }}</h2>
      <p v-if="description || $slots.description" class="page-header__description">
        <slot name="description">{{ description }}</slot>
      </p>
    </div>
    <div v-if="$slots.actions" class="page-header__actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<style scoped>
.page-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--oc-space-3);
  margin-bottom: var(--oc-space-4);
}
.page-header__title {
  margin: 0;
  font-size: var(--oc-fs-xl);
  font-weight: 600;
  color: var(--oc-text-1);
  line-height: 1.3;
}
.page-header__description {
  margin: 4px 0 0;
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
}
.page-header__actions {
  display: flex;
  align-items: center;
  gap: var(--oc-space-2);
  flex-shrink: 0;
}
</style>
