import { Headset } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const agentGroup: ConsoleGroupDef = {
  key: 'agent',
  icon: Headset,
  items: [
    { path: '/workspace', name: 'workspace', page: '/workspace', icon: Headset, keepAlive: true, component: () => import('@/views/workspace/Index.vue') },
  ],
}
