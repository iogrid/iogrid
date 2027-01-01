// The walk of TestInABrowser (walk_linux_test.go): node walk.mjs <address that opens once>
import { createServer } from 'node:http'
import { mkdirSync } from 'node:fs'
import AxeBuilder from '@axe-core/playwright'
import { chromium } from 'playwright'

const address = process.argv[2], own = new URL(address).origin
let wrong = 0
const check = (name, is, ...more) => {
  if (!is) wrong++
  console.log(is ? 'ok    ' : 'WRONG ', name, ...(is ? [] : more))
}

const browser = await chromium.launch()
const size = { width: 320, height: 620 }
mkdirSync('pictures', { recursive: true })

const off = { state: 'off', place: '', since: '', reason: '', used_bytes: 0, free_bytes: 0, paid_until: '', version: '1', devices: 0, month_reason: '' }
const at = { ...off, place: 'ch-zurich', used_bytes: 1.31e9, free_bytes: 2 * 2 ** 30 }
const ago = (seconds) => new Date(Date.now() - seconds * 1000).toISOString()
const five = ['iphone', 'mac', 'windows', 'android', 'linux'].map((kind, i) => ({ device: `${i}a${i}f00000000`, kind }))
const places = ['de-frankfurt', 'gb-london', 'us-virginia', 'ch-zurich', 'jp-tokyo', 'au-sydney', 'br-sao-paulo', 'fr-paris', 'it-milan', 'ca-montreal', 'mx-queretaro', 'xx-new-town']
const open = (button) => (page) => page.click(button)

// Each state: what the service says, and what is done before the picture.
const states = {
  'first-start': { status: off },
  'off': { status: at },
  'going': { status: { ...at, state: 'connecting' } },
  'on': { status: { ...at, state: 'on', since: ago(3725) } },
  'on-far': { status: { ...at, place: 'jp-tokyo', state: 'on', since: ago(61) } },
  'on-month': { status: { ...at, state: 'on', since: ago(5), paid_until: '2027-02-01T00:00:00Z', devices: 3 } },
  'again': { status: { ...at, state: 'connecting', since: ago(100) } },
  'not-protected': { status: { ...at, state: 'connecting', reason: 'offline' } },
  'sign-in': { status: { ...at, state: 'connecting', reason: 'sign_in' } },
  'nobody-there': { status: { ...at, state: 'failed', reason: 'nobody_there' } },
  'used-up': { status: { ...at, used_bytes: at.free_bytes, state: 'failed', reason: 'share_used' } },
  'in-the-way': { status: { ...at, state: 'failed', reason: 'no_way_beside' } },
  'stayed': { status: { ...at, state: 'on', since: ago(1000), reason: 'no_answer' } },
  'unknown-code': { status: { ...at, state: 'failed', reason: 'something_new' } },
  'older-service': { status: { ...at, devices: undefined, month_reason: undefined } },
  'not-allowed': { status: { error: 'not_allowed' } },
  'starting': { status: { error: 'silent' } },
  'silent': { status: { error: 'silent' }, wait: 17000 },
  'page-over': { status: 'abort', wait: 4000 },
  'places': { status: { ...at, state: 'on', since: ago(5) }, act: open('#choice') },
  'places-search': { status: at, act: async (p) => { await p.click('#choice'); await p.keyboard.type('sao') } },
  'places-none': { status: at, act: async (p) => { await p.click('#choice'); await p.keyboard.type('atlantis') } },
  'places-offline': { status: at, places: { error: 'offline' }, act: open('#choice') },
  'month-enter': { status: at, act: async (p) => { await p.click('#to-month'); await p.fill('#code', 'AB12-CD34-EF56') } },
  'month-wrong': { status: at, month: { error: 'no_month' }, act: async (p) => { await p.click('#to-month'); await p.fill('#code', 'AB12'); await p.click('#use') } },
  'month-full': { status: at, month: { devices: five, error: 'month_full' }, act: async (p) => { await p.click('#to-month'); await p.fill('#code', 'AB12'); await p.click('#use') } },
  'month-mine': { status: { ...at, paid_until: '2027-02-01T00:00:00Z', devices: 3 }, act: open('#to-month') },
  'month-leave': { status: { ...at, devices: 1 }, act: async (p) => { await p.click('#to-month'); await p.click('#leave') } },
  'in-a-tab': { status: { ...at, place: 'us-virginia', state: 'on', since: ago(61) }, size: { width: 1000, height: 800 } },
  'taken-off': { status: { ...at, month_reason: 'taken_off' } },
}

