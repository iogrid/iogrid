// The walk of TestInABrowser (walk_linux_test.go): node walk.mjs <address that opens once> <address of the test>
import { createServer } from 'node:http'
import { mkdirSync } from 'node:fs'
import AxeBuilder from '@axe-core/playwright'
import { chromium } from 'playwright'

const [, , address, test] = process.argv, own = new URL(address).origin
let wrong = 0
const check = (name, is, ...more) => {
  if (!is) wrong++
  console.log(is ? 'ok    ' : 'WRONG ', name, ...(is ? [] : more))
}

const browser = await chromium.launch()
const size = { width: 320, height: 620 }
mkdirSync('pictures', { recursive: true })

const off = { state: 'off', place: '', since: '', reason: '', paid_until: '', version: '1', signed_in: false, device: '', available: '', price_per_gb: '' }
const at = { ...off, place: 'ch-zurich', signed_in: true, device: '1', available: '1600000000' }
const out = (reason = '') => ({ ...at, signed_in: false, device: '', available: '', reason })
/** What our program says of the account. */
const email = 'somebody@example.org'
const signed = { step: 'in', email, wrong: '', problem: '', available: '1600000000', gift_waiting: false }
const asks = { ...signed, step: 'email', email: '', available: '' }
const sent = { ...asks, step: 'code', email }
const more = { ...signed, available: '0', gift_waiting: true }
const ago = (seconds) => new Date(Date.now() - seconds * 1000).toISOString()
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
  'first-start': { status: off, account: asks },
  'email-typed': { status: out(), account: asks, act: (p) => p.keyboard.type(email) },
  'email-wrong': { status: out(), account: { ...asks, wrong: 'That is not an email address.' }, act: (p) => p.keyboard.type('somebody') },
  'email-asking': { status: out(), account: asks, act: async (p) => { await p.keyboard.type(email); await p.click('#send') } },
  'email-later': { status: out(), account: { ...asks, wrong: 'Too many tries. Wait an hour.' } },
  'code': { status: out(), account: sent },
  'code-typed': { status: out(), account: sent, act: (p) => p.keyboard.type('123') },
  'code-asking': { status: out(), account: sent, act: (p) => p.keyboard.type('123456') },
  'code-wrong': { status: out(), account: { ...sent, wrong: 'That is not the code. Look at the newest mail.' } },
  'code-old': { status: out(), account: { ...sent, wrong: 'This code is too old. Send a new one.' } },
  'code-long-address': { status: out(), account: { ...sent, email: 'somebody.with.a.very.long.name@mail.department.example.org' } },
  'signed-out': { status: out('signed_out'), account: asks },
  'month-over': { status: out('month_ended'), account: asks },
  'month-runs': { status: { ...out(), state: 'on', since: ago(5), paid_until: '2027-02-01T00:00:00Z' }, account: asks },
  'gift-waiting': { status: { ...at, available: '0' }, account: more },
  'used-up': { status: { ...at, available: '0', state: 'failed', reason: 'balance_empty' }, account: { ...signed, available: '0' } },
  'stopped-account': { status: { ...at, state: 'failed', reason: 'account_frozen' }, account: { ...signed, problem: 'account_frozen' } },
  'no-key-offline': { status: out(), account: { ...signed, available: '', problem: 'offline' } },
  'no-key-later': { status: out('signed_out'), account: { ...signed, problem: 'Too many tries. Wait an hour.' } },
  'used': { status: { ...out(), state: 'on', since: ago(61), other: 'uses' } },
  'used-offline': { status: { ...out(), state: 'on', since: ago(61), other: 'uses' }, account: { ...signed, problem: 'offline' } },
  'used-sign-in': { status: { ...out(), state: 'on', since: ago(61), other: 'uses' }, account: asks },
  'somebody-sits': { status: { ...at, signed_in: false, other: 'sits' } },
  'account': { status: at, act: open('#to-account') },
  'account-gift': { status: { ...at, available: '0' }, account: more, act: open('#to-account') },
  'account-leave': { status: at, act: async (p) => { await p.click('#to-account'); await p.click('#leave') } },
  'account-stays': { status: at, account: { ...signed, wrong: 'You are offline.' }, act: open('#to-account') },
  'account-of-service': { status: at, account: asks, act: open('#to-account') },
  'off': { status: at },
  'going': { status: { ...at, state: 'connecting' } },
  'on': { status: { ...at, state: 'on', since: ago(3725) } },
  'on-closed': { status: { ...at, state: 'on', since: ago(61) }, beside: { closed: true } },
  'on-far': { status: { ...at, place: 'jp-tokyo', state: 'on', since: ago(61) } },
  'again': { status: { ...at, state: 'connecting', since: ago(100) } },
  'not-protected': { status: { ...at, state: 'connecting', reason: 'offline' } },
  'hotel': { status: { ...at, state: 'connecting', reason: 'sign_in' } },
  'nobody-there': { status: { ...at, state: 'failed', reason: 'nobody_there' } },
  'in-the-way': { status: { ...at, state: 'failed', reason: 'no_way_beside' } },
  'stayed': { status: { ...at, state: 'on', since: ago(1000), reason: 'no_answer' } },
  'unknown-code': { status: { ...at, state: 'failed', reason: 'something_new' } },
  'not-allowed': { status: { error: 'not_allowed' } },
  'starting': { status: { error: 'silent' } },
  'silent': { status: { error: 'silent' }, wait: 17000 },
  'page-over': { status: 'abort', wait: 4000 },
  'places': { status: { ...at, state: 'on', since: ago(5) }, act: open('#choice') },
  'places-search': { status: at, act: async (p) => { await p.click('#choice'); await p.keyboard.type('sao') } },
  'places-none': { status: at, act: async (p) => { await p.click('#choice'); await p.keyboard.type('atlantis') } },
  'places-offline': { status: at, places: { error: 'offline' }, act: open('#choice') },
  'in-a-tab': { status: { ...at, place: 'us-virginia', state: 'on', since: ago(61) }, size: { width: 1000, height: 800 } },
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
    const order = route.request().postDataJSON()
    if (state.status === 'abort') return route.abort()
    const answer = order.do === 'places' ? state.places ?? { places: places.map((id) => ({ id, computers: 1 })) }
      : state.status ?? at
    return say(route, answer, { postData: { do: 'status' } })
  })
  await page.route('**/account', (route) => {
    if (route.request().method() === 'POST' && state.name?.endsWith('-asking')) return // it is under way
    return say(route, state.account ?? signed, { method: 'GET' })
  })
  const isOff = state.name === 'first-start'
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
const titled = (title, on = page) => on.waitForFunction((title) => document.getElementById('title').textContent === title, title, { timeout: 8000 }).then(() => true, () => false)
await titled('Sign in')
check('the key does not stay in the address', page.url() === own + '/', page.url())
check('no script can read the cookie', await page.evaluate(() => document.cookie) === '')
const cookies = await first.cookies()

