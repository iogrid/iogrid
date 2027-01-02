// For TestSomebodyElseHasThePort (walk_linux_test.go): node stranger.mjs <case> <address that opens once> <address of the test>
// The page shows "Protected", or somebody signs in. Then its program ends, and somebody else answers at its port that the
// VPN is on.
import { chromium } from 'playwright'

const [, , what, address, test] = process.argv, code = '123456', email = 'somebody@example.org'
let wrong = 0
const check = (name, is, ...more) => {
  if (!is) wrong++
  console.log(is ? 'ok    ' : 'WRONG ', `${what}: ${name}`, ...(is ? [] : more))
}
const pause = (seconds) => new Promise((done) => setTimeout(done, seconds * 1000))
const heard = async () => (await fetch(test + '/heard')).json()

const browser = await chromium.launch()
const page = await (await browser.newContext({ viewport: { width: 320, height: 620 } })).newPage()
const says = () => page.evaluate(() => ({
  title: document.getElementById('title').textContent,
  isProtected: !document.getElementById('safe').hidden,
  earns: document.querySelector('.part .switch').getAttribute('aria-checked') === 'true',
}))
/** As when the person goes to another window, and when they come back. What it says then, before anything else happens. */
const hide = (isHidden) => page.evaluate((isHidden) => {
  Object.defineProperty(document, 'hidden', { value: isHidden, configurable: true })
  document.dispatchEvent(new Event('visibilitychange'))
  return !document.getElementById('safe').hidden
}, isHidden)

await page.goto(address)
const reads = (title) => page.waitForFunction((title) => document.getElementById('title').textContent === title, title)
if (what === 'digits' || what === 'under-way') {
  await reads('Sign in')
  await page.fill('#email', email)
  await page.click('#send')
  await reads('Enter the code')
  await page.fill('#digits', code.slice(0, 5))
} else {
  await reads('You are in London')
  check('first it is protected', (await says()).isProtected)
}
if (what === 'earning') await page.click('#to-earning')
if (what === 'under-way') { // the program ends by itself, with the order in its hands
  await page.fill('#digits', code)
} else {
  if (what === 'hidden') await hide(true)
  await fetch(test + '/end')
}
if (what === 'digits') await page.fill('#digits', code)
if (what === 'hidden') {
  await pause(6)
  check('who comes back to it reads nothing old', !await hide(false))
}
const from = Date.now(), last = {}
// A stranger who says nothing is found out when the last answer is 5 seconds old, and has lost after 45.
const [old, over] = what === 'mute' ? [7, 50] : [2.5, 14]
while (Date.now() - from < over * 1000) {
  Object.assign(last, await says())
  if (last.isProtected) last.protectedFor = (Date.now() - from) / 1000
  if (last.earns) last.hasEarned = true
  await pause(0.1)
}
check('"Protected" goes away', !(last.protectedFor > old), last)
check('nobody else says what earns here', !last.hasEarned)
check('it says that it has ended', last.title === 'This page has ended', last)

const then = await heard()
check('the stranger was there', then.length > 0 || what === 'late')
check('no code and no address goes to them', !then.some((line) => line.includes(code) || line.includes(email)), then)
if (what === 'under-way') check('the browser has sent them the order', then.some((line) => line.startsWith('POST /account ') && !line.includes('"do"')), then)
await hide(true)
await pause(27) // it says a word each 25 seconds while nobody looks
const back = await hide(false)
await pause(2)
check('it stays so for who comes back', !back && (await says()).title === 'This page has ended', await says())
const now = await heard()
check('and it asks nobody any more', now.length === then.length, now.slice(then.length))
await browser.close()
process.exit(wrong ? 1 : 0)