/** A page whose service is played here; the files, the headers and the proof of each answer are the real ones. */
async function play(page, state) {
  const say = async (route, json, more) => {
    const real = await route.fetch(more)
    await route.fulfill({ json, headers: { 'iogrid-proof': real.headers()['iogrid-proof'] } })
  }
  await page.route('**/ask', (route) => {
    const order = route.request().headers()['iogrid-sealed'] ? { do: 'month' } : route.request().postDataJSON() // only the code is sealed
    if (state.status === 'abort') return route.abort()
    const answer = order.do === 'places' ? state.places ?? { places: places.map((id) => ({ id, computers: 1 })) }
      : order.do === 'month' ? state.month : state.status
    return say(route, answer, { postData: { do: 'status' } })
  })
  const isOff = ['first-start', 'older-service'].includes(state.name)
  await page.route('**/here', (route) => say(route, isOff ? {} : { north: 48.1, east: 11.6 }))
}

// The way in, and the cookie for everything after it.
const first = await browser.newContext({ viewport: size })
const page = await first.newPage()
const complaints = []
const listen = (p) => {
  p.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') complaints.push(m.text()) })
  p.on('pageerror', (e) => complaints.push(String(e)))
}
listen(page)
await page.goto(address)
await page.waitForFunction(() => document.getElementById('title').textContent === 'Where to?')
check('the key does not stay in the address', page.url() === own + '/', page.url())
check('no script can read the cookie', await page.evaluate(() => document.cookie) === '')
const cookies = await first.cookies()

// MARK: a walk with the real service, with the keys alone
await page.keyboard.press('Tab')
await page.keyboard.press('Space')
await page.waitForFunction(() => document.getElementById('title').textContent === 'You are in London')
check('the switch goes on with the space bar', await page.getByRole('switch', { name: 'VPN' }).getAttribute('aria-checked') === 'true')
check('somebody who listens hears it', await page.getByRole('status').textContent() === 'You are in London. Protected', await page.getByRole('status').textContent())
await page.keyboard.press('Enter')
await page.waitForFunction(() => document.getElementById('switch').getAttribute('aria-checked') === 'false')
await page.keyboard.press('Tab')
await page.keyboard.press('Enter')
check('the field for the search has the keys', await page.evaluate(() => document.activeElement.id) === 'search')
await page.keyboard.press('Escape')
check('Escape goes back to where one was', await page.evaluate(() => document.activeElement.id) === 'choice')
const chooser = await first.newPage()
listen(chooser)
await chooser.goto(own + '/#places')
await chooser.waitForTimeout(500)
check('"Choose a place" beside the clock: one can type at once', await chooser.evaluate(() => document.activeElement.id) === 'search')
await chooser.close()
check('the page has nothing to complain about', complaints.length === 0, complaints)

// MARK: a page that has come without its last line, which has the secret
const cut = await first.newPage()
await cut.route(own + '/', async (route) => {
  const real = await route.fetch(), all = await real.text()
  check('the page has a secret', all.includes('<data id="secret"'))
  await route.fulfill({ response: real, body: all.replace(/<data id="secret".*/, '') })
})
await cut.goto(own + '/')
const isOver = await cut.waitForFunction(() => document.getElementById('title').textContent === 'This page has ended', null, { timeout: 15000 }).catch(() => null)
check('it believes nobody', !!isOver, await cut.textContent('#title'))
await cut.close()

