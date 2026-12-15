// Adapted from ai-ecoverse/homescoop's wasi-newrelic build.sh (Apache-2.0).
import { readFileSync, readdirSync, writeFileSync, existsSync } from 'node:fs'
import { join } from 'node:path'

const [goroot, out] = process.argv.slice(2)
const license = dir => readdirSync(dir).filter(name => /^(LICEN[CS]E|COPYING|NOTICE)/i.test(name)).sort()
  .map(name => `\`\`\`\n${readFileSync(join(dir, name), 'utf8').trim()}\n\`\`\``).join('\n\n')
const sections = [`## ${readFileSync(join(goroot, 'VERSION'), 'utf8').split('\n')[0]} (Go runtime and standard library)\n\n${license(goroot)}`]
for (const line of readFileSync('vendor/modules.txt', 'utf8').split('\n')) {
  if (!line.startsWith('# ')) continue
  const [path, version, arrow, replacement, replacedVersion] = line.slice(2).split(' ')
  const dir = join('vendor', path)
  if (!version || version === '=>' || !existsSync(dir)) continue
  const used = arrow === '=>' ? `${replacement} ${replacedVersion} (for ${path})` : `${path} ${version}`
  const text = license(dir)
  if (!text) throw new Error(`missing license in ${dir}`)
  sections.push(`## ${used}\n\n${text}`)
}
writeFileSync(join(out, 'THIRD-PARTY-NOTICES.md'), `# Third-party notices\n\nBoth commands are modified builds of newrelic/newrelic-cli (Apache-2.0), using patches and the host module from ai-ecoverse/homescoop (Apache-2.0).\n\n${sections.join('\n\n')}\n`)
