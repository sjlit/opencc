<script setup lang="ts">
defineProps<{
  message: string
  loading?: boolean
}>()

const emit = defineEmits<{
  retry: []
}>()
</script>

<template>
  <el-alert :title="message" type="warning" show-icon :closable="false" class="policy-error">
    <el-button link type="primary" :loading="loading" @click="emit('retry')">重试</el-button>
  </el-alert>
</template>

<style scoped>
.policy-error {
  margin-bottom: 16px;
}
</style>
