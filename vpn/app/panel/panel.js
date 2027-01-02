// The panel of the VPN. It shows what the service says and never what was clicked, in the words of the panel on the Mac
// (installer/macos/statusbar). What is said is docs/contracts/vpn-computer-v1.md.

import { $, text, showTrouble } from './dom.js'
import { Earning } from './earning.js'
import { Globe } from './globe.js'
import { flag, placeOf, search, suggested } from './places.js'

const troubles = {
  nobody_there: ['Nobody is there right now', 'The computer in this place is switched off. Pick another one.'],
  no_answer: ['This place does not answer', 'Pick another place, or try once more.'],
  share_used: ['Your free 2 GB are used up', 'They begin anew on the first of the month.'],
  stopped: ['We have stopped your VPN', 'Questions? Write to support@iogrid.org.'],
  network_stopped: ['No new free share is open from this network', 'A paid month works here. Or try from another network.'],
  many_new: ['Many are joining right now', 'Try again in a few minutes, or from another network.'],
  offline: ['You are offline', 'Look at your network, then try again.'],
  service_down: ['ioGrid does not answer', 'Try again in a minute.'],
  no_way_beside: ['The VPN cannot protect this computer', 'Another VPN or a firewall is in the way. Switch it off, then try again.'],
  sign_in: ['This network wants a sign-in first', 'Sign in on its page, as in a hotel. After that the VPN goes on by itself.'],
  other_person: ['Another person sat down at this computer', 'So the VPN has gone off. Switch it on if you want it.'],
  interrupted: ['The VPN has stopped by itself', 'You are on your own connection now. Switch it on again.'],
  not_allowed: ['Somebody else sits at this computer', 'Only the person at the screen can switch the VPN.'],
  no_month: ['No paid month has this code', 'Please look at it again.'],
  month_over: ['The paid month is over', 'The next one counts here too, once it is paid. If it has a new code, enter that one.'],
  month_full: ['Five devices use this month', 'Take one of them off, then this computer can use it.'],
  month_worn_out: ['This month takes no more devices', 'Ten different ones have used it. The next month takes new ones.'],
  taken_off: ['This computer was taken off the month', 'To bring it back, enter the code again.'],
  // Two of ours: the service does not answer, and the program that has shown this page does not either.
  silent: ['The VPN does not run', 'It starts again by itself. If it stays so, restart the computer.'],
  gone: ['Open “ioGrid VPN” again', 'It is in the list of your programs. The VPN stays as it is.'],
}
const troubleOf = (code) => code ? troubles[code] ?? ['That did not work', 'Try once more. If it stays so, restart the computer.'] : null

const vpn = {
  status: null, // the last answer. null: none yet, a refusal, or the service does not run
  heard: 0, // when that was
  hasEnded: false, // the program that has shown this page
  places: [],
  here: null,
  isAsking: false, // an order is under way, and a second click would be one too many
  refused: '', // of the last order or the last look, besides what the status says itself
  placesRefused: '',
  isClosed: false, // the printers and disks here, while the VPN is on. undefined: here they never are
  month: { isAsking: false, refused: '', full: [] },
}

// MARK: asking

const pause = (seconds) => new Promise((done) => setTimeout(done, seconds * 1000))

// Once our program has ended, any account of this computer can have its port and answer here. So each answer has to prove
// that it knows the secret that came with the page (door.go). In a window without a port there is none, and needs none.
const bytes = (words) => new TextEncoder().encode(words)
const secret = $('secret') && crypto.subtle.importKey('raw', bytes($('secret').value), { name: 'HMAC', hash: 'SHA-256' }, false, ['verify'])
const seal = $('secret') && crypto.subtle.digest('SHA-256', bytes($('secret').value)).then((key) => crypto.subtle.importKey('raw', key, 'AES-GCM', false, ['encrypt']))
$('secret')?.remove()

/** What our program answers. null: nobody does, or somebody else. */
async function call(path, order) {
  if (vpn.hasEnded) return null
  const question = crypto.getRandomValues(new Uint32Array(4)).join()
  let body = order && JSON.stringify(order)
  try {
    // A browser sends an order again by itself when the connection breaks, to whoever has the port by then.
    if (order?.code && seal) {
      const iv = crypto.getRandomValues(new Uint8Array(12))
      body = new Blob([iv, await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, await seal, bytes(body))])
    }
    const r = await fetch(path, {
      headers: { 'Iogrid-Question': question, ...order && { 'Content-Type': 'application/json' }, ...body instanceof Blob && { 'Iogrid-Sealed': '1' } },
      ...order && { method: 'POST', body },
      signal: AbortSignal.timeout(45000), // ours gives up before that
    })
    const proof = Uint8Array.from(r.headers.get('Iogrid-Proof')?.match(/../g) ?? [], (two) => parseInt(two, 16))
    const isOurs = secret ? await crypto.subtle.verify('HMAC', await secret, proof, bytes(question)) : location.protocol !== 'http:'
    if (r.ok && isOurs) return await r.json()
  } catch (e) {
    if (e.name === 'TimeoutError') end()
  }
  // It may have ended just now, and the VPN with it.
  if (vpn.status?.state === 'on' && vpn.heard) {
    vpn.heard = 0
    show()
  }
  return null
}

