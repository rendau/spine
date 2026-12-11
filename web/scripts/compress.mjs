// Сжимает текстовые файлы сборки в .br и .gz рядом с оригиналом; Go-сервис отдаёт их как есть.
import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, extname } from 'node:path'
import { brotliCompressSync, gzipSync, constants } from 'node:zlib'

const dir = process.argv[2] ?? 'dist'
const exts = new Set(['.html', '.js', '.mjs', '.css', '.svg', '.json', '.txt', '.xml', '.webmanifest', '.wasm', '.map'])

for (const entry of readdirSync(dir, { recursive: true, withFileTypes: true })) {
  if (!entry.isFile() || !exts.has(extname(entry.name))) continue
  const path = join(entry.parentPath, entry.name)
  const src = readFileSync(path)
  const br = brotliCompressSync(src, { params: { [constants.BROTLI_PARAM_QUALITY]: 11 } })
  const gz = gzipSync(src, { level: 9 })
  if (br.length < src.length) writeFileSync(path + '.br', br)
  if (gz.length < src.length) writeFileSync(path + '.gz', gz)
}
