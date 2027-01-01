// The earth at night, as the panel of the Mac shows it (installer/macos/statusbar, Globe.swift): it turns to the place,
// lights up and draws the way. Every light is a place where one can go out. land.bin is the file of the iPhone app.

const rad = Math.PI / 180
const between = (low, x, high) => Math.max(low, Math.min(high, x))

function onEarth({ north, east }) {
  const a = north * rad, b = east * rad
  return [Math.cos(a) * Math.cos(b), Math.cos(a) * Math.sin(b), Math.sin(a)]
}

const names = ['night', 'dusk', 'sun', 'lamp', 'lamp-light', 'ice', 'spark', 'earth-near', 'earth-far']

/** The colours of panel.css as [red, green, blue]. */
function colours() {
  const all = getComputedStyle(document.documentElement)
  return Object.fromEntries(names.map((name) => {
    const hex = parseInt(all.getPropertyValue('--' + name).trim().slice(1), 16)
    return [name, [hex >> 16, hex >> 8 & 255, hex & 255]]
  }))
}

const ink = ([r, g, b], a = 1) => `rgba(${r},${g},${b},${a})`

export class Globe {
  places = []
  chosen = null
  here = null
  isOn = false
  isGoing = false

  #land = []
  #now = 0
  #turn = [0.4, 0.3] // the middle of the picture, in radians
  #speed = [0, 0]
  #warmth = 0
  #way = 0 // how much of the way is drawn
  #sparks = 0
  #frame = 0
  #isShown = false
  #isQuiet = false // everything is where it ends

