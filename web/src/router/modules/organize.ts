import { OfficeBuilding, User, UserFilled } from '@element-plus/icons-vue'

import type { ConsoleGroupDef } from './types'

export const organizeGroup: ConsoleGroupDef = {
  key: 'organize',
  icon: User,
  items: [
    { path: '/organize/user', name: 'organize-user', page: '/organize/user', icon: UserFilled, keepAlive: true, component: () => import('@/views/organize/user/Index.vue') },
    { path: '/organize/department', name: 'organize-department', page: '/organize/department', icon: OfficeBuilding, keepAlive: true, component: () => import('@/views/organize/department/Index.vue') },
    { path: '/organize/role', name: 'organize-role', page: '/organize/role', icon: User, keepAlive: true, component: () => import('@/views/organize/role/Index.vue') },
  ],
}
