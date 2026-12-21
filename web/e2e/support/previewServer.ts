import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { isURLAvailable, waitForURL } from './httpProbe'

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..')
const pidFile = resolve(webRoot, 'test-results', '.preview-server.pid')

export async function startPreviewServer(): Promise<void> {
  if (process.env.PLAYWRIGHT_BASE_URL) return
  const port = Number(process.env.PLAYWRIGHT_PORT || 4173)
  const url = `http://127.0.0.1:${port}/console/`
  if (await isURLAvailable(url, 500)) return

  mkdirSync(dirname(pidFile), { recursive: true })
  if (existsSync(pidFile)) rmSync(pidFile, { force: true })

  const child = spawn(
    'npm',
    ['run', 'preview', '--', '--host', '127.0.0.1', '--port', String(port), '--strictPort'],
    {
      cwd: webRoot,
      detached: process.platform !== 'win32',
      stdio: 'ignore',
      env: { ...process.env, BROWSER: 'none' },
    },
  )
  if (child.pid) writeFileSync(pidFile, String(child.pid))
  child.on('error', () => {
    // waitForURL below reports readiness failure with a clear timeout error.
  })

  if (!(await waitForURL(url, 60_000))) {
    stopPreviewServer()
    throw new Error(`console preview server did not become ready at ${url}`)
  }
}

export function stopPreviewServer(): void {
  if (!existsSync(pidFile)) return
  let pid = 0
  try {
    pid = Number(readFileSync(pidFile, 'utf8').trim())
  } catch {
    pid = 0
  }
  rmSync(pidFile, { force: true })
  if (!Number.isFinite(pid) || pid <= 0) return
  try {
    if (process.platform !== 'win32') process.kill(-pid, 'SIGTERM')
    else process.kill(pid, 'SIGTERM')
  } catch {
    // Process already exited.
  }
}
