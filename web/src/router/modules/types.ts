import type { Component } from 'vue'

export interface ConsoleRouteDef {
  path: string
  name: string
  page: string
  title?: string
  icon?: Component
  component: Component | (() => Promise<Component>)
  keepAlive?: boolean
  menu?: string
  fullscreen?: boolean
}

export interface ConsoleGroupDef {
  key: string
  icon: Component
  items: ConsoleRouteDef[]
}
