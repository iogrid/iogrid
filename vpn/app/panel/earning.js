// The page "Earn with this computer". It shows what iogridd says at this moment and never what was clicked. What is said is
// docs/contracts/earn-computer-v1.md.

import { $, text, showTrouble } from './dom.js'

const troubles = {
  coming: ['This is not open yet', 'Customers cannot order it. Nothing has changed.'],
  offline: ['ioGrid cannot be reached', 'Look at your network, then try again.'],
  busy: ['Something else is being installed', 'Try again when that is done.'],
  no_room: ['There is not enough free space', 'This part needs about 500 MB.'],
  not_here: ['This system cannot have these parts', 'They need Debian, Ubuntu, Fedora or a system of their kind.'],
  other_iogrid: ['ioGrid earns here in another way already', 'It stays as it is. You switch it on your page.'],
  not_allowed: ['Nothing has changed', 'Only an administrator of this computer can do that.'],
  not_signed: ['Nothing was installed', 'What came from the network does not carry our signature.'],
  no_dialog: ['This desktop cannot ask for the administrator', 'In a terminal: sudo iogrid-vpn earn programs on'],
}
const troubleOf = (code) => code ? troubles[code] ?? ['That did not work', 'Try once more. If it stays so, restart the computer.'] : null

const states = {
  off: 'Off',
  starting: 'One moment',
  needs_account: 'Not on yet',
  waits: 'On, and takes nothing now',
  on: 'On',
  broken: 'Does not run',
  unknown: 'One moment',
}

const steps = {
  ask: 'Your system asks for the administrator',
  wait: 'Something else is being installed. This goes on after it',
  list: 'Looking what is needed',
  fetch: 'Fetching',
  install: 'Installing',
  start: 'Starting',
  remove: 'Taking away',
}

/** iogridd says what is wrong in the middle of a sentence. */
const sentence = (words) => words && words[0].toUpperCase() + words.slice(1).replace(/\.?$/, '.')

/** So old an answer may be. Whoever reads "On" relies on it. */
const FRESH = 5000

export class Earning {
  #call
  #now = null // the last answer
  #heard = 0 // when that was
  #last = null // what iogridd has said before it began to start again
  #sure = '' // the part to add, or "remove", while the person is asked whether he wants it
  #isAsking = false
  #round = 0
  #next = 0

