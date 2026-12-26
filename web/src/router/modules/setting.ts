import { Cellphone, CollectionTag, Connection, Tickets, Tools } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const settingGroup: ConsoleGroupDef = {
  key: 'setting',
  icon: Tools,
  items: [
    { path: '/setting/device', name: 'setting-device', page: '/setting/device', icon: Cellphone, keepAlive: true, component: () => import('@/views/setting/device/Index.vue') },
    { path: '/setting/queue', name: 'setting-queue', page: '/setting/queue', icon: Tickets, keepAlive: true, component: () => import('@/views/setting/queue/Index.vue') },
    { path: '/setting/disposition', name: 'setting-disposition', page: '/setting/disposition', icon: CollectionTag, keepAlive: true, component: () => import('@/views/setting/disposition/Index.vue') },
    { path: '/setting/trunk', name: 'setting-trunk', page: '/setting/trunk', icon: Connection, keepAlive: true, component: () => import('@/views/setting/trunk/Index.vue') },
  ],
}
