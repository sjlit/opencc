<script setup lang="ts">
import { computed } from 'vue'

import StatusTag from '@/components/StatusTag.vue'
import { formatDuration } from '@/utils/format'
import type { StatusTone } from '@/utils/status'

export type AgentTileState = 'available' | 'busy' | 'ringing' | 'paused' | 'wrap_up' | 'logged_out' | 'other'

export interface AgentTileData {
  name: string
  device?: string
  registered?: boolean
  state: AgentTileState
  stateLabel: string
  /** 当前状态已持续秒数。 */
  elapsedSeconds: number
  /** 通话中展示的通话时长（秒），缺省回退 elapsedSeconds。 */
  callElapsedSeconds?: number
  queueName?: string
  caller?: string
  pauseReason?: string
  /** 话后处理剩余秒数。 */
  wrapRemainingSeconds?: number
}

const props = defineProps<{
  agent: AgentTileData
  flash?: boolean
}>()

const TONES: Record<AgentTileState, StatusTone> = {
  available: 'available',
  busy: 'busy',
  ringing: 'ringing',
  paused: 'paused',
  wrap_up: 'wrapup',
  logged_out: 'offline',
  other: 'info',
}

const pulse = computed(() => props.agent.state === 'busy' || props.agent.state === 'ringing')
const callDuration = computed(() => props.agent.callElapsedSeconds ?? props.agent.elapsedSeconds)
</script>

<template>
  <div
    class="tile"
    :class="[`tile--${agent.state}`, { 'tile--flash': flash, 'tile--offline': agent.state === 'logged_out' }]"
  >
    <div class="tile__head">
      <span class="tile__avatar" aria-hidden="true">{{ agent.name.slice(0, 1) }}</span>
      <div class="tile__identity">
        <div class="tile__name">{{ agent.name }}</div>
        <div class="tile__device muted">
          <template v-if="agent.device">分机 {{ agent.device }}</template>
          <template v-if="agent.registered !== undefined">
            · {{ agent.registered ? '已注册' : '未注册' }}
          </template>
        </div>
      </div>
      <StatusTag :tone="TONES[agent.state]" :label="agent.stateLabel" :pulse="pulse" />
    </div>
    <div class="tile__meta">
      <template v-if="agent.state === 'busy' || agent.state === 'ringing'">
        <span class="num tile__duration">{{ formatDuration(callDuration) }}</span>
        <span class="muted">
          <template v-if="agent.queueName">{{ agent.queueName }}</template>
          <template v-if="agent.queueName && agent.caller"> · </template>
          <template v-if="agent.caller">{{ agent.caller }}</template>
        </span>
      </template>
      <template v-else-if="agent.state === 'paused'">
        <span>{{ agent.pauseReason || '暂停中' }}</span>
        <span class="muted num">已暂停 {{ formatDuration(agent.elapsedSeconds) }}</span>
      </template>
      <template v-else-if="agent.state === 'wrap_up'">
        <span class="muted">
          话后剩余约 <span class="num">{{ formatDuration(Math.max(0, agent.wrapRemainingSeconds ?? 0)) }}</span>
        </span>
      </template>
      <template v-else-if="agent.state === 'available'">
        <span class="muted">空闲 <span class="num">{{ formatDuration(agent.elapsedSeconds) }}</span></span>
      </template>
      <span v-else-if="agent.state === 'logged_out'" class="muted">未登录</span>
      <span v-else class="muted num">已持续 {{ formatDuration(agent.elapsedSeconds) }}</span>
    </div>
  </div>
</template>

<style scoped>
.tile {
  padding: 12px;
  border-radius: var(--oc-radius-card);
  border: 1px solid var(--oc-border);
  border-top: 3px solid var(--oc-text-3);
  background: var(--oc-surface-2);
  transition: background-color 0.3s ease;
}
.tile--available { border-top-color: var(--oc-success); }
.tile--busy { border-top-color: var(--oc-primary); }
.tile--ringing { border-top-color: var(--oc-warning); }
.tile--paused { border-top-color: var(--oc-warning); }
.tile--wrap_up { border-top-color: var(--oc-status-wrapup); }
.tile--offline { opacity: 0.55; }
.tile--flash {
  animation: tile-flash 1.2s ease-out;
}
@keyframes tile-flash {
  0% { background: var(--oc-primary-soft); }
  100% { background: var(--oc-surface-2); }
}
@media (prefers-reduced-motion: reduce) {
  .tile--flash { animation: none; }
}
.tile__head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.tile__avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  flex-shrink: 0;
  border-radius: 50%;
  font-weight: 600;
  color: var(--oc-primary-text);
  background: var(--oc-primary-soft);
}
.tile__identity {
  flex: 1;
  min-width: 0;
}
.tile__name {
  font-weight: 600;
  color: var(--oc-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tile__device {
  font-size: var(--oc-fs-xs);
}
.tile__meta {
  display: flex;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 10px;
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-2);
}
.tile__duration {
  font-size: var(--oc-fs-lg);
  font-weight: 650;
  color: var(--oc-text-1);
}
.muted {
  color: var(--oc-text-3);
}
</style>
