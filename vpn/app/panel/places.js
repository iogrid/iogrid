// A place where one can go out. Our server names it by two letters of the country and the city: "ch-zurich".

// The same table as in mobile/iphone/Common/Place.swift; a test compares them.
const known = {
  "ae-dubai": ["Dubai", "AE", 25.2, 55.3],
  "au-melbourne": ["Melbourne", "AU", -37.8, 145.0],
  "au-sydney": ["Sydney", "AU", -33.9, 151.2],
  "bh-manama": ["Manama", "BH", 26.2, 50.6],
  "br-sao-paulo": ["São Paulo", "BR", -23.6, -46.6],
  "ca-calgary": ["Calgary", "CA", 51.0, -114.1],
  "ca-montreal": ["Montréal", "CA", 45.5, -73.6],
  "ch-zurich": ["Zurich", "CH", 47.4, 8.5],
  "cl-santiago": ["Santiago", "CL", -33.4, -70.7],
  "de-frankfurt": ["Frankfurt", "DE", 50.1, 8.7],
  "es-zaragoza": ["Zaragoza", "ES", 41.6, -0.9],
  "fr-paris": ["Paris", "FR", 48.9, 2.4],
  "gb-london": ["London", "GB", 51.5, -0.1],
  "hk-hong-kong": ["Hong Kong", "HK", 22.3, 114.2],
  "id-jakarta": ["Jakarta", "ID", -6.2, 106.8],
  "ie-dublin": ["Dublin", "IE", 53.3, -6.3],
  "il-tel-aviv": ["Tel Aviv", "IL", 32.1, 34.8],
  "in-hyderabad": ["Hyderabad", "IN", 17.4, 78.5],
  "in-mumbai": ["Mumbai", "IN", 19.1, 72.9],
  "it-milan": ["Milan", "IT", 45.5, 9.2],
  "jp-osaka": ["Osaka", "JP", 34.7, 135.5],
  "jp-tokyo": ["Tokyo", "JP", 35.7, 139.7],
  "kr-seoul": ["Seoul", "KR", 37.6, 127.0],
  "mx-queretaro": ["Querétaro", "MX", 20.6, -100.4],
  "my-kuala-lumpur": ["Kuala Lumpur", "MY", 3.1, 101.7],
  "nz-auckland": ["Auckland", "NZ", -36.8, 174.8],
  "se-stockholm": ["Stockholm", "SE", 59.3, 18.1],
  "sg-singapore": ["Singapore", "SG", 1.35, 103.8],
  "th-bangkok": ["Bangkok", "TH", 13.8, 100.5],
  "tw-taipei": ["Taipei", "TW", 25.0, 121.6],
  "us-california": ["California", "US", 37.4, -121.9],
  "us-ohio": ["Ohio", "US", 40.0, -83.0],
  "us-oregon": ["Oregon", "US", 45.8, -119.7],
  "us-virginia": ["Virginia", "US", 39.0, -77.5],
  "za-cape-town": ["Cape Town", "ZA", -33.9, 18.4],
}

// One of the large crossings of the internet. Only these are suggested; every other place is somebody's own choice.
const hubs = [
  "de-frankfurt", "gb-london", "fr-paris", "it-milan", "se-stockholm", "us-virginia", "us-california", "sg-singapore",
  "jp-tokyo", "au-sydney", "br-sao-paulo", "za-cape-town",
]

const countries = new Intl.DisplayNames(['en'], { type: 'region' })

function country(letters) {
  try { return countries.of(letters) ?? letters } catch { return letters }
}

export function placeOf(id) {
  const parts = id.split('-')
  const [city, letters, north, east] = known[id] ?? [
    parts.slice(1).map((word) => word.charAt(0).toUpperCase() + word.slice(1)).join(' '),
    /^[a-z]{2}$/i.test(parts[0]) ? parts[0].toUpperCase() : '',
  ]
  const land = letters ? country(letters) : ''
  return {
    id, city, letters,
    country: land,
    name: city || land || id,
    // A place that is younger than this page stands in the list, and not on the globe.
    point: north === undefined ? null : { north, east },
    isHub: hubs.includes(id),
  }
}

/** Without what stands above and below the letters. */
const plain = (text) => text.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()

/** City, country, or the two letters of the country. */
export function search(places, words) {
  const wanted = plain(words.trim())
  return places.filter((p) => plain(p.name).includes(wanted) || plain(p.country).includes(wanted) || p.letters.toLowerCase() === wanted)
}

function way(a, b) {
  const rad = Math.PI / 180, turn = (b.east - a.east) * rad
  return Math.acos(Math.min(1, Math.max(-1, Math.sin(a.north * rad) * Math.sin(b.north * rad) + Math.cos(a.north * rad) * Math.cos(b.north * rad) * Math.cos(turn))))
}

/** The nearest of the large crossings. The service chooses in the same way for somebody who has not chosen yet. */
export function suggested(places, here) {
  const far = (p) => here ? way(here, p.point) : hubs.indexOf(p.id)
  const near = places.filter((p) => p.isHub).sort((a, b) => far(a) - far(b))
  return near[0] ?? places[0] ?? null
}

/** Windows has no flags in its letters: there the two letters of the country stand in a small field. */
const hasFlags = (() => {
  const c = document.createElement('canvas').getContext('2d', { willReadFrequently: true })
  c.font = '16px sans-serif'
  c.textBaseline = 'top'
  c.fillText('\u{1F1E8}\u{1F1ED}', 0, 0)
  const dots = c.getImageData(0, 0, 32, 24).data
  for (let i = 0; i < dots.length; i += 4) if (dots[i] > dots[i + 1] + 60) return true
  return false
})()

/** Puts the flag of a place into an element. */
export function flag(element, { letters }) {
  element.classList.toggle('letters', !hasFlags)
  element.textContent = hasFlags ? String.fromCodePoint(...[...letters].map((c) => 127397 + c.charCodeAt(0))) || '🌐' : letters || '–'
}
