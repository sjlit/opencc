import { Odometer, Setting, Stamp } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const systemGroup: ConsoleGroupDef = {
  key: 'system',
  icon: Setting,
  items: [
    { path: '/system/status', name: 'system-status', page: '/system/status', icon: Odometer, keepAlive: true, component: () => import('@/views/system/status/Index.vue') },
    { path: '/system/audit-log', name: 'system-audit-log', page: '/system/audit-log', icon: Stamp, keepAlive: true, component: () => import('@/views/system/audit-log/Index.vue') },
  ],
}
