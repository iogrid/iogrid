// The panel of the VPN. It shows what the service says and never what was clicked, in the words of the panel on the Mac
// (installer/macos/statusbar). What is said is docs/contracts/vpn-computer-v1.md.

import { $, text, showTrouble } from './dom.js'
import { Earning } from './earning.js'
import { Globe } from './globe.js'
import { flag, placeOf, search, suggested } from './places.js'

const troubles = {
  nobody_there: ['Nobody is there right now', 'The computer in this place is switched off. Pick another one.'],
  no_answer: ['This place does not answer', 'Pick another place, or try once more.'],
  stopped: ['We have stopped your VPN', 'Questions? Write to support@iogrid.org.'],
  many_new: ['Many are joining right now', 'Try again in a few minutes, or from another network.'],
  offline: ['You are offline', 'Look at your network, then try again.'],
  service_down: ['ioGrid does not answer', 'Try again in a minute.'],
  no_way_beside: ['The VPN cannot protect this computer', 'Another VPN or a firewall is in the way. Switch it off, then try again.'],
  sign_in: ['This network wants a sign-in first', 'Sign in on its page, as in a hotel. After that the VPN goes on by itself.'],
  other_person: ['Another person sat down at this computer', 'So the VPN has gone off. Switch it on if you want it.'],
  interrupted: ['The VPN has stopped by itself', 'You are on your own connection now. Switch it on again.'],
  not_allowed: ['Somebody else sits at this computer', 'Only the person at the screen can switch the VPN.'],
  in_use: ['Somebody else uses the VPN of this computer now', ''],
  // About the account. The first one stands in large letters.
  balance_empty: ['Your GRID is used up', ''],
  account_frozen: ['We have stopped your account', 'Questions? Write to support@iogrid.org.'],
  signed_out: ['Sign in to use the VPN', ''],
  month_ended: ['Your paid month is over', ''],
  // Two of ours: the service does not answer, and the program that has shown this page does not either.
  silent: ['The VPN does not run', 'It starts again by itself. If it stays so, restart the computer.'],
  gone: ['Open “ioGrid VPN” again', 'It is in the list of your programs. The VPN stays as it is.'],
}
/** Our server says some things in a sentence of its own. */
const troubleOf = (code) => !code ? null : code.includes(' ') ? [code, ''] : troubles[code] ?? ['That did not work', 'Try once more. If it stays so, restart the computer.']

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
  account: null, // who is signed in, and how far somebody is who signs in (account.go). null: not known yet
  isSigning: false, // an address or a code is under way
  isOut: false, // the service has no key for anybody
  wanted: null, // the place that somebody has picked before the sign-in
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
    if ((order?.code || order?.email) && seal) {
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
const ask = async (order) => await call('ask', order) ?? { error: 'lost' }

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
  $('email').value = $('digits').value = ''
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
  await who()
  if (mine !== round) return // somebody has given an order since
  vpn.isAsking = false
  take(answer)
  show()
  lookAtBalance()
  lookBeside()
  if (!document.hidden) next = setTimeout(look, 1000 * (vpn.status?.state === 'connecting' ? 0.5 : vpn.status ? 1.5 : 2))
}

