import { get } from 'node:http'

/**
 * Returns true when the URL responds with HTTP 200-399 within timeoutMs.
 * Uses an explicit timer because some sandboxed networks drop SYNs to closed
 * localhost ports instead of returning ECONNREFUSED immediately.
 */
export function isURLAvailable(url: string, timeoutMs = 1000): Promise<boolean> {
  return new Promise((resolve) => {
    let settled = false
    const finish = (value: boolean) => {
      if (settled) return
      settled = true
      resolve(value)
    }
    const req = get(url, (res) => {
      res.resume()
      const status = res.statusCode ?? 0
      finish(status >= 200 && status < 400)
    })
    req.on('error', () => finish(false))
    const timer = setTimeout(() => {
      req.destroy()
      finish(false)
    }, timeoutMs)
    req.on('close', () => clearTimeout(timer))
  })
}

export async function waitForURL(url: string, timeoutMs = 60_000): Promise<boolean> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (await isURLAvailable(url, 1000)) return true
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  return false
}
