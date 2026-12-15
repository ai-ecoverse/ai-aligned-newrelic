// Exercise each packaged executable through the real host bridge. No production
// credentials, network, preopened user directories or external dependencies.
import assert from 'node:assert/strict'
import { closeSync, mkdtempSync, openSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { WASI } from 'node:wasi'

const dir = resolve(process.argv[2] || 'dist/wasi-newrelic')
const manifest = JSON.parse(readFileSync(join(dir, 'package.json')))
const key = 'NRAK-synthetic-test-only'
const home = mkdtempSync(join(tmpdir(), 'wasi-newrelic-'))
try {
  for (const name of ['newrelic', 'newrelic-ro']) {
    const command = manifest.slicc.commands[name]
    const { createImports } = await import(pathToFileURL(join(dir, command.imports)))
    const module = await WebAssembly.compile(readFileSync(join(dir, command.wasm)))
    assert(WebAssembly.Module.imports(module).some(i => i.module === 'newrelic_host'))
    function run (args, status, calls, credential = `42:${key}`, env = {}) {
      const log = join(home, 'output')
      const fd = openSync(log, 'w')
      const wasi = new WASI({ version: 'preview1', args: [name, ...args], env: { HOME: '/home', NEW_RELIC_API_KEY: credential, ...env },
        preopens: { '/home': home }, stdout: fd, stderr: fd, returnOnExit: true })
      const requests = []
      let response
      const imports = createImports({ memory: () => instance.exports.memory, syscall (req) {
        if (req.op === 'net-request') {
          requests.push(req)
          response = Buffer.from(JSON.stringify({ data: { actor: { account: { nrql: { results: [{ count: 123 }] } } } } }))
          return { status: 200, handle: 1, headers: [['content-type', 'application/json']] }
        }
        if (req.op === 'net-read') { const next = response; response = null; return next }
        if (req.op === 'net-close') return null
        throw Error(`unexpected syscall ${req.op}`)
      } })
      const instance = new WebAssembly.Instance(module, { ...wasi.getImportObject(), ...imports })
      let exit
      try { exit = wasi.start(instance) } finally { closeSync(fd) }
      const out = readFileSync(log, 'utf8')
      const context = `${name} ${args.join(' ')}: ${out}`
      assert.equal(exit, status, context)
      assert.equal(requests.length, calls, context)
      const wireKey = credential.split(':').at(-1)
      assert(!out.includes(wireKey), context)
      for (const req of requests) {
        assert.equal(req.url, 'https://api.newrelic.com/graphql')
        assert.equal(req.headers.find(([k]) => k.toLowerCase() === 'api-key')?.[1], wireKey)
      }
      return { out, body: requests.length && JSON.parse(new TextDecoder().decode(requests[0].body)) }
    }
    assert(run(['version'], 0, 0).out.includes(`${name} version ${manifest.version}`))
    const nrql = ['nrql', 'query', '-q', 'SELECT count(*) FROM Transaction']
    const { out, body } = run(nrql, 0, 1)
    assert.equal(body.variables.accountId, 42)
    assert.match(out, /123/)
    run([...nrql, '-a', '43'], 2, 0)
    const other = ['nerdgraph', 'query', '{ actor { account(id: 43) { id } } }']
    run(other, 2, 0)
    run(['nerdgraph', 'query', '{ actor { accounts { id } } }'], 2, 0)
    run(['nerdgraph', 'query', '{ actor { account(id: 42) { name } } }'], 0, 1)
    const mutation = ['nerdgraph', 'query', 'mutation { alertsPolicyDelete(accountId: 42, id: 1) { id } }']
    // A secret gateway only substitutes the API key after the CLI has checked the request.
    const placeholder = 'opspile-secret-NEW_RELIC_API_KEY'
    const pin = { NEW_RELIC_ACCOUNT_ID: '42' }
    assert.equal(run(nrql, 0, 1, placeholder, pin).body.variables.accountId, 42)
    if (name === 'newrelic-ro') {
      run(other, 2, 0, placeholder, pin)
      run([...nrql, '-a', '43'], 2, 0, placeholder, pin)
      run(other, 2, 0, placeholder, { NEW_RELIC_ACCOUNT_ID: '' })
      run(nrql, 2, 0, `43:${key}`, pin)
      run(mutation, 2, 0)
      run(mutation, 2, 0, key)
      run(['config', 'reset', '--key', 'loglevel'], 2, 0, key)
    } else {
      run(other, 0, 1, placeholder, pin)
      run(mutation, 0, 1)
    }
    console.log(`${name}: WASI host, account scope and command policy OK`)
  }
} finally { rmSync(home, { recursive: true, force: true }) }