// MARK: a walk with the real program, with the keys alone
const has = (id, on = page) => on.evaluate((id) => document.activeElement.id === id, id)
const wrong_ = (words) => page.waitForFunction((words) => document.getElementById('wrong').textContent === words, words, { timeout: 8000 }).then(() => true, () => false)
const signIn = async () => {
  await page.keyboard.press('Control+A')
  await page.keyboard.type(email)
  await page.keyboard.press('Enter')
  return titled('Enter the code')
}
check('nobody is signed in: one types at once', await has('email') && await page.locator('#switch').isHidden())
await page.keyboard.type('somebody')
await page.keyboard.press('Enter')
check('a wrong address has its sentence', await wrong_('That is not an email address.') && await has('email'))
await page.keyboard.press('Tab')
await page.keyboard.press('Tab')
await page.keyboard.press('Enter')
await page.keyboard.type('tokyo')
await page.locator('#list .row').waitFor()
await page.keyboard.press('Enter')
check('a place can be picked before', await page.textContent('#choice-name') === 'Tokyo' && await titled('Sign in') && await page.inputValue('#email') === 'somebody')
await page.focus('#email')
check('then the code is asked', await signIn() && await has('digits') && await page.textContent('#under') === email)
await page.keyboard.type('12 34-5')
await page.keyboard.press('Enter')
check('five digits are none yet', await page.inputValue('#digits') === '12345' && await page.textContent('#wrong') === '')
await page.keyboard.type('0')
check('a wrong code has its sentence', await wrong_('That is not the code. Look at the newest mail.') && await has('digits') && await page.inputValue('#digits') === '')
await page.reload()
check('a window that was closed meanwhile goes on there', await titled('Enter the code') && await has('digits'))
await page.keyboard.type('123456')
check('and somebody is signed in', await titled('Where to?') && await has('switch') && (await page.textContent('#to-account')).startsWith('2 GRID'), await page.textContent('#to-account'))
await page.click('#choice')
await page.locator('#list .row', { hasText: 'Tokyo' }).last().click()
await titled('You are in Tokyo')
await page.focus('#switch')
await page.keyboard.press('Space')
await page.waitForFunction(() => document.getElementById('switch').getAttribute('aria-checked') === 'false')
await page.keyboard.press('Space')
check('the switch goes on with the space bar', await titled('You are in Tokyo') && await page.getByRole('switch', { name: 'VPN' }).getAttribute('aria-checked') === 'true')
check('somebody who listens hears it', await page.getByRole('status').textContent() === 'You are in Tokyo. Protected', await page.getByRole('status').textContent())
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
await fetch(test + '/used-up')
check('no GRID is left: one plain sentence, and nothing else is wrong', await titled('Your GRID is used up') && await page.locator('#trouble').isHidden() && (await page.textContent('#to-account')).startsWith('0 GRID'))
await fetch(test + '/signed-out')
check('signed out on another device', await titled('Sign in') && await wrong_('This computer was signed out.') && await has('email'), await page.textContent('#wrong'))
await signIn()
await page.keyboard.type('123456')
await titled('Where to?')
await fetch(test + '/somebody-else')
const inUse = 'Somebody else uses the VPN of this computer now'
check('somebody else uses it: the page says so, and nothing of theirs', await titled(inUse) && await page.locator('#switch').isHidden() && await page.locator('#safe').isHidden() &&
  await page.textContent('#timer') === '' && await page.textContent('#choice-name') !== 'Tokyo' && await page.getByRole('status').textContent() === inUse, await page.getByRole('status').textContent())
await page.click('#choice')
await page.locator('#list .row', { hasText: 'Tokyo' }).last().click()
check('a place is only picked', await page.textContent('#choice-name') === 'Tokyo' && await titled(inUse))
await page.focus('#take')
await page.keyboard.press('Enter')
check('a press takes it, and then the switch is there', await titled('Where to?') && await has('switch') && await page.locator('#take').isHidden())
await page.keyboard.press('Tab')
await page.keyboard.press('Tab')
await page.keyboard.press('Enter')
check('the account says who it is', await page.textContent('#whom') === 'Email' + email && await page.evaluate(() => document.activeElement.matches('#account .back')))
await page.keyboard.press('Tab')
await page.keyboard.press('Enter')
check('signing out is asked first', await has('leave-no'))
await page.keyboard.press('Shift+Tab')
await page.keyboard.press('Enter')
check('and then it asks for the email again', await titled('Sign in') && await has('email') && await page.locator('#account').isHidden() && await wrong_(''))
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
  check('  nor by a window that it opens', seen === '' && !(await popup.textContent('body')).includes('Continue'), seen)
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
