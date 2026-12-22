<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { Download, Headset, Refresh, VideoPlay } from '@element-plus/icons-vue'

import { getRecording, issueRecordingTicket, type RecordingMeta } from '@/apis/recordings'
import { ApiError } from '@/apis/request'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatSize } from '@/utils/format'

const props = defineProps<{ recordingId: string }>()

const meta = ref<RecordingMeta | null>(null)
const loading = ref(false)
const errorMessage = ref('')
const audioUrl = ref('')
const loadingTicket = ref(false)
const downloading = ref(false)
const audioRef = ref<HTMLAudioElement | null>(null)

const statusLabel = computed(() => {
  switch (meta.value?.status) {
    case 'recording':
      return '录制中'
    case 'completed':
      return '可播放'
    case 'failed':
      return '录制失败'
    case 'interrupted':
      return '异常中断'
    case 'missing':
      return '文件缺失'
    case 'purged':
      return '已清理'
    default:
      return meta.value?.status || '未知'
  }
})

const statusType = computed<'success' | 'warning' | 'info' | 'danger'>(() => {
  switch (meta.value?.status) {
    case 'completed':
      return meta.value.available ? 'success' : 'warning'
    case 'recording':
      return 'info'
    case 'failed':
    case 'missing':
      return 'danger'
    case 'purged':
    case 'interrupted':
      return 'warning'
    default:
      return 'info'
  }
})

const canPlay = computed(() => {
  const current = meta.value
  if (!current) return false
  if (current.status === 'recording' || current.status === 'purged' || current.status === 'missing') {
    return false
  }
  return current.available
})

async function load(): Promise<void> {
  if (!props.recordingId) return
  loading.value = true
  errorMessage.value = ''
  audioUrl.value = ''
  try {
    meta.value = await getRecording(props.recordingId)
  } catch (error) {
    meta.value = null
    if (error instanceof ApiError && (error.status === 404 || error.status === 503)) {
      errorMessage.value = describeError(error, '录音不可用')
    } else {
      errorMessage.value = describeError(error, '加载录音信息失败')
    }
  } finally {
    loading.value = false
  }
}

async function preparePlayback(): Promise<void> {
  if (!props.recordingId || loadingTicket.value) return
  loadingTicket.value = true
  errorMessage.value = ''
  try {
    const ticket = await issueRecordingTicket(props.recordingId, false)
    audioUrl.value = ticket.stream_url
    await nextTick()
    const audio = audioRef.value
    if (audio) {
      audio.load()
      await audio.play().catch(() => {
        // Browsers may block autoplay; controls remain available.
      })
    }
  } catch (error) {
    errorMessage.value = describeError(error, '获取播放地址失败')
  } finally {
    loadingTicket.value = false
  }
}

async function download(): Promise<void> {
  if (!props.recordingId || downloading.value) return
  downloading.value = true
  errorMessage.value = ''
  try {
    const ticket = await issueRecordingTicket(props.recordingId, true)
    const link = document.createElement('a')
    link.href = ticket.stream_url
    link.rel = 'noopener'
    link.click()
  } catch (error) {
    errorMessage.value = describeError(error, '下载录音失败')
  } finally {
    downloading.value = false
  }
}

watch(
  () => props.recordingId,
  () => {
    void load()
  },
)

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="recording-player" v-loading="loading">
    <div class="recording-row">
      <el-icon><Headset /></el-icon>
      <span class="mono">{{ recordingId }}</span>
      <el-tag v-if="meta" size="small" :type="statusType">{{ statusLabel }}</el-tag>
      <span v-if="meta && meta.size_bytes > 0" class="muted">{{ formatSize(meta.size_bytes) }}</span>
    </div>
    <div v-if="meta && meta.error" class="recording-error">{{ meta.error }}</div>
    <div v-if="errorMessage" class="recording-error">
      {{ errorMessage }}
      <el-button size="small" link type="primary" @click="load">重试</el-button>
    </div>
    <div v-if="canPlay" class="recording-actions">
      <el-button
        v-if="!audioUrl"
        size="small"
        type="primary"
        :icon="VideoPlay"
        :loading="loadingTicket"
        @click="preparePlayback"
      >
        加载播放
      </el-button>
      <el-button
        size="small"
        :icon="Download"
        :loading="downloading"
        @click="download"
      >
        下载
      </el-button>
      <el-button v-if="!meta" size="small" :icon="Refresh" @click="load">重试</el-button>
    </div>
    <div v-if="meta && !canPlay && meta.status !== 'recording'" class="muted recording-hint">
      <span v-if="meta.status === 'purged'">录音已按保留策略清理，详情仍保留元数据。</span>
      <span v-else-if="meta.status === 'missing'">录音文件不存在或已被外部移除。</span>
      <span v-else-if="meta.status === 'interrupted'">服务重启导致录制中断，文件可能不完整。</span>
      <span v-else>当前不可播放。</span>
    </div>
    <audio
      v-if="audioUrl"
      ref="audioRef"
      class="recording-audio"
      :src="audioUrl"
      controls
      preload="metadata"
    />
    <div v-if="meta?.started_at" class="muted recording-time">
      开始 {{ formatDateTime(meta.started_at) }}
      <template v-if="meta.stopped_at"> · 结束 {{ formatDateTime(meta.stopped_at) }}</template>
    </div>
  </div>
</template>

<style scoped>
.recording-player {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 220px;
}

.recording-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.recording-actions {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.recording-audio {
  width: 100%;
  max-width: 360px;
  height: 32px;
}

.recording-error {
  color: var(--oc-danger);
  font-size: 12px;
}

.recording-hint,
.recording-time,
.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  word-break: break-all;
}
</style>
