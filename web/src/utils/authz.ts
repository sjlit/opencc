import {
  AUTHZ_ACTIONS,
  AUTHZ_GROUPS,
  AUTHZ_PAGES,
  resolveAuthzPage,
  type AuthzAction,
  type AuthzPage,
} from '@/generated/authzCatalog'

export function groupPages(groupKey: string): AuthzPage[] {
  return AUTHZ_PAGES.filter((page) => page.group === groupKey)
}

export function actionByCode(code: string): AuthzAction | undefined {
  return AUTHZ_ACTIONS.find((action) => action.code === code)
}

export function orderedPages(): AuthzPage[] {
  const result: AuthzPage[] = []
  for (const group of AUTHZ_GROUPS) {
    result.push(...groupPages(group.key))
  }
  return result
}

export function firstAccessiblePath(has: (code: string) => boolean): string {
  for (const page of orderedPages()) {
    if (has(page.view)) return page.path
  }
  return '/403'
}

export function pageForRoutePath(path: string): AuthzPage | undefined {
  return resolveAuthzPage(path)
}
