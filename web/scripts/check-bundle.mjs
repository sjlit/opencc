import { gzipSync } from 'node:zlib'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'

const distDir = new URL('../dist/static/', import.meta.url).pathname
const budgets = {
  totalGzipKB: 1100,
  maxChunkGzipKB: 320,
}

const files = readdirSync(distDir)
  .filter((name) => /\.(js|css)$/.test(name))
  .map((name) => {
    const path = join(distDir, name)
    const raw = readFileSync(path)
    return {
      name,
      rawKB: statSync(path).size / 1024,
      gzipKB: gzipSync(raw, { level: 9 }).length / 1024,
    }
  })
  .sort((a, b) => b.gzipKB - a.gzipKB)

const totalGzipKB = files.reduce((sum, file) => sum + file.gzipKB, 0)
const largest = files[0]

console.log(
  `[bundle] ${files.length} assets, total gzip ${totalGzipKB.toFixed(1)} KB, largest ${largest?.name} ${largest?.gzipKB.toFixed(1)} KB`,
)

let failed = false
if (totalGzipKB > budgets.totalGzipKB) {
  console.error(
    `[bundle] total gzip ${totalGzipKB.toFixed(1)} KB exceeds budget ${budgets.totalGzipKB} KB`,
  )
  failed = true
}
for (const file of files) {
  if (file.gzipKB > budgets.maxChunkGzipKB) {
    console.error(
      `[bundle] ${file.name} gzip ${file.gzipKB.toFixed(1)} KB exceeds per-chunk budget ${budgets.maxChunkGzipKB} KB`,
    )
    failed = true
  }
}

if (failed) process.exit(1)
