import { DataBoard, Grid, Headset, PhoneFilled, Timer } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const monitorGroup: ConsoleGroupDef = {
  key: 'monitor',
  icon: Grid,
  items: [
    { path: '/monitor/realtime', name: 'monitor-realtime', page: '/monitor/realtime', icon: Grid, keepAlive: true, component: () => import('@/views/monitor/realtime/Index.vue') },
    { path: '/monitor/agent', name: 'monitor-agent', page: '/monitor/agent', icon: Headset, keepAlive: true, component: () => import('@/views/monitor/agent/Index.vue') },
    { path: '/monitor/queue', name: 'monitor-queue', page: '/monitor/queue', icon: Timer, keepAlive: true, component: () => import('@/views/monitor/queue/Index.vue') },
    { path: '/monitor/call', name: 'monitor-call', page: '/monitor/call', icon: PhoneFilled, keepAlive: true, component: () => import('@/views/monitor/call/Index.vue') },
    { path: '/monitor/call/:node/:callId', name: 'monitor-call-detail', page: '/monitor/call', title: '实时通话详情', menu: '/monitor/call', component: () => import('@/views/monitor/call/detail/Index.vue') },
    { path: '/monitor/wallboard', name: 'monitor-wallboard', page: '/monitor/wallboard', icon: DataBoard, fullscreen: true, component: () => import('@/views/monitor/wallboard/Index.vue') },
  ],
}
