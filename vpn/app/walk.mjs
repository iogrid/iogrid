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
const nothing = { can: true, why: '', there: false, awaited: false, offers: ['programs'], ready: [], open: ['programs'], trouble: '', removable: false }
/** What iogridd says of the programs, and what it says beside that. */
const earns = (state, words = '', more = {}) => ({
  ...nothing, there: true, ready: ['programs'], removable: true,
  modules: { version: '1', mine: true, connected: true, account: 'somebody@example.org', parts: [{ id: 'programs', state, words }], ...more },
})
const closed = (is) => ({ ...is, open: [] })
const working = (step, percent = 0) => ({ ...nothing, work: { part: 'programs', step, percent } })
const card = (cannot = '') => ({ parts: [{ id: 'programs', state: 'on', words: 'waits for a program', cards: [{ name: 'NVIDIA GeForce RTX 4090', cannot }] }] })
const ofOthers = { mine: false, account: '' }

// Each state: what the service says, and what is done before the picture.
const states = {
  'first-start': { status: off },
  'off': { status: at },
  'going': { status: { ...at, state: 'connecting' } },
  'on': { status: { ...at, state: 'on', since: ago(3725) } },
  'on-closed': { status: { ...at, state: 'on', since: ago(61) }, beside: { closed: true } },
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
  'month-over': { status: { ...at, month_reason: 'month_over' }, act: open('#to-month') },
  'month-mine': { status: { ...at, paid_until: '2027-02-01T00:00:00Z', devices: 3 }, act: open('#to-month') },
  'month-leave': { status: { ...at, devices: 1 }, act: async (p) => { await p.click('#to-month'); await p.click('#leave') } },
  'in-a-tab': { status: { ...at, place: 'us-virginia', state: 'on', since: ago(61) }, size: { width: 1000, height: 800 } },
  'taken-off': { status: { ...at, month_reason: 'taken_off' } },
  'earn': { earn: nothing },
  'earn-coming': { earn: closed(nothing) },
  'earn-asks-service': { earn: { ...nothing, open: null } },
  'earn-off-coming': { earn: closed(earns('off')) },
  'earn-on-coming': { earn: closed(earns('on', 'waits for a program')) },
  'earn-broken-coming': { earn: closed(earns('broken', 'the part of ioGrid that runs programs does not answer in time')) },
  'earn-closed-meanwhile': { earn: closed({ ...nothing, trouble: 'coming' }) },
  'earn-sure': { earn: nothing, act: open('#earning .switch') },
  'earn-asks': { earn: working('ask') },
  'earn-others-install': { earn: working('wait', 5) },
  'earn-fetches': { earn: working('fetch', 42) },
  'earn-installs': { earn: { ...earns('starting', '', { connected: false, account: '' }), work: { part: 'programs', step: 'install', percent: 81 } } },
  'earn-one-step': { earn: earns('needs_account', '', { connected: false, account: '' }) },
  'earn-on': { earn: earns('on', 'waits for a program') },
  'earn-on-card': { earn: earns('on', '', card()) },
  'earn-on-no-card': { earn: earns('on', '', card('it has only 2 GB of memory')) },
  'earn-runs': { earn: earns('on', 'runs 1 program for others', { account: 'somebody.with.a.very.long.name@mail.example.org' }) },
  'earn-pause': { earn: earns('waits', 'you have paused ioGrid') },
  'earn-broken': { earn: earns('broken', 'the part of ioGrid that runs programs does not answer in time') },
  'earn-starts-again': { earn: { ...nothing, awaited: true, removable: true } },
  'earn-off': { earn: earns('off') },
  'earn-take-away': { earn: earns('off'), act: open('#take-away') },
  'earn-takes-away': { earn: { ...earns('off'), work: { step: 'remove', percent: 40 } } },
  'earn-of-others': { earn: earns('on', 'waits for a program', ofOthers) },
  'earn-offline': { earn: { ...nothing, trouble: 'offline' } },
  'earn-no-dialog': { earn: { ...nothing, trouble: 'no_dialog' } },
  'earn-unknown-code': { earn: { ...earns('something_new'), trouble: 'something_new' } },
  'earn-not-here': { earn: { ...nothing, can: false, why: 'not_here', offers: [] } },
  'earn-other-way': { earn: { ...nothing, can: false, why: 'other_iogrid', offers: [] } },
}

async function say(route, json, more) {
  const real = await route.fetch(more)
  await route.fulfill({ json, headers: { 'iogrid-proof': real.headers()['iogrid-proof'] } })
}