// MARK: a hostile website in the same browser, at another port and at another name
const server = createServer((request, response) => {
  response.setHeader('Content-Type', 'text/html')
  response.end(`<!doctype html><title>hostile</title><iframe name="in"></iframe><iframe id="frame" src="${own}/"></iframe>`)
}).listen(0, '127.0.0.1')
await new Promise((done) => server.once('listening', done))
for (const host of ['127.0.0.1', 'localhost']) {
  const hostile = await first.newPage(), heard = []
  hostile.on('request', (r) => { if (r.url().startsWith(own)) heard.push(r.url().slice(own.length)) })
  hostile.on('response', (r) => { if (r.url().startsWith(own) && r.ok()) heard.push('an answer to ' + r.url()) })
  await hostile.goto(`http://${host}:${server.address().port}/`)
  const got = await hostile.evaluate(async (own) => {
    const got = [], body = '{"do":"on","place":"xx-hostile"}'
    const attempt = async (name, f) => { try { const r = await f(); if (r) got.push(`${name}: ${r}`) } catch { /* as it should be */ } }
    await attempt('fetch', async () => (await fetch(own + '/ask', { method: 'POST', body, credentials: 'include' })).text())
    await attempt('json', async () => (await fetch(own + '/ask', { method: 'POST', body, credentials: 'include', headers: { 'Content-Type': 'application/json' } })).text())
    await attempt('opaque', async () => (await fetch(own + '/ask', { method: 'POST', body, credentials: 'include', mode: 'no-cors' })).text())
    await attempt('here', async () => (await fetch(own + '/here', { credentials: 'include' })).text())
    await attempt('beacon', () => { navigator.sendBeacon(own + '/ask', body) })
    for (const [name, kind, from] of [['picture', 'img', '/icon.png'], ['script', 'script', '/panel.js'], ['style', 'link', '/panel.css']]) {
      await attempt(name, () => new Promise((done) => {
        const e = document.createElement(kind)
        e.rel = 'stylesheet'
        e.onload = () => done('has loaded')
        e.onerror = () => done('')
        e[kind === 'link' ? 'href' : 'src'] = own + from
        document.head.append(e)
      }))
    }
    const form = document.createElement('form')
    Object.assign(form, { method: 'POST', action: own + '/ask', enctype: 'text/plain', target: 'in' })
    const field = document.createElement('input')
    Object.assign(field, { name: '{"do":"on","place":"xx-hostile","x":"', value: '"}' })
    form.append(field)
    document.body.append(form)
    form.submit()
    await attempt('frame', () => document.getElementById('frame').contentDocument?.title)
    await new Promise((done) => setTimeout(done, 700))
    return got
  }, own)
  check(`a website at ${host} gets nothing`, got.length === 0, got)
  check('  and has tried', heard.length >= 9 && !heard.some((what) => what.startsWith('an answer')), heard)
  const [popup] = await Promise.all([first.waitForEvent('page'), hostile.evaluate((own) => { window.other = window.open(own + '/') }, own)])
  await popup.waitForLoadState()
  const seen = await hostile.evaluate(() => { try { return window.other.document.body.textContent } catch (e) { return '' } })
  check('  nor by a window that it opens', seen === '' && !(await popup.textContent('body')).includes('Where to'), seen)
  await popup.close()
  await hostile.close()
}
server.close()
const stranger = await (await browser.newContext()).newPage()
check('the address does not open a second time', (await stranger.goto(address)).status() === 403)
check('and says what to do', (await stranger.textContent('body')).includes('from the list of your programs'))

// MARK: each state, light and dark
const wide = { value: 0, where: '' }
for (const colorScheme of ['light', 'dark']) {
  const context = await browser.newContext({ viewport: size, deviceScaleFactor: 2, colorScheme, reducedMotion: 'reduce' })
  await context.addCookies(cookies)
  await Promise.all(Object.entries(states).map(async ([name, state]) => {
    const page = await context.newPage()
    if (state.size) await page.setViewportSize(state.size)
    await play(page, { ...state, name })
    await page.goto(own)
    await page.waitForTimeout(600)
    await state.act?.(page)
    await page.waitForTimeout(state.wait ?? 500)
    await page.screenshot({ path: `pictures/${colorScheme}-${name}.png` })
    const gap = await page.evaluate(() => Math.max(document.documentElement.scrollWidth - innerWidth, document.documentElement.scrollHeight - innerHeight))
    if (gap > wide.value) Object.assign(wide, { value: gap, where: `${colorScheme}-${name}` })
    const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']).analyze()
    for (const v of violations) check(`${colorScheme}-${name}: ${v.id}`, false, v.nodes.map((n) => `${n.target} ${n.any[0]?.message ?? ''}`))
    await page.unrouteAll({ behavior: 'ignoreErrors' })
    await page.close()
  }))
  await context.close()
}
check('all of it has room in the window', wide.value <= 0, wide)
await browser.close()
console.log(wrong ? `${wrong} WRONG` : '0 wrong')
process.exit(wrong ? 1 : 0)