/** One line to the service. "lost": our program has not answered. */
async function ask(order) {
  // The code is worth a month. It goes only where the right answer has come from this very moment.
  if (order.code && !await call('ask', { do: 'status' })) return { error: 'lost' }
  return await call('ask', order) ?? { error: 'lost' }
}

/** For what may be said twice. When the network changes, as it does here, a browser breaks off what it has just begun. */
async function askOn(order) {
  let answer
  for (const wait of [0.3, 0.7, 2, 0]) {
    answer = await ask(order)
    if (answer.error !== 'lost' || vpn.hasEnded) return answer
    await pause(wait)
  }
  end()
  return answer
}

/** Our program has ended. Whoever is at its port from now on is somebody else, so this page asks nobody any more. */
function end() {
  if (vpn.hasEnded) return
  clearTimeout(next)
  round++
  Object.assign(vpn, { hasEnded: true, status: null, refused: 'gone', isAsking: false })
  $('code').value = ''
  if ($('home').hidden) open('home')
  show()
}

let next = 0, round = 0, silentSince = 0

async function look(order) {
  clearTimeout(next)
  if (vpn.hasEnded || !order && vpn.isAsking) return
  const mine = ++round
  vpn.isAsking = !!order
  if (order) show()
  let answer = order && await ask(order)
  if (!answer || answer.error === 'lost') answer = await askOn({ do: 'status' })
  if (mine !== round) return // somebody has given an order since
  vpn.isAsking = false
  take(answer)
  show()
  lookBeside()
  if (!document.hidden) next = setTimeout(look, 1000 * (vpn.status?.state === 'connecting' ? 0.5 : vpn.status ? 1.5 : 2))
}

function take(answer) {
  if (!answer.error) {
    silentSince = 0
    vpn.status = answer.state ? answer : null
    vpn.heard = Date.now()
    vpn.refused = answer.state ? '' : 'broken'
    return
  }
  // What was true before may be over, and nobody reads "on" who is not told so.
  vpn.status = null
  vpn.refused = answer.error
  if (answer.error === 'silent') {
    // It is just starting, or an update puts a new one there. That is no trouble yet.
    silentSince ||= Date.now()
    if (Date.now() - silentSince < 15000) vpn.refused = ''
  }
}

/** As often as the status, so that the line goes as soon as the person has said "private". */
let isLookingBeside = false
async function lookBeside() {
  if (isLookingBeside || vpn.isClosed === undefined || vpn.status?.state !== 'on') return
  isLookingBeside = true
  const at = await call('beside')
  isLookingBeside = false
  if (!at) return
  vpn.isClosed = at.closed
  show()
}

const go = (place = now()) => look(place ? { do: 'on', place: place.id } : { do: 'on' })

async function findPlaces() {
  const answer = await askOn({ do: 'places' })
  vpn.placesRefused = answer.error ?? '' // the list of the last time stays
  if (answer.places) {
    vpn.places = answer.places.filter((p) => (p.computers ?? 1) > 0).map((p) => placeOf(p.id))
      .sort((a, b) => a.country.localeCompare(b.country, 'en') || a.name.localeCompare(b.name, 'en'))
  }
  show()
  list()
}

/** Not in the line of the switch: our server may take long, and the person may want the VPN off. */
async function askMonth(...orders) {
  if (vpn.month.isAsking) return
  vpn.month.isAsking = true
  show()
  let answer = {}
  for (const order of orders) {
    answer = await askOn(order)
    if (answer.error) break
  }
  vpn.month = { isAsking: false, refused: answer.error ?? '', full: answer.devices?.length ? answer.devices : [] }
  if (!answer.error) take(answer)
  show()
  look()
}