/** A page whose service is played here; the files, the headers and the proof of each answer are the real ones. */
async function play(page, state) {
  await page.route('**/ask', (route) => {
    const order = route.request().headers()['iogrid-sealed'] ? { do: 'month' } : route.request().postDataJSON() // only the code is sealed
    if (state.status === 'abort') return route.abort()
    const answer = order.do === 'places' ? state.places ?? { places: places.map((id) => ({ id, computers: 1 })) }
      : order.do === 'month' ? state.month : state.status ?? at
    return say(route, answer, { postData: { do: 'status' } })
  })
  const isOff = ['first-start', 'older-service'].includes(state.name)
  await page.route('**/beside', (route) => say(route, state.beside ?? {}))
  await page.route('**/here', (route) => say(route, isOff ? {} : { north: 48.1, east: 11.6 }))
  if (state.earn) await page.route('**/earn', (route) => say(route, state.earn))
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
check('without parts for this system the website says how to earn', await page.evaluate(() => {
  const click = new MouseEvent('click', { cancelable: true }), link = document.getElementById('to-earning')
  link.addEventListener('click', (e) => { click.isOurs = e.defaultPrevented; e.preventDefault() }, { once: true })
  link.dispatchEvent(click)
  return !click.isOurs && link.href.startsWith('https://iogrid.org/') && document.getElementById('earning').hidden
}))
check('the page has nothing to complain about', complaints.length === 0, complaints)

// MARK: how a computer begins to earn and ends it, with the keys alone. What iogridd says is played here.
const earner = await first.newPage(), orders = []
listen(earner)
let itSays = { ...nothing, open: null }
await play(earner, { status: at })
await earner.route('**/earn', (route) => {
  if (route.request().method() === 'POST') orders.push(route.request().postDataJSON())
  return say(route, itSays)
})
await earner.goto(own + '/#earn')
const toggle = earner.getByRole('switch', { name: 'Programs of customers' }), keys = (id) => earner.evaluate((id) => document.activeElement.id === id, id)
const reads = (words) => earner.waitForFunction((words) => document.getElementById('earn-said').textContent === words, words, { timeout: 8000 }).then(() => true, () => false)
check('no switch before our service has said what is open', await reads('One moment') && await toggle.isHidden() && await earner.locator('#earn-intro').isHidden())
itSays = closed(nothing)
check('a part that is not open is coming', await reads('Coming: customers cannot order this yet') && await toggle.isHidden())
itSays = nothing
await toggle.waitFor()
check('on the day it opens it has its switch', await reads('Off') && await earner.locator('.closed').isHidden() && await earner.locator('.open').isVisible())
await earner.keyboard.press('Tab')
await earner.keyboard.press('Space')
check('nothing begins before one has read what it takes', orders.length === 0 && await keys('add') && await toggle.getAttribute('aria-checked') === 'false')
await earner.keyboard.press('Tab')
await earner.keyboard.press('Enter')
check('"Cancel" leaves it as it is', orders.length === 0 && await earner.locator('#adding').isHidden())
await toggle.press('Space')
itSays = working('ask')
await earner.keyboard.press('Enter')
check('somebody who listens hears the question', await reads('One moment. Your system asks for the administrator'), await earner.textContent('#earn-said'))
check('the place of the keys is not lost', await toggle.evaluate((e) => e === document.activeElement))
await earner.keyboard.press('Space')
itSays = working('fetch', 42)
check('and how far it is', await reads('One moment. Fetching') && await earner.getByRole('progressbar', { name: 'Fetching' }).getAttribute('aria-valuenow') === '42')
itSays = earns('needs_account', '', { connected: false, account: '' })
check('then one step is left', await reads('Not on yet. One step is left'), await earner.textContent('#earn-said'))
const looksOn = () => toggle.evaluate((e) => e.getAttribute('aria-checked') === 'true' && !e.classList.contains('half'))
check('and the switch does not stand on', !await looksOn())
await earner.getByRole('button', { name: 'Connect this computer' }).press('Enter')
itSays = earns('something_new')
check('nor with a state that it does not know', await reads('One moment') && !await looksOn())
itSays = earns('on', 'waits for a program')
check('and it is on', await reads('On: waits for a program') && await earner.locator('#one-step').isHidden() && await looksOn())
check('nothing is offered to be taken away', await earner.locator('#take-away').isHidden())
itSays = closed(itSays)
await earner.locator('.closed').waitFor()
check('what is on stays on when it closes, with its switch', await looksOn() && await toggle.isVisible())
await toggle.focus()
itSays = closed(earns('off'))
check('off while it is closed, it is coming again', await reads('Coming: customers cannot order this yet') && await toggle.isHidden(), await earner.textContent('#earn-said'))
check('the keys are not lost when the switch goes', await earner.evaluate(() => document.activeElement.matches('#earning .back')))
itSays = earns('on', 'waits for a program')
await reads('On: waits for a program')
itSays = earns('off')
await toggle.press('Space')
check('and off', await reads('Off') && await toggle.getAttribute('aria-checked') === 'false')
const isFree = (is) => earner.waitForFunction((is) => document.querySelector('.part .switch').getAttribute('aria-disabled') === String(!is), is, { timeout: 8000 })
itSays = { ...nothing, awaited: true, removable: true }
await isFree(false)
check('it stays off while iogridd starts again', await reads('Off') && await toggle.evaluate((e) => !e.matches('.half, .going')))
itSays = earns('off')
await isFree(true)
itSays = earns('on', 'waits for a program')
await toggle.press('Space')
check('on again without a question', await reads('On: waits for a program') && await earner.locator('#adding').isHidden())
itSays = earns('off')
await toggle.press('Space')
await reads('Off')
await earner.locator('#take-away').press('Enter')
check('taking away is asked first', await keys('take-no'))
itSays = nothing
await earner.locator('#take-yes').press('Enter')
await earner.locator('#take-away').waitFor({ state: 'hidden' })
const wanted = [{ part: 'programs', on: true }, { connect: true }, { part: 'programs', on: false }, { part: 'programs', on: true }, { part: 'programs', on: false }, { remove: true }]
check('each order was given once', JSON.stringify(orders) === JSON.stringify(wanted), orders)
await earner.keyboard.press('Escape')
check('Escape goes back to the VPN', await keys('to-earning') && await earner.locator('#switch').isVisible())
await earner.close()
check('that page has nothing to complain about', complaints.length === 0, complaints)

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
    await attempt('earn', async () => (await fetch(own + '/earn', { method: 'POST', body: '{"part":"programs","on":true}', credentials: 'include' })).text())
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
  check('  and has tried', heard.length >= 10 && !heard.some((what) => what.startsWith('an answer')), heard)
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
    await page.goto(own + (state.earn ? '/#earn' : ''))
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
