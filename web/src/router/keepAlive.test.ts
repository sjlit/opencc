import { describe, expect, it } from 'vitest'

import router from './index'

/**
 * KeepAlive 的 include 按组件 name 匹配，而名单来自路由 name：
 * 两边写错只会静默地不保活（不报错），故用测试把保活路由与组件名绑死。
 */
describe('keepAlive routes', () => {
  it('every keepAlive route component is named after its route', async () => {
    const targets = router.getRoutes().filter((route) => route.meta.keepAlive)
    expect(targets.length).toBeGreaterThan(0)

    for (const route of targets) {
      const loader = route.components?.default as
        | (() => Promise<{ default: { name?: string } }>)
        | undefined
      expect(loader, `route ${String(route.name)} has no component`).toBeTypeOf('function')
      const mod = await loader!()
      expect(mod.default.name, `route ${String(route.name)} component name`).toBe(
        String(route.name),
      )
    }
  })
})