function take(answer) {
  if (answer.other === 'sits') answer = { error: 'not_allowed' } // an administrator hears it so, everybody else is refused
  if (!answer.error) {
    silentSince = 0
    vpn.status = answer.state ? answer : null
    vpn.heard = Date.now()
    vpn.refused = answer.state ? '' : 'broken'
    vpn.isOut = answer.signed_in === false && !answer.paid_until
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

// MARK: signing in

/** Nobody is signed in here. It stays so while the service starts again, and nobody loses what he has typed. */
const hasToSignIn = () => vpn.isOut && !vpn.refused && !vpn.hasEnded && !!vpn.account?.step && vpn.account.step !== 'in'

/** Two people have a screen each, and the other one's key is here. What the status says is of their VPN then. */
const isOfOthers = () => vpn.status?.other === 'uses'

/** And this one is signed in, so a press takes it. */
const isUsed = () => isOfOthers() && !hasToSignIn() && vpn.account?.step === 'in'

let turn = 0

/** How it is with the account, also after an order. An answer that an order has overtaken is an old one. */
async function who(order) {
  const mine = order ? ++turn : turn
  const at = await call('account', order)
  if (!at || mine !== turn) return at
  if (order) turn++
  vpn.account = at
  return at
}

async function sign(order) {
  if (vpn.isSigning) return
  vpn.isSigning = true
  show()
  // The address and the code go only where the right answer has come from this very moment.
  const at = await call('account') && await who(order)
  vpn.isSigning = false
  if (!at && vpn.account) vpn.account = { ...vpn.account, wrong: 'That did not work. Try again in a minute.' }
  show()
  look()
  return vpn.account
}

async function sendCode(email) {
  if (!email.trim() || vpn.isSigning) return
  const at = await sign({ do: 'code', email: email.trim() })
  return !at?.wrong
}

async function useCode() {
  const code = digits()
  if (code.length < 6 || vpn.isSigning) return
  await sign({ do: 'use', code })
  $('digits').value = ''
  show()
}

async function sendAgain() {
  if ($('again').getAttribute('aria-disabled') === 'true' || !await sendCode(vpn.account.email)) return
  isSent = true
  show()
  setTimeout(() => { isSent = false; show() }, 20000)
}
let isSent = false

const digits = () => $('digits').value.replace(/[^0-9]/g, '').slice(0, 6)

/** The service says it while the VPN is on. At other times our server is asked, and often only until the first GRID is there. */
let balanceAt = 0
async function lookAtBalance() {
  const a = vpn.account
  if (a?.step !== 'in' || vpn.isSigning || Date.now() - balanceAt < (a.gift_waiting || !a.available ? 30e3 : 600e3)) return
  balanceAt = Date.now()
  if (await who({ do: 'look' })) show()
}

/** "1600000000" is "1.6": thousand-millionths of a GRID. Rounded down, so that nobody reads more than there is. */
const gridText = (amount) => amount ? String(Math.floor(Math.max(0, +amount) / 1e7) / 100) : ''

function go(place = now()) {
  vpn.wanted = null
  return look(place ? { do: 'on', place: place.id } : { do: 'on' })
}

/** A click on a light of the globe, or on a place in the list. */
function goOrKeep(place) {
  if (!hasToSignIn() && !isOfOthers()) return go(place)
  vpn.wanted = place
  show()
}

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

// MARK: showing

/** The last answer, while it is one of now. Whoever reads "Protected" relies on it. */
const fresh = () => Math.abs(Date.now() - vpn.heard) < 5000 ? vpn.status : null

/** The place of the service, or for somebody who has not chosen yet the one that it would take. */
const chosen = () => isOfOthers() ? '' : vpn.status?.place
const now = () => vpn.wanted ?? (chosen() ? placeOf(chosen()) : suggested(vpn.places, vpn.here))

/** Connecting, and until then this computer is on its own connection for longer than a moment. */
const isBare = (s) => s.state === 'connecting' && !s.since && !!s.reason

function words(s, place) {
  const own = 'This computer is on its own connection'
  if (hasToSignIn()) return vpn.account.step === 'code' ? ['Enter the code', vpn.account.email] : ['Sign in', '']
  if (s && isOfOthers()) return [troubles.in_use[0], '']
  if (s?.reason === 'balance_empty') return [troubles.balance_empty[0], own]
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

function showTimer() {
  if (fresh()?.state !== 'on' && !$('safe').hidden) return show()
  if ($('safe').hidden) return text($('timer'), '')
  const since = Date.parse(vpn.status?.since ?? '')
  if (vpn.status?.state !== 'on' || !since) return text($('timer'), '')
  const s = Math.max(0, Math.floor((Date.now() - since) / 1000)), two = (n) => String(n).padStart(2, '0')
  text($('timer'), (s < 3600 ? '' : Math.floor(s / 3600) + ':' + two(Math.floor(s / 60) % 60)) + (s < 3600 ? Math.floor(s / 60) : '') + ':' + two(s % 60))
}

function show() {
  const s = fresh(), place = now(), state = isOfOthers() ? '' : s?.state, isOn = state === 'on', isGoing = state === 'connecting' || vpn.isAsking
  const [title, under] = words(s, place), isOut = hasToSignIn(), code = isOut ? '' : why(s), isClosed = isOn && !code && !!vpn.isClosed
  text($('title'), title)
  text($('under'), under)
  $('under').hidden = isOn || !under
  $('safe').hidden = !isOn
  showTimer()
  const button = $('switch')
  button.setAttribute('aria-checked', isOn || state === 'connecting')
  button.setAttribute('aria-disabled', !s || vpn.isAsking)
  button.classList.toggle('none', !s)
  $('choice').hidden = vpn.hasEnded
  button.hidden = vpn.hasEnded || isOut || isOfOthers()
  button.classList.toggle('going', isGoing)
  showTrouble($('trouble'), troubleOf(code))
  $('sign-in').hidden = code !== 'sign_in'
  $('closed').hidden = !isClosed
  text($('said'), [title, isOn ? 'Protected' : under.trim(), ...troubleOf(code) ?? [], isOut && vpn.isSigning && 'One moment', isClosed && 'Printers and disks here are closed'].filter(Boolean).join('. '))

  text($('choice-name'), place?.name ?? 'Choose a place')
  text($('choice-note'), !place ? '' : vpn.wanted || chosen() ? place.country : 'Suggested')
  $('choice-world').toggleAttribute('hidden', !!place)
  $('choice-flag').hidden = !place
  if (place) flag($('choice-flag'), place)
  showSignIn(isOut)
  showAccount()
  globe.aim({ places: vpn.places, chosen: place, here: vpn.here, isOn, isGoing })
}

/** Why the VPN is off, or what is with the account. What already stands in large letters is not said twice. */
function why(s) {
  const a = vpn.account?.step === 'in' ? vpn.account : null, code = vpn.refused || !isOfOthers() && s?.reason || ''
  if (code === 'balance_empty') return ''
  // Who is signed in gets a new key, and hears only why there is none.
  return a && (!code || code === 'signed_out' || code === 'month_ended') ? a.problem : code
}

let shownStep // undefined: nothing is known yet

function showSignIn(isOut) {
  const a = vpn.account, step = isOut ? a.step : isUsed() ? 'take' : '', isBusy = vpn.isSigning
  // Why it asks: nobody has signed in yet, or the month is over. Who has begun already needs no reason.
  const reason = isOfOthers() ? 'in_use' : ['signed_out', 'month_ended'].find((code) => code === vpn.status?.reason)
  const wrong = !isOut || isBusy ? '' : a.wrong || (step === 'email' && reason ? troubles[reason][0] + '.' : '')
  $('home').classList.toggle('signing', isOut || step === 'take')
  $('enter-email').hidden = step !== 'email'
  $('enter-code').hidden = step !== 'code'
  text($('wrong'), isBusy ? '' : wrong)
  $('wrong').classList.toggle('calm', !a?.wrong)
  $('wrong').hidden = !isOut
  $('take').hidden = step !== 'take'
  $('take').setAttribute('aria-disabled', isBusy)
  text($('take'), isBusy ? 'One moment' : 'Use it yourself')
  for (const field of [$('email'), $('digits')]) field.setAttribute('aria-invalid', !!wrong && !!a.wrong)
  $('send').setAttribute('aria-disabled', isBusy || !$('email').value.trim())
  text($('send'), isBusy ? 'One moment' : 'Continue')
  const typed = digits(), boxes = document.querySelectorAll('.six i')
  if ($('digits').value !== typed) $('digits').value = typed
  boxes.forEach((box, i) => {
    text(box, typed[i] ?? '')
    box.classList.toggle('next', i === Math.min(typed.length, 5))
  })
  text($('again'), isSent ? 'Sent' : 'Send again')
  $('again').setAttribute('aria-disabled', isSent || isBusy)
  $('change').setAttribute('aria-disabled', isBusy)
  if (step === shownStep || !vpn.heard) return
  // Who signs in types at once, and then has the switch under the same key. Nobody takes the VPN with a key that was for
  // something else.
  const before = shownStep
  shownStep = step
  if ($('home').hidden || step === 'take' && !before) return
  if (step) $({ email: 'email', code: 'digits', take: 'take' }[step]).focus({ preventScroll: true })
  else if (before) $('switch').focus({ preventScroll: true })
}

function showAccount() {
  const s = vpn.status, a = vpn.account?.step === 'in' ? vpn.account : null, isIn = !!a || !!s?.signed_in
  const amount = gridText(a ? a.available : s?.available), note = a?.gift_waiting ? 'More is on the way' : ''
  // While a month from before the accounts goes on there is nothing to say about one.
  const row = $('to-account')
  row.hidden = vpn.hasEnded || !isIn || !amount
  text(row.querySelector('b'), `${amount} GRID`)
  text(row.querySelector('.more'), note)
  text($('grid'), amount ? `${amount} GRID` : 'GRID')
  text($('grid-note'), note || (amount ? 'left' : '\u00a0'))
  $('whom').hidden = !a
  text($('whom').lastElementChild, a?.email ?? '')
  $('account').classList.toggle('asking', vpn.isSigning)
  text($('stays'), a && !vpn.isSigning ? a.wrong : '')
  $('stays').hidden = !$('stays').textContent
  $('goes-off').hidden = isOfOthers()
  if (hasToSignIn() && !$('account').hidden) open('home')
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
  if (place.id === chosen()) {
    button.append(icon('tick'))
    button.setAttribute('aria-current', 'true')
  }
  button.addEventListener('click', () => pick(place))
  return button
}

function pick(place) {
  open('home')
  goOrKeep(place)
}

// MARK: the pages, each with what opens it

const pages = { home: '', where: 'choice', account: 'to-account', earning: 'to-earning' }

function open(page) {
  const from = Object.keys(pages).find((id) => !$(id).hidden)
  for (const id in pages) $(id).hidden = id !== page
  globe.show(page === 'home' && !document.hidden)
  if (page === 'home') {
    const way = hasToSignIn() && from === 'account' ? $('email') : $(pages[from])
    way.focus({ preventScroll: true })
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
  leaving(false)
  balanceAt = 0
  show()
  lookAtBalance()
  $('account').querySelector('.back').focus()
}

const earning = new Earning(call)
const globe = new Globe($('globe'), (place) => { if (fresh() && !vpn.isAsking) goOrKeep(place) })

$('switch').addEventListener('click', () => {
  if (!fresh() || vpn.isAsking) return
  if (vpn.status.state === 'on' || vpn.status.state === 'connecting') look({ do: 'off' })
  else go()
})
$('choice').addEventListener('click', () => open('where'))
$('to-account').addEventListener('click', () => open('account'))
$('to-earning').addEventListener('click', (e) => {
  if (!earning.isKnown) return // the website says how
  e.preventDefault()
  open('earning')
})
$('settings').addEventListener('click', () => call('settings', {}))
for (const back of document.querySelectorAll('.back')) back.addEventListener('click', () => open('home'))
$('search').addEventListener('input', () => { list(); $('list').scrollTop = 0 })
$('email').addEventListener('input', show)
$('enter-email').addEventListener('submit', (e) => { e.preventDefault(); sendCode($('email').value) })
$('digits').addEventListener('input', () => { show(); useCode() })
$('enter-code').addEventListener('submit', (e) => { e.preventDefault(); useCode() })
$('again').addEventListener('click', sendAgain)
$('change').addEventListener('click', () => { if (!vpn.isSigning) sign({ do: 'change' }) })
$('take').addEventListener('click', () => sign({ do: 'take' }))
$('leave').addEventListener('click', () => { leaving(true); $('leave-no').focus() })
$('leave-no').addEventListener('click', () => { leaving(false); $('leave').focus() })
$('leave-yes').addEventListener('click', () => { leaving(false); $('leave').focus(); sign({ do: 'sign-out' }) })

function leaving(isSure) {
  $('leaving').hidden = !isSure
  $('leave').hidden = isSure
}

// A window of its own has nothing to go back to, to save or to print. In a field one can paste.
addEventListener('contextmenu', (e) => { if (!(e.target instanceof HTMLInputElement)) e.preventDefault() })

addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && $('home').hidden) return open('home')
  if ($('where').hidden) return
  const rows = [...$('list').querySelectorAll('button')], at = rows.indexOf(document.activeElement)
  if (e.key === 'Enter' && document.activeElement === $('search') && $('search').value.trim()) {
    e.preventDefault() // else the same stroke presses the button that has the keys now, and the list is open again
    rows[0]?.click()
  }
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
  balanceAt = 0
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