  /** `call` asks our program, and answers null when it did not. */
  constructor(call) {
    this.#call = call
    for (const box of document.querySelectorAll('.part')) box.querySelector('.switch').addEventListener('click', () => this.#press(box.dataset.part))
    const on = (id, f) => $(id).addEventListener('click', f)
    on('add', () => this.#say({ part: this.#sure, on: true }))
    on('add-no', () => this.#ask(''))
    on('connect', () => this.#say({ connect: true }))
    on('take-away', () => this.#ask('remove'))
    on('take-yes', () => this.#say({ remove: true }))
    on('take-no', () => this.#ask(''))
  }

  /** Whether our program knows of parts at all. Else the website says how one earns. */
  get isKnown() { return !!this.#now }

  open() {
    this.#sure = ''
    this.look()
  }

  /** One question, and then one after the other for as long as the page is open. */
  async look(order) {
    clearTimeout(this.#next)
    const mine = ++this.#round
    this.#isAsking = !!order
    this.#show()
    const late = setTimeout(() => this.#show(), FRESH)
    const answer = await this.#call('earn', order)
    clearTimeout(late)
    if (mine !== this.#round) return // the person has said something since
    this.#isAsking = false
    if (answer?.offers) {
      this.#now = answer
      this.#last = answer.modules ?? (answer.awaited ? this.#last : null)
      this.#heard = Date.now()
    }
    this.#show()
    if (!$('earning').hidden && !document.hidden) this.#next = setTimeout(() => this.look(), answer?.work ? 500 : 1500)
  }

  #say(order) {
    this.#sure = ''
    this.look(order)
  }

  #ask(what) {
    const before = this.#sure
    this.#sure = what
    this.#show()
    const to = { remove: 'take-no', '': before === 'remove' ? 'take-away' : '' }[what] ?? 'add'
    if (to) $(to).focus()
  }

  #press(part) {
    if (!this.#isFree()) return
    const isOff = this.#part(part).state === 'off'
    if (isOff && !this.#now.ready.includes(part)) this.#ask(this.#sure === part ? '' : part)
    else this.#say({ part, on: isOff })
  }

  #isFresh() { return !!this.#now && Date.now() - this.#heard < FRESH }
  #isFree() { return this.#isFresh() && !this.#isAsking && !this.#now.work && !this.#now.awaited }
  /** What our service does not call open cannot be switched on, and only what is off is not there yet. */
  #isComing({ id, state }) { return state === 'off' && this.#now.work?.part !== id && !this.#now.open?.includes(id) }

  #part(id) {
    if (!this.#isFresh()) return { id, state: 'unknown' }
    const part = this.#last?.parts.find((p) => p.id === id) ?? { id, state: 'off' }
    // It starts again after an "off" too, and what was off does not come on then.
    return this.#now.awaited && !(this.#last && part.state === 'off') ? { id, state: 'starting' } : part
  }

  #show() {
    if (!this.#now) return
    const { can, why, offers, open, modules, work, trouble, removable } = this.#now, isFree = this.#isFree()
    const parts = offers.map((id) => this.#part(id)), isOff = parts.every((p) => p.state === 'off')
    const said = [], holder = document.activeElement // a button that goes loses the keys at once

    for (const box of document.querySelectorAll('.part')) {
      const part = parts.find((p) => p.id === box.dataset.part)
      box.hidden = !part
      if (!part) continue
      const { state, words, cards = [] } = part, button = box.querySelector('.switch'), isHere = work?.part === part.id, isComing = this.#isComing(part)
      // An answer that is too old shows no switch that was not there before.
      if (state !== 'unknown') button.hidden = isComing
      box.querySelector('.closed').hidden = !open || open.includes(part.id)
      box.querySelector('.open').hidden = !open?.includes(part.id)
      button.setAttribute('aria-checked', ['on', 'waits', 'broken'].includes(state))
      button.setAttribute('aria-disabled', !isFree)
      button.classList.toggle('none', state === 'unknown')
      // Between off and on until it really runs, also with a state that only a later iogridd knows.
      button.classList.toggle('half', isHere || !['off', 'unknown', 'on', 'waits'].includes(state))
      button.classList.toggle('going', isHere || this.#isAsking || state === 'starting')
      const how = isComing && open ? 'Coming: customers cannot order this yet' : isHere || isComing ? 'One moment' : [states[state] ?? 'One moment', state !== 'broken' && words].filter(Boolean).join(': ')
      text(box.querySelector('.how'), how)
      box.querySelector('.how').classList.toggle('red', state === 'broken')
      text(box.querySelector('.cards'), cards.map((c) => c.cannot ? `${c.name}: ${c.cannot}` : c.name).join(', '))
      box.querySelector('.cards').parentElement.hidden = !cards.length
      said.push(how)
    }
    const first = $('earning').querySelector('.part:not([hidden]) .switch:not([hidden])')
    $('earn-intro').hidden = !can || !open
    text($('earn-intro'), first ? 'Turn on a part, and this application gets it. Your VPN stays as it is.'
      : 'This is what comes. There is nothing to switch on yet, and your VPN stays as it is.')

    const broken = parts.find((p) => p.state === 'broken')
    showTrouble($('earn-trouble'), work ? null : troubleOf(can ? trouble : why) ?? (broken && ['This part does not run', `${sentence(broken.words)}${open?.includes(broken.id) ? ' Switch it off and on again.' : ''}`]))
    $('earn-other').hidden = can || why !== 'other_iogrid'
    $('earn-elsewhere').hidden = can || why !== 'not_here'

    $('adding').hidden = !isFree || !offers.includes(this.#sure) || !open?.includes(this.#sure)
    $('work').hidden = !work
    if (work) {
      const what = steps[work.step] ?? 'One moment', isCounted = work.percent > 0
      text($('work-what'), what)
      text($('work-much'), isCounted ? `${work.percent}%` : '')
      const bar = $('work').querySelector('.bar')
      bar.firstElementChild.style.width = `${work.percent}%`
      if (isCounted) bar.setAttribute('aria-valuenow', work.percent)
      else bar.removeAttribute('aria-valuenow')
      said.push(what)
    }

    const isStep = !work && !!modules?.mine && parts.some((p) => p.state === 'needs_account')
    $('one-step').hidden = !isStep
    if (isStep) said.push('One step is left')
    $('whose').hidden = !modules?.connected || !modules.account
    text($('whose').lastElementChild, modules?.account ?? '')
    $('not-mine').hidden = !modules || modules.mine

    const isTakeable = removable && isFree && isOff
    $('take-away').hidden = !isTakeable || this.#sure === 'remove'
    $('taking').hidden = !isTakeable || this.#sure !== 'remove'
    $('on-a-mac').hidden = !can

    text($('earn-said'), said.join('. '))
    // Whoever is here with the keys does not lose the place when a button goes.
    if (holder.closest('#earning [hidden]')) (first ?? $('earning').querySelector('.back')).focus()
  }
}
