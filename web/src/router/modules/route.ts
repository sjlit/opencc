import { Calendar, Collection, Guide, Operation, Promotion, Share } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const routeGroup: ConsoleGroupDef = {
  key: 'route',
  icon: Share,
  items: [
    { path: '/route/inbound', name: 'route-inbound', page: '/route/inbound', icon: Guide, keepAlive: true, component: () => import('@/views/route/inbound/Index.vue') },
    { path: '/route/outbound', name: 'route-outbound', page: '/route/outbound', icon: Promotion, keepAlive: true, component: () => import('@/views/route/outbound/Index.vue') },
    { path: '/route/flow', name: 'route-flow', page: '/route/flow', icon: Operation, keepAlive: true, component: () => import('@/views/route/flow/Index.vue') },
    { path: '/route/flow/:flowId', name: 'route-flow-edit', page: '/route/flow', title: '流程编辑', menu: '/route/flow', component: () => import('@/views/route/flow/editor/Index.vue') },
    { path: '/route/calendar', name: 'route-calendar', page: '/route/calendar', icon: Calendar, keepAlive: true, component: () => import('@/views/route/calendar/Index.vue') },
    { path: '/route/caller-list', name: 'route-caller-list', page: '/route/caller-list', icon: Collection, keepAlive: true, component: () => import('@/views/route/caller-list/Index.vue') },
  ],
}
