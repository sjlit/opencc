import { Clock, DataLine, Document, List } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const recordGroup: ConsoleGroupDef = {
  key: 'record',
  icon: Clock,
  items: [
    { path: '/record/cdr', name: 'record-cdr', page: '/record/cdr', icon: Document, keepAlive: true, component: () => import('@/views/record/cdr/Index.vue') },
    { path: '/record/cdr/:node/:callId', name: 'record-cdr-detail', page: '/record/cdr', title: '通话记录详情', menu: '/record/cdr', component: () => import('@/views/record/cdr/detail/Index.vue') },
    { path: '/record/queue-attempt', name: 'record-queue-attempt', page: '/record/queue-attempt', icon: List, keepAlive: true, component: () => import('@/views/record/queue-attempt/Index.vue') },
    { path: '/record/flow-run', name: 'record-flow-run', page: '/record/flow-run', icon: DataLine, keepAlive: true, component: () => import('@/views/record/flow-run/Index.vue') },
    { path: '/record/flow-run/:runId', name: 'record-flow-run-detail', page: '/record/flow-run', title: '流程记录详情', menu: '/record/flow-run', component: () => import('@/views/record/flow-run/detail/Index.vue') },
  ],
}
