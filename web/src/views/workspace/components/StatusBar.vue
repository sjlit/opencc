<script setup lang="ts">
import { computed } from 'vue'

import type { AgentState, DeviceInfo } from '@/apis/types'
import StatusTag from '@/components/StatusTag.vue'
import { formatDuration, formatSecondsClock, secondsSince, secondsUntil } from '@/utils/format'
import { acdStateLabel, acdStateTone } from '@/utils/telephony'
import type { WorkbenchPhase } from '../workbenchState'

const props = defineProps<{
  /** The agent state the workspace currently relies on (realtime, else last REST response). */
  agent: AgentState | null
  /** ACD state the workspace derived; it may come from the polled device rather than `agent`. */
  acdState: string
  device: DeviceInfo | null
  phase: WorkbenchPhase
  live: boolean
  now: number
  /** An action is in flight. */
  busy: boolean
  /** Desktop notifications: granted, or still askable. */
  notify: 'granted' | 'ask' | 'unsupported'
}>()

const emit = defineEmits<{
  (event: 'login'): void
  (event: 'logout'): void
  (event: 'pause'): void
  (event: 'resume'): void
  (event: 'finish-wrap-up'): void
  (event: 'enable-notify'): void
}>()

const agentName = computed(() => {
  const agent = props.agent
  return agent?.display_name || agent?.username || '坐席'
})

const deviceNumber = computed(() => props.agent?.current_device_number || props.device?.number || '')

const registered = computed(() => Boolean(props.device?.registration?.registered))

const inCall = computed(() => props.phase === 'ringing' || props.phase === 'active')

const stateTone = computed(() => {
  if (props.phase === 'ringing') return 'ringing' as const
  if (props.phase === 'active') return 'busy' as const
  return acdStateTone(props.acdState)
})

const stateLabel = computed(() => {
  if (props.phase === 'ringing') return '来电振铃'
  if (props.phase === 'active') return '通话中'
  return acdStateLabel(props.acdState)
})

/** Human readable detail under the state: what it is and how long it lasts. */
const stateDetail = computed(() => {
  const agent = props.agent
  switch (props.phase) {
    case 'wrap_up': {
      const remaining = secondsUntil(agent?.wrap_up_until, props.now)
      return remaining > 0 ? `话后处理，剩余 ${formatSecondsClock(remaining)}` : '话后处理'
    }
    case 'paused':
      return agent?.pause_reason ? `原因：${agent.pause_reason}` : '暂停期间不分配来电'
    case 'ringing':
    case 'active':
      return agent?.assignment?.queue_name ? `队列 ${agent.assignment.queue_name}` : ''
    default: {
      const cooldown = secondsUntil(agent?.next_eligible_at, props.now)
      if (cooldown > 0) return `${formatSecondsClock(cooldown)} 后可再次接单`
      const since = secondsSince(agent?.idle_since || agent?.state_since, props.now)
      return since > 0 ? `已持续 ${formatDuration(since)}` : '等待队列分配'
    }
  }
})

const canChangeState = computed(() => !props.busy && !inCall.value)
</script>

<template>
  <div class="status-bar" :class="`status-bar--${phase}`">
    <span class="status-bar__beacon" :class="{ 'is-ringing': phase === 'ringing' }" aria-hidden="true" />
    <div class="status-bar__main">
      <div class="status-bar__title">
        <strong>{{ agentName }}</strong>
        <StatusTag :tone="stateTone" :label="stateLabel" :pulse="phase === 'ringing'" />
      </div>
      <div class="status-bar__meta">
        <template v-if="deviceNumber">
          分机 {{ deviceNumber }}
          <template v-if="phase !== 'logged_out'">
            ·
            <span :class="registered ? '' : 'is-warning'">{{ registered ? '已注册' : '未注册' }}</span>
          </template>
        </template>
        <template v-else>未绑定分机</template>
        <template v-if="stateDetail"> · {{ stateDetail }}</template>
      </div>
    </div>
    <div class="status-bar__actions">
      <el-tooltip
        :content="live ? '实时通道已连接，状态即时更新' : '实时通道未连接，每 5 秒轮询刷新'"
        placement="bottom"
      >
        <span class="status-bar__link" :class="live ? 'is-live' : 'is-polling'">
          {{ live ? '实时' : '轮询' }}
        </span>
      </el-tooltip>
      <el-button
        v-if="notify === 'ask'"
        link
        size="small"
        @click="emit('enable-notify')"
      >开启来电通知</el-button>
      <template v-if="phase === 'wrap_up'">
        <el-button type="primary" size="small" :disabled="busy" @click="emit('finish-wrap-up')">
          完成话后
        </el-button>
      </template>
      <template v-else-if="phase === 'logged_out'">
        <el-button type="primary" size="small" :disabled="busy" @click="emit('login')">登录坐席</el-button>
      </template>
      <template v-else>
        <el-button
          v-if="acdState === 'available'"
          size="small"
          :disabled="!canChangeState"
          @click="emit('pause')"
        >暂停</el-button>
        <el-button
          v-else-if="acdState === 'paused'"
          size="small"
          :disabled="busy"
          @click="emit('resume')"
        >恢复接单</el-button>
        <el-button size="small" :disabled="!canChangeState" @click="emit('logout')">登出</el-button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.status-bar {
  display: flex;
  align-items: center;
  gap: var(--oc-space-4);
  padding: var(--oc-space-3) var(--oc-space-4);
  margin-bottom: var(--oc-space-4);
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
  border-radius: var(--oc-radius-card);
}

.status-bar__beacon {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
  border-radius: 50%;
  background: var(--oc-status-offline);
}

.status-bar--idle .status-bar__beacon {
  background: var(--oc-status-available);
}

.status-bar--paused .status-bar__beacon {
  background: var(--oc-status-paused);
}

.status-bar--wrap_up .status-bar__beacon {
  background: var(--oc-status-wrapup);
}

.status-bar--active .status-bar__beacon,
.status-bar--ringing .status-bar__beacon {
  background: var(--oc-status-ringing);
}

.status-bar__beacon.is-ringing {
  animation: beacon-pulse 1s ease-in-out infinite;
}

@keyframes beacon-pulse {
  0%,
  100% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--oc-status-ringing) 55%, transparent);
  }
  70% {
    box-shadow: 0 0 0 12px transparent;
  }
}

.status-bar__main {
  min-width: 0;
  flex: 1;
}

.status-bar__title {
  display: flex;
  align-items: center;
  gap: var(--oc-space-2);
  font-size: var(--oc-fs-lg);
  color: var(--oc-text-1);
}

.status-bar__meta {
  margin-top: 2px;
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
}

.status-bar__meta .is-warning {
  color: var(--oc-warning-text);
}

.status-bar__actions {
  display: flex;
  align-items: center;
  gap: var(--oc-space-2);
  flex-shrink: 0;
}

.status-bar__actions :deep(.el-button + .el-button) {
  margin-left: 0;
}

.status-bar__link {
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--oc-fs-xs);
  cursor: default;
}

.status-bar__link.is-live {
  color: var(--oc-success-text);
  background: var(--oc-success-soft);
}

.status-bar__link.is-polling {
  color: var(--oc-warning-text);
  background: var(--oc-warning-soft);
}

@media (prefers-reduced-motion: reduce) {
  .status-bar__beacon.is-ringing {
    animation: none;
  }
}
</style>
