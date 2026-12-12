// Checks that every Chinese UI string is translated in every locale.
//   node scripts/i18n-check.mjs            # check (exit 1 on missing)
//   node scripts/i18n-check.mjs --dump x   # write missing keys to x-<lang>.json
import { readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const han = /\p{Script=Han}/u
const files = []
const walk = d => readdirSync(d).forEach(f => {
  const p = join(d, f)
  if (statSync(p).isDirectory()) { if (f !== 'locales') walk(p) } else if (/\.(vue|ts)$/.test(f) && f !== 'i18n.ts') files.push(p)
})
walk('src')

const keys = new Set()
const problems = []
for (const f of files) {
  const src = readFileSync(f, 'utf8').replace(/<style[\s\S]*?<\/style>/g, '')
  // single-quoted literals containing Chinese (the UI uses '…' for all text)
  for (const m of src.matchAll(/'((?:[^'\\\n]|\\.)*)'/g)) {
    const s = m[1].replace(/\\n/g, '\n').replace(/\\'/g, "'")
    if (han.test(s)) keys.add(s)
  }
  // a double-quoted attribute with Chinese but no t() call is untranslated
  for (const m of src.matchAll(/="([^"]*)"/g)) {
    if (han.test(m[1].replace(/'(?:[^'\\]|\\.)*'/g, ''))) problems.push(`${f}: untranslated attribute: ${m[1]}`)
  }
  // Chinese text directly in templates (not wrapped in t()) is a bug
  const tpl = (src.match(/<template>[\s\S]*<\/template>/) || [''])[0]
  const stripped = tpl.replace(/\{\{[\s\S]*?\}\}/g, '').replace(/"[^"]*"/g, '')
  for (const line of stripped.split('\n')) if (han.test(line)) problems.push(`${f}: untranslated template text: ${line.trim()}`)
}

let missing = 0
for (const lang of ['en', 'zh-TW']) {
  const dict = JSON.parse(readFileSync(`src/locales/${lang}.json`, 'utf8'))
  const miss = [...keys].filter(k => !(k in dict)).sort()
  missing += miss.length
  if (miss.length) console.log(`${lang}: ${miss.length} missing`)
  const dump = process.argv.indexOf('--dump')
  if (dump > 0 && miss.length) writeFileSync(`${process.argv[dump + 1]}-${lang}.json`, JSON.stringify(miss, null, 2))
  for (const [k, v] of Object.entries(dict)) {
    const ph = s => (s.match(/\{\w+\}/g) || []).sort().join()
    if (ph(k) !== ph(v)) problems.push(`${lang}: placeholder mismatch: ${k}`)
  }
}
problems.forEach(p => console.log(p))
console.log(`${keys.size} strings checked`)
process.exit(missing || problems.length ? 1 : 0)