/** Use the month that has the code in the field. With a device that one goes off it first. */
function enter(device) {
  // The service takes a line of 256 bytes, and no code is longer than this.
  const code = $('code').value.replace(/[^\x20-\x7e]|["\\]/g, '').trim().slice(0, 48)
  if (!code && !device) return
  const orders = [code ? { do: 'month', code } : { do: 'month' }]
  if (device) orders.unshift({ do: 'month-off', device })
  askMonth(...orders)
}

// MARK: showing

/** The last answer, while it is one of now. Whoever reads "Protected" relies on it. */
const fresh = () => Math.abs(Date.now() - vpn.heard) < 5000 ? vpn.status : null

/** The place of the service, or for somebody who has not chosen yet the one that it would take. */
const now = () => vpn.status?.place ? placeOf(vpn.status.place) : suggested(vpn.places, vpn.here)

/** Connecting, and until then this computer is on its own connection for longer than a moment. */
const isBare = (s) => s.state === 'connecting' && !s.since && !!s.reason

function words(s, place) {
  const own = 'This computer is on its own connection'
  switch (s?.state) {
    case undefined: return [vpn.hasEnded ? 'This page has ended' : vpn.refused ? 'The VPN is off' : 'One moment', '\u00a0']
    case 'on': return [`You are in ${place.name}`, '']
    case 'failed': return ['The VPN is off', own]
    case 'connecting':
      if (isBare(s)) return ['Not protected now', own]
      return [place ? `Going to ${place.name}` : 'One moment', s.since ? 'Until then nothing leaves your computer' : 'One moment']
  }
  return ['Where to?', 'Click a light and browse from there']
}

/** Everything is counted by 1024, as the free 2 GB are. */
function size(bytes) {
  if (!bytes) return '0 GB'
  const names = ['bytes', 'kB', 'MB', 'GB', 'TB']
  let i = 0
  while (bytes >= 1024 && i < 4) { bytes /= 1024; i++ }
  return `${+bytes.toFixed(bytes < 10 ? 2 : bytes < 100 ? 1 : 0)} ${names[i]}`
}

/** The last day that is paid, for the whole world the same. */
function lastDay(s) {
  const until = Date.parse(s?.paid_until ?? '')
  return until > Date.now() ? new Date(until - 1000).toLocaleDateString('en-GB', { day: 'numeric', month: 'long', timeZone: 'UTC' }) : ''
}

function showAmounts(s) {
  const day = lastDay(s), free = s?.free_bytes ?? 0, left = Math.max(0, free - (s?.used_bytes ?? 0))
  const [what, much] = day ? ['No limit', `Paid until ${day}`]
    : free ? ['Free this month', `${size(left)} of ${size(free)} left`] : ['2 GB free every month', '']
  for (const amount of document.querySelectorAll('.amount')) {
    text(amount.querySelector('[data-amount=what]'), what)
    text(amount.querySelector('[data-amount=much]'), much)
    const bar = amount.querySelector('.bar')
    bar.hidden = !!day || !free
    bar.firstElementChild.style.width = left ? `max(5px, ${100 * left / free}%)` : '0'
  }
}

function showTimer() {
  if (fresh()?.state !== 'on' && !$('safe').hidden) return show()
  const since = Date.parse(vpn.status?.since ?? '')
  if (vpn.status?.state !== 'on' || !since) return text($('timer'), '')
  const s = Math.max(0, Math.floor((Date.now() - since) / 1000)), two = (n) => String(n).padStart(2, '0')
  text($('timer'), (s < 3600 ? '' : Math.floor(s / 3600) + ':' + two(Math.floor(s / 60) % 60)) + (s < 3600 ? Math.floor(s / 60) : '') + ':' + two(s % 60))
}

function show() {
  const s = fresh(), place = now(), isOn = s?.state === 'on', isGoing = s?.state === 'connecting' || vpn.isAsking
  const [title, under] = words(s, place), code = vpn.refused || s?.reason || '', isClosed = isOn && !code && !!vpn.isClosed
  text($('title'), title)
  text($('under'), under)
  $('under').hidden = isOn
  $('safe').hidden = !isOn
  showTimer()
  const button = $('switch')
  button.setAttribute('aria-checked', isOn || s?.state === 'connecting')
  button.setAttribute('aria-disabled', !s || vpn.isAsking)
  button.classList.toggle('none', !s)
  button.hidden = $('choice').hidden = vpn.hasEnded
  button.classList.toggle('going', isGoing)
  showTrouble($('trouble'), troubleOf(code))
  $('sign-in').hidden = code !== 'sign_in'
  $('closed').hidden = !isClosed
  text($('said'), [title, isOn ? 'Protected' : under.trim(), ...troubleOf(code) ?? [], isClosed && 'Printers and disks here are closed'].filter(Boolean).join('. '))

  text($('choice-name'), place?.name ?? 'Choose a place')
  text($('choice-note'), !place ? '' : vpn.status?.place ? place.country : 'Suggested')
  $('choice-world').toggleAttribute('hidden', !!place)
  $('choice-flag').hidden = !place
  if (place) flag($('choice-flag'), place)
  showAmounts(vpn.status)
  showMonth(vpn.status)
  globe.aim({ places: vpn.places, chosen: place, here: vpn.here, isOn, isGoing })
}

function showMonth(s) {
  // An older service does not know of it.
  const isKnown = s?.devices !== undefined, count = s?.devices ?? 0, trouble = troubleOf(s?.month_reason), m = vpn.month
  const row = $('to-month')
  row.hidden = !isKnown
  row.className = 'line' + (count ? '' : trouble ? ' bad' : ' new')
  text($('month-what'), count ? 'Your month' : trouble ? trouble[0] : 'I have a month on another device')
  text($('month-much'), count ? `${count} of 5 devices` : '')

  showTrouble($('month-trouble'), m.full.length ? null : troubleOf(m.refused || (isKnown ? s.month_reason : vpn.refused)))
  $('mine').hidden = !count
  $('entry').hidden = !isKnown || !!count
  $('month-full').hidden = !!count || !m.full.length
  $('forget').hidden = !!count || s?.month_reason !== 'month_over'
  $('month').classList.toggle('asking', m.isAsking)
  $('use').setAttribute('aria-disabled', m.isAsking || !$('code').value.trim())
  text($('used-on'), `${count} of 5 devices`)
  $('unpaid').hidden = !!lastDay(s)
  if (count) $('code').value = '' // it counts here now, and nobody needs to read the code in this window
  const shown = JSON.stringify(m.full)
  if ($('devices').dataset.shown !== shown) {
    $('devices').dataset.shown = shown
    $('devices').replaceChildren(...m.full.map(device))
  }
}

const kinds = { iphone: 'iPhone', ipad: 'iPad', mac: 'Mac', windows: 'Windows', android: 'Android', linux: 'Linux' }

function device({ device: id, kind }) {
  // The first letters tell two iPhones apart: the iPhone app shows the same.
  const name = kinds[kind] ?? 'ioGrid', mark = String(id).slice(0, 4).toUpperCase(), line = document.createElement('li')
  const off = make('button', 'plain red small', 'Take off')
  off.setAttribute('aria-label', `Take off ${name} ${mark}`)
  off.addEventListener('click', () => enter(id))
  line.append(icon(['iphone', 'ipad', 'android'].includes(kind) ? 'phone' : 'computer'), make('span', '', name), make('span', 'mark', mark), off)
  return line
}

function make(kind, name, words) {
  const e = document.createElement(kind)
  e.className = name
  e.textContent = words
  return e
}

function icon(name) {
  const space = 'http://www.w3.org/2000/svg', svg = document.createElementNS(space, 'svg'), use = document.createElementNS(space, 'use')
  use.setAttribute('href', '#' + name)
  svg.append(use)
  return svg
}

// MARK: the list of the places

function list() {
  if ($('where').hidden) return
  const words = $('search').value.trim(), found = words ? search(vpn.places, words) : vpn.places
  const near = !words && suggested(vpn.places, vpn.here), all = []
  if (near) all.push(make('h2', '', 'Suggested'), row(near, near.isHub ? 'Nearest hub' : near.country))
  if (vpn.places.length) all.push(make('h2', '', words ? found.length ? 'Found' : 'Nothing found' : `All ${vpn.places.length} places`))
  all.push(...found.map((p) => row(p, p.city ? p.country : '')))
  const trouble = troubleOf(vpn.placesRefused)
  if (trouble) all.push(make('p', 'small', vpn.places.length ? `This is the list of the last time. ${trouble[0]}.` : `${trouble[0]}. ${trouble[1]}`))
  else if (!vpn.places.length) all.push(make('p', 'small', 'One moment'))
  // Whoever is in the list with the keys stays at the same line.
  const at = [...$('list').querySelectorAll('button')].indexOf(document.activeElement)
  $('list').replaceChildren(...all)
  if (at >= 0) $('list').querySelectorAll('button')[at]?.focus()
}

function row(place, note) {
  const button = make('button', 'row', ''), mark = make('span', 'flag', ''), two = make('span', 'two', '')
  flag(mark, place)
  mark.setAttribute('aria-hidden', 'true')
  two.append(make('b', '', place.name), ...note ? [make('span', '', note)] : [])
  button.append(mark, two)
  if (place.id === vpn.status?.place) {
    button.append(icon('tick'))
    button.setAttribute('aria-current', 'true')
  }
  button.addEventListener('click', () => pick(place))
  return button
}

function pick(place) {
  open('home')
  go(place)
}

// MARK: the pages, each with what opens it

const pages = { home: '', where: 'choice', month: 'to-month', earning: 'to-earning' }

function open(page) {
  const from = Object.keys(pages).find((id) => !$(id).hidden)
  for (const id in pages) $(id).hidden = id !== page
  globe.show(page === 'home' && !document.hidden)
  if (page === 'home') {
    $(pages[from]).focus({ preventScroll: true })
    return
  }
  if (page === 'earning') {
    earning.open()
    $('earning').querySelector('.back').focus()
    return
  }
  if (page === 'where') {
    $('search').value = ''
    list()
    findPlaces()
    $('search').focus()
    return
  }
  // Whoever opens this page hears nothing old, and who uses a month that is full.
  vpn.month = { isAsking: vpn.month.isAsking, refused: '', full: [] }
  $('leaving').hidden = true
  $('leave').hidden = false
  show()
  if (vpn.status?.month_reason === 'month_full') askMonth({ do: 'month' })
  ;($('entry').hidden ? $('month').querySelector('.back') : $('code')).focus()
}

const earning = new Earning(call)
const globe = new Globe($('globe'), (place) => { if (fresh() && !vpn.isAsking) go(place) })

$('switch').addEventListener('click', () => {
  if (!fresh() || vpn.isAsking) return
  if (vpn.status.state === 'on' || vpn.status.state === 'connecting') look({ do: 'off' })
  else go()
})
$('choice').addEventListener('click', () => open('where'))
$('to-month').addEventListener('click', () => open('month'))
$('to-earning').addEventListener('click', (e) => {
  if (!earning.isKnown) return // the website says how
  e.preventDefault()
  open('earning')
})
$('settings').addEventListener('click', () => call('settings', {}))
for (const back of document.querySelectorAll('.back')) back.addEventListener('click', () => open('home'))
$('search').addEventListener('input', () => { list(); $('list').scrollTop = 0 })
$('code').addEventListener('input', show)
$('entry').addEventListener('submit', (e) => { e.preventDefault(); enter() })
$('forget').addEventListener('click', () => askMonth({ do: 'month-off' }))
$('leave').addEventListener('click', () => leaving(true))
$('leave-no').addEventListener('click', () => leaving(false))
$('leave-yes').addEventListener('click', () => { leaving(false); askMonth({ do: 'month-off' }) })

function leaving(isSure) {
  $('leaving').hidden = !isSure
  $('leave').hidden = isSure
  $(isSure ? 'leave-no' : 'leave').focus()
}

// A window of its own has nothing to go back to, to save or to print. In a field one can paste.
addEventListener('contextmenu', (e) => { if (!(e.target instanceof HTMLInputElement)) e.preventDefault() })

addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && $('home').hidden) return open('home')
  if ($('where').hidden) return
  const rows = [...$('list').querySelectorAll('button')], at = rows.indexOf(document.activeElement)
  if (e.key === 'Enter' && document.activeElement === $('search') && $('search').value.trim()) rows[0]?.click()
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  e.preventDefault()
  const to = at + (e.key === 'ArrowDown' ? 1 : -1)
  if (at >= 0 && to < 0) $('search').focus()
  else rows[Math.min(Math.max(to, 0), rows.length - 1)]?.focus()
})

/** Nobody asks while nobody looks. A word now and then says that this page is still there, but not for days. */
let hiddenSince = Date.now()
setInterval(() => { if (document.hidden && Date.now() - hiddenSince < 3600e3) askOn({ do: 'status' }) }, 25000)
document.addEventListener('visibilitychange', () => {
  globe.show(!document.hidden && !$('home').hidden)
  hiddenSince = Date.now()
  if (document.hidden) return clearTimeout(next)
  show() // without what has become old meanwhile
  look()
  if (!$('earning').hidden) earning.look()
})
setInterval(showTimer, 1000)

globe.show(!document.hidden)
call('here').then((at) => {
  if (at?.north !== undefined) vpn.here = at
  show()
})
look()
// No part of the page has one of these names: the browser would go there by itself and take the keys away.
if (location.hash === '#places') open('where')
else findPlaces()
if (location.hash === '#earn') open('earning')
else earning.look()

// A browser window without tabs is as large as the page needs (Width and Height in app.go).
if (!matchMedia('(display-mode: browser)').matches) resizeTo(320 + outerWidth - innerWidth, 620 + outerHeight - innerHeight)
