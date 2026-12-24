import { TrendCharts } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const reportGroup: ConsoleGroupDef = {
  key: 'report',
  icon: TrendCharts,
  items: [
    { path: '/report/operation', name: 'report-operation', page: '/report/operation', icon: TrendCharts, keepAlive: true, component: () => import('@/views/report/operation/Index.vue') },
  ],
}