  constructor(canvas, pick) {
    this.canvas = canvas
    this.context = canvas.getContext('2d')
    this.look = colours()
    this.still = matchMedia('(prefers-reduced-motion: reduce)')
    this.still.addEventListener('change', () => this.wake())
    matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => { this.look = colours(); this.wake() })
    new ResizeObserver(() => this.wake()).observe(canvas)
    addEventListener('focus', () => this.wake())
    canvas.addEventListener('click', (e) => { const p = this.#at(e); if (p) pick(p) })
    canvas.addEventListener('mousemove', (e) => {
      const p = this.#at(e)
      canvas.style.cursor = p ? 'pointer' : ''
      canvas.title = p ? p.name : ''
    })
    fetch('land.bin').then((r) => r.arrayBuffer()).then((bytes) => {
      const all = new DataView(bytes)
      for (let i = 0; i + 3 < all.byteLength; i += 4) {
        this.#land.push(onEarth({ north: all.getInt16(i, true) / 100, east: all.getInt16(i + 2, true) / 100 }))
      }
      this.wake()
    }).catch(() => {}) // without the land it is still a globe
  }

  /** What it shows from now on. */
  aim(what) {
    if (what.chosen?.id !== this.chosen?.id) this.#way = 0
    Object.assign(this, what)
    this.wake()
  }

  /** Nothing turns while nobody looks. */
  show(isShown) {
    this.#isShown = isShown
    this.wake()
  }

  wake() {
    this.#isQuiet = false
    if (this.#isShown && !this.#frame) this.#frame = requestAnimationFrame((t) => this.#draw(t))
  }

  #draw(time) {
    this.#frame = 0
    if (!this.#isShown) return
    const t = time / 1000
    if (t - this.#now > 1 / 32) this.#picture(t) // thirty of them in a second are enough
    // In a window that stands beside the one somebody works in, it stands still too.
    if (!this.#isQuiet || !this.still.matches && document.hasFocus()) this.#frame = requestAnimationFrame((next) => this.#draw(next))
  }

  #picture(t) {
    const atOnce = this.still.matches
    const dt = Math.min(0.05, Math.max(0, t - this.#now))
    this.#now = t
    const gap = this.#step(dt, atOnce)
    const ratio = Math.min(2, devicePixelRatio || 1)
    const { clientWidth: w, clientHeight: h } = this.canvas
    if (!w || !h) return
    if (this.canvas.width !== Math.round(w * ratio) || this.canvas.height !== Math.round(h * ratio)) {
      this.canvas.width = Math.round(w * ratio)
      this.canvas.height = Math.round(h * ratio)
    }
    this.context.setTransform(ratio, 0, 0, ratio, 0, 0)
    this.context.clearRect(0, 0, w, h)
    this.#earth(w, atOnce ? 0 : t)
    this.#isQuiet = atOnce || gap < 0.02 && this.#land.length > 0
  }

  /** Towards the place, and on the way a little towards home, so that the way is in the picture. */
  #goal() {
    const there = this.chosen?.point ?? this.here
    if (!there) return null
    let { north, east } = there
    if (this.here && (this.isOn || this.isGoing)) {
      const gap = ((this.here.east - east + 540) % 360 + 360) % 360 - 180
      east += between(-32, gap * 0.32, 32)
      north += between(-14, (this.here.north - north) * 0.3, 14)
    }
    return [between(-1, north * rad - 0.5, 1), east * rad] // only the upper half is to be seen
  }

  /** One step in time. Gives back how much is still to come. */
  #step(dt, atOnce) {
    const warm = this.isOn ? 1 : this.isGoing ? 0.45 : 0
    const isUnderWay = this.isOn || this.isGoing
    this.#warmth = atOnce ? warm : this.#warmth + (warm - this.#warmth) * (1 - Math.exp(-2.2 * dt))
    this.#way = atOnce ? +isUnderWay : between(0, this.#way + (isUnderWay ? dt / 1.3 : -dt * 2.5), 1)
    this.#sparks += dt * 0.2
    const rest = Math.abs(warm - this.#warmth) + Math.abs(+isUnderWay - this.#way)
    const goal = this.#goal()
    if (!goal) {
      if (!atOnce) this.#turn[1] += 0.09 * dt
      return rest
    }
    if (atOnce) {
      this.#turn = goal
      return 0
    }
    // A soft spring, over the shorter way round.
    const whole = 2 * Math.PI
    let round = (goal[1] + 0.05 * Math.sin(this.#now * 0.3) - this.#turn[1]) % whole
    if (round > Math.PI) round -= whole
    if (round < -Math.PI) round += whole
    const gap = [goal[0] - this.#turn[0], round]
    for (const i of [0, 1]) {
      this.#speed[i] += (gap[i] * 9 - this.#speed[i] * 6) * dt
      this.#turn[i] += this.#speed[i] * dt
    }
    return rest + Math.hypot(...gap) + Math.hypot(...this.#speed)
  }

  /** x and y in the picture, z towards the eye. More than 1 from the middle is above the ground. */
  #project([x, y, z]) {
    const near = x * this.cosY + y * this.sinY, right = y * this.cosY - x * this.sinY
    return [this.x + right * this.r, this.y - (z * this.cosX - near * this.sinX) * this.r, z * this.sinX + near * this.cosX]
  }

  #at(e) {
    let best = null, least = 16
    for (const place of this.places) {
      if (!place.point || !this.r) continue
      const [x, y, z] = this.#project(onEarth(place.point))
      const gap = Math.hypot(x - e.offsetX, y - e.offsetY)
      if (z > 0.05 && gap < least) [best, least] = [place, gap]
    }
    return best
  }

  #disc(x, y, r, fill) {
    const c = this.context
    c.beginPath()
    c.arc(x, y, r, 0, 2 * Math.PI)
    c.fillStyle = fill
    c.fill()
  }

  #glow(x, y, inner, outer, stops) {
    const g = this.context.createRadialGradient(x, y, inner, x, y, outer)
    for (const [at, colour] of stops) g.addColorStop(at, colour)
    return g
  }

  #earth(width, t) {
    const c = this.context, look = this.look
    this.r = width * 0.56
    this.x = width / 2
    this.y = this.r + 46
    ;[this.cosX, this.sinX, this.cosY, this.sinY] = [Math.cos(this.#turn[0]), Math.sin(this.#turn[0]), Math.cos(this.#turn[1]), Math.sin(this.#turn[1])]
    const { x, y, r } = this
    const glow = look.ice.map((from, i) => Math.round(from + (look.sun[i] - from) * this.#warmth))

    // The air around it.
    this.#disc(x, y, r * 1.45, this.#glow(x, y, 0, r * 1.45, [[0.66, ink(glow, 0.3)], [0.8, ink(glow, 0.08)], [1, ink(glow, 0)]]))
    this.#disc(x, y, r, this.#glow(x - r * 0.35, y - r * 0.45, 0, r * 1.7, [[0, ink(look['earth-near'])], [1, ink(look['earth-far'])]]))

    const shades = Array.from({ length: 6 }, () => new Path2D())
    const dot = Math.max(1.3, r * 0.0215) / 2
    for (const point of this.#land) {
      const [px, py, z] = this.#project(point)
      if (z <= 0.02) continue
      const d = dot * (0.45 + 0.55 * z), path = shades[Math.min(5, Math.floor((0.2 + 0.7 * z) * 6))]
      path.moveTo(px + d, py)
      path.arc(px, py, d, 0, 2 * Math.PI)
    }
    shades.forEach((path, i) => { c.fillStyle = ink(look.ice, 0.12 + 0.105 * i); c.fill(path) })

    const edge = c.createLinearGradient(x, y - r, x, y + r)
    edge.addColorStop(0, ink(glow, 0.75))
    edge.addColorStop(1, ink(glow, 0.08))
    this.#line(edge, 1, () => c.arc(x, y, r, 0, 2 * Math.PI))

    this.#lights(t)
    if (this.#way > 0) this.#journey()
    if (this.here) {
      const [hx, hy, z] = this.#project(onEarth(this.here))
      if (z > 0) {
        const colour = ink(look.spark, Math.min(1, z * 3))
        this.#line(colour, 1.5, () => c.arc(hx, hy, 4.5, 0, 2 * Math.PI))
        this.#disc(hx, hy, 1.8, colour)
      }
    }
  }

  #line(colour, width, path) {
    const c = this.context
    c.beginPath()
    path()
    c.strokeStyle = colour
    c.lineWidth = width
    c.lineCap = c.lineJoin = 'round'
    c.stroke()
  }

  #lights(t) {
    const { look } = this
    this.places.forEach((place, i) => {
      if (!place.point) return
      const [x, y, z] = this.#project(onEarth(place.point))
      if (z <= 0) return
      const isChosen = place.id === this.chosen?.id
      const breath = 0.5 + 0.5 * Math.sin(t * 1.6 + i * 1.9)
      const halo = isChosen ? 20 + 6 * breath : 7 + 2.5 * breath
      const edge = Math.min(1, z * 3)
      this.#disc(x, y, halo, this.#glow(x, y, 0, halo, [[0, ink(look.lamp, (isChosen ? 0.6 : 0.42) * edge)], [1, ink(look.lamp, 0)]]))
      this.#disc(x, y, isChosen ? 4 : 2.2, ink(isChosen ? look.spark : look['lamp-light'], edge))
      if (isChosen && this.isGoing && t) {
        const wave = t * 0.9 % 1
        this.#line(ink(look.lamp, (1 - wave) * edge), 1.5, () => this.context.arc(x, y, 5 + 28 * wave, 0, 2 * Math.PI))
      }
    })
  }

  /** The way to the place, above the ground, with a spark for what is under way. */
  #journey() {
    const { here, chosen, look, context: c } = this
    if (!here || !chosen?.point) return
    const from = onEarth(here), to = onEarth(chosen.point)
    const angle = Math.acos(between(-1, from[0] * to[0] + from[1] * to[1] + from[2] * to[2], 1))
    if (angle <= 0.02) return
    const height = angle < 1.6 ? 0.07 + angle * 0.1 : Math.max(0.035, 0.23 - (angle - 1.6) * 0.4)
    const on = (t) => {
      const a = Math.sin((1 - t) * angle), b = Math.sin(t * angle), up = (1 + height * Math.sin(Math.PI * t)) / Math.sin(angle)
      return this.#project(from.map((f, i) => (f * a + to[i] * b) * up))
    }
    const isSeen = ([x, y, z]) => z > 0 || Math.hypot(x - this.x, y - this.y) > this.r
    const way = new Path2D()
    let isDown = false
    for (let i = 0; i <= Math.floor(64 * this.#way); i++) {
      const p = on(i / 64)
      if (!isSeen(p)) isDown = false
      else if (isDown) way.lineTo(p[0], p[1])
      else { way.moveTo(p[0], p[1]); isDown = true }
    }
    const start = on(0), end = on(1)
    const shade = c.createLinearGradient(start[0], start[1], end[0], end[1])
    shade.addColorStop(0, ink(look.spark, 0.75))
    shade.addColorStop(1, ink(look.lamp))
    c.lineCap = c.lineJoin = 'round'
    for (const [colour, width] of [[ink(look.lamp, 0.22), 6], [shade, 2]]) {
      c.strokeStyle = colour
      c.lineWidth = width
      c.stroke(way)
    }
    if (!this.isOn || this.#way < 1 || this.still.matches) return
    for (let i = 0; i < 4; i++) {
      const t = (this.#sparks + i / 4) % 1, p = on(i % 2 ? 1 - t : t)
      if (isSeen(p)) this.#disc(p[0], p[1], 1.7, ink(look.spark))
    }
  }
}
