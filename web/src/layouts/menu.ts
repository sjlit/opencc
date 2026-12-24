import type { Component } from 'vue'

import { AUTHZ_GROUPS, AUTHZ_PAGE_BY_PATH, type AuthzPage } from '@/generated/authzCatalog'
import { CONSOLE_GROUPS } from '@/router/modules'
import type { ConsoleRouteDef } from '@/router/modules'

export interface MenuItemDef {
  path: string
  title: string
  icon: Component
  permission: string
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

function menuItemsForGroup(groupKey: string): MenuItemDef[] {
  const consoleGroup = CONSOLE_GROUPS.find((group) => group.key === groupKey)
  if (!consoleGroup) return []
  return consoleGroup.items
    .filter((route): route is ConsoleRouteDef & { icon: Component } => Boolean(route.icon) && !route.menu)
    .map((route) => {
      const page = AUTHZ_PAGE_BY_PATH[route.page] as AuthzPage | undefined
      return {
        path: route.path,
        title: page?.title ?? route.page,
        icon: route.icon as Component,
        permission: page?.view ?? '',
      }
    })
    .filter((item) => item.permission !== '')
}

export function buildMenuGroups(): MenuGroupDef[] {
  return [...AUTHZ_GROUPS]
    .sort((a, b) => a.order - b.order)
    .map((meta) => {
      const consoleGroup = CONSOLE_GROUPS.find((group) => group.key === meta.key)
      return {
        key: meta.key,
        title: meta.title,
        icon: consoleGroup?.icon as Component,
        items: menuItemsForGroup(meta.key),
      } as MenuGroupDef
    })
}

export const MENU_GROUPS: readonly MenuGroupDef[] = buildMenuGroups()

export function visibleMenuGroups(can: (permission: string) => boolean): VisibleMenuGroup[] {
  return MENU_GROUPS.map((group) => ({
    ...group,
    items: group.items.filter((item) => can(item.permission)),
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
