// For TestTheMonthInThePanel (../computer/panel_test.go): node month.mjs <address of the panel> <code of a month>
// The page is in a window without a port, as on Windows, and the service behind it is the real one. Five others use the month.
import { mkdirSync } from 'node:fs'
import { chromium } from 'playwright'

const [, , panel, code] = process.argv, here = 'https://iogrid-vpn.invalid'
let wrong = 0
const check = (name, is, ...more) => {
  if (!is) wrong++
  console.log(is ? 'ok    ' : 'WRONG ', `month: ${name}`, ...(is ? [] : more))
}

const browser = await chromium.launch()
const page = await (await browser.newContext({ viewport: { width: 320, height: 620 }, deviceScaleFactor: 2, reducedMotion: 'reduce' })).newPage()
await page.route(here + '/**', async (route) => route.fulfill({ response: await route.fetch({ url: panel + new URL(route.request().url()).pathname }) }))
mkdirSync('pictures', { recursive: true })
const see = async (name, selector) => {
  const is = await page.waitForSelector(selector, { timeout: 10000 }).catch(() => null)
  check(name, !!is, await page.locator('body').innerText())
  await page.screenshot({ path: `pictures/real-month-${wrong ? 'wrong' : selector.replace(/[^a-z-]/g, '')}.png` })
}
const words = (selector) => page.locator(selector).innerText()

await page.goto(here)
await see('somebody with a month on another device finds where to use it', '#to-month:visible')
check('  in these words', (await words('#to-month')).includes('I have a month on another device'), await words('#to-month'))
await page.click('#to-month')
await page.fill('#code', code.toLowerCase().replace(/(.{4})(?=.)/g, '$1 ')) // as somebody types it
await page.click('#use')
await see('five use it already', '#month-full:visible')
check('  all five are there, and it says what each is', await page.locator('#devices li').count() === 5 && (await words('#devices')).includes('iPhone'), await words('#devices'))
await page.locator('#devices button').nth(2).click()
await see('one goes off, and the month is here', '#mine:visible')
check('  on five devices', await words('#used-on') === '5 of 5 devices', await words('#used-on'))
check('  without a limit, until its last day', /No limit\s+Paid until 31 January/.test(await words('#mine')), await words('#mine'))
check('  and nobody can read the code there', await page.inputValue('#code') === '')
await page.reload()
await page.waitForFunction(() => document.getElementById('month-what').textContent === 'Your month')
check('the next time it is still here', (await words('#to-month')).includes('5 of 5 devices'), await words('#to-month'))
await page.click('#to-month')
await page.click('#leave')
await page.click('#leave-yes')
await see('this computer goes off it again', '#entry:visible')
await page.click('#month .back')
check('  and has its free amount', (await words('#home')).includes('2 GB of 2 GB left'), await words('#home'))
await browser.close()
process.exit(wrong ? 1 : 0)
