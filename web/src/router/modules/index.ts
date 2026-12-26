import { agentGroup } from './agent'
import { monitorGroup } from './monitor'
import { organizeGroup } from './organize'
import { recordGroup } from './record'
import { reportGroup } from './report'
import { routeGroup } from './route'
import { settingGroup } from './setting'
import { systemGroup } from './system'
import type { ConsoleGroupDef } from './types'

export const CONSOLE_GROUPS: ConsoleGroupDef[] = [
  agentGroup,
  monitorGroup,
  recordGroup,
  reportGroup,
  organizeGroup,
  settingGroup,
  routeGroup,
  systemGroup,
]

export type { ConsoleGroupDef, ConsoleRouteDef } from './types'
