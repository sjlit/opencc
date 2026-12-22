import type { Component } from 'vue'
import {
  Connection,
  DataAnalysis,
  DataBoard,
  DataLine,
  Document,
  Files,
  Guide,
  Headset,
  List,
  Microphone,
  Monitor,
  Odometer,
  Operation,
  Phone,
  Setting,
  Share,
  Tickets,
  Tools,
  User,
} from '@element-plus/icons-vue'

export type MenuRole = 'admin' | 'supervisor' | 'agent'

export interface MenuItemDef {
  path: string
  title: string
  icon: Component
  roles?: readonly MenuRole[]
}

export interface MenuGroupDef {
  key: string
  title: string
  icon: Component
  items: readonly MenuItemDef[]
}

export interface VisibleMenuGroup extends MenuGroupDef {
  items: MenuItemDef[]
}

export type MenuEntry =
  | { kind: 'item'; item: MenuItemDef }
  | { kind: 'group'; group: VisibleMenuGroup }

const OPERATE_ROLES: readonly MenuRole[] = ['admin', 'supervisor']
const ADMIN_ROLES: readonly MenuRole[] = ['admin']

export const MENU_GROUPS: readonly MenuGroupDef[] = [
  {
    key: 'operations',
    title: '运营监控',
    icon: Monitor,
    items: [
      { path: '/realtime', title: '实时总览', icon: Monitor, roles: OPERATE_ROLES },
      { path: '/agents', title: '坐席监控', icon: Headset, roles: OPERATE_ROLES },
      { path: '/queues', title: '排队电话', icon: Tickets, roles: OPERATE_ROLES },
      { path: '/calls', title: '通话', icon: Phone, roles: OPERATE_ROLES },
      { path: '/monitors', title: '监听会话', icon: Microphone, roles: OPERATE_ROLES },
      { path: '/wallboard', title: '值班大屏', icon: DataBoard, roles: OPERATE_ROLES },
    ],
  },
  {
    key: 'records',
    title: '记录与报表',
    icon: DataAnalysis,
    items: [
      { path: '/reports', title: '运营报表', icon: DataAnalysis, roles: OPERATE_ROLES },
      { path: '/cdr', title: '通话记录', icon: Document, roles: OPERATE_ROLES },
      { path: '/cdr/queue-attempts', title: '排队记录', icon: List, roles: OPERATE_ROLES },
      { path: '/flow-runs', title: '流程运行', icon: DataLine, roles: OPERATE_ROLES },
    ],
  },
  {
    key: 'resources',
    title: '资源配置',
    icon: Tools,
    items: [
      { path: '/config/users', title: '用户管理', icon: User, roles: ADMIN_ROLES },
      { path: '/config/devices', title: '设备管理', icon: Monitor, roles: ADMIN_ROLES },
      { path: '/config/queues', title: '队列管理', icon: Tickets, roles: ADMIN_ROLES },
      { path: '/config/trunks', title: 'Trunk 管理', icon: Connection, roles: ADMIN_ROLES },
    ],
  },
  {
    key: 'routing',
    title: '路由与流程',
    icon: Guide,
    items: [
      { path: '/config/inbound-routes', title: '呼入路由', icon: Guide, roles: ADMIN_ROLES },
      { path: '/config/outbound-routes', title: '呼出路由', icon: Share, roles: ADMIN_ROLES },
      { path: '/config/flows', title: '流程管理', icon: Operation, roles: ADMIN_ROLES },
    ],
  },
  {
    key: 'system',
    title: '系统管理',
    icon: Setting,
    items: [
      { path: '/dashboard', title: '系统状态', icon: Odometer },
      { path: '/audit-logs', title: '审计日志', icon: Files, roles: ADMIN_ROLES },
    ],
  },
]

function canSeeItem(item: MenuItemDef, role: string | undefined): boolean {
  if (!item.roles) return true
  return role !== undefined && item.roles.includes(role as MenuRole)
}

export function visibleMenuGroups(role: string | undefined): VisibleMenuGroup[] {
  return MENU_GROUPS.map((group) => ({
    ...group,
    items: group.items.filter((item) => canSeeItem(item, role)),
  })).filter((group) => group.items.length > 0)
}

export function menuEntries(groups: readonly VisibleMenuGroup[]): MenuEntry[] {
  return groups.map((group) => {
    if (group.items.length === 1) {
      return { kind: 'item', item: group.items[0] }
    }
    return { kind: 'group', group }
  })
}

export function activeMenuGroupKey(
  groups: readonly VisibleMenuGroup[],
  activePath: string,
): string | undefined {
  return groups.find(
    (group) => group.items.length > 1 && group.items.some((item) => item.path === activePath),
  )?.key
}
