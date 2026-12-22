<script setup lang="ts">
defineProps<{
  withCard?: boolean
}>()
</script>

<template>
  <component :is="withCard ? 'el-card' : 'div'" :shadow="withCard ? 'never' : undefined" class="filter-bar">
    <div class="filter-bar__filters">
      <slot />
    </div>
    <div v-if="$slots.actions" class="filter-bar__actions">
      <slot name="actions" />
    </div>
  </component>
</template>

<style scoped>
.filter-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--oc-space-2) var(--oc-space-3);
  margin-bottom: var(--oc-space-4);
}
.filter-bar__filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--oc-space-2) var(--oc-space-3);
  flex: 1;
  min-width: 0;
}
.filter-bar__actions {
  display: flex;
  align-items: center;
  gap: var(--oc-space-2);
}
</style>
