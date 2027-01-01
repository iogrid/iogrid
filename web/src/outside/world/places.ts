/**
 * The places where somebody can go online, with the city, the country and where it lies. The same list as in the iPhone
 * app (mobile/iphone, Place.swift): src/test/world.test.ts holds the two against each other. Which of them are there now,
 * our server says; a place that this list does not know yet has its name from its id, and no light on the globe.
 */
export interface Place {
  id: string;
  city: string;
  /** Two letters, ISO 3166. */
  country: string;
  at?: readonly [latitude: number, longitude: number];
  /** Where its computers are. Undefined: our server has not said it, or does not know it. */
  kind?: Kind;
}

export type Kind = "home" | "datacenter" | "both";

const KNOWN: Record<string, readonly [city: string, country: string, latitude: number, longitude: number]> = {
  "ae-dubai": ["Dubai", "AE", 25.2, 55.3],
  "au-melbourne": ["Melbourne", "AU", -37.8, 145],
  "au-sydney": ["Sydney", "AU", -33.9, 151.2],
  "bh-manama": ["Manama", "BH", 26.2, 50.6],
  "br-sao-paulo": ["São Paulo", "BR", -23.6, -46.6],
  "ca-calgary": ["Calgary", "CA", 51, -114.1],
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
  "kr-seoul": ["Seoul", "KR", 37.6, 127],
  "mx-queretaro": ["Querétaro", "MX", 20.6, -100.4],
  "my-kuala-lumpur": ["Kuala Lumpur", "MY", 3.1, 101.7],
  "nz-auckland": ["Auckland", "NZ", -36.8, 174.8],
  "se-stockholm": ["Stockholm", "SE", 59.3, 18.1],
  "sg-singapore": ["Singapore", "SG", 1.35, 103.8],
  "th-bangkok": ["Bangkok", "TH", 13.8, 100.5],
  "tw-taipei": ["Taipei", "TW", 25, 121.6],
  "us-california": ["California", "US", 37.4, -121.9],
  "us-ohio": ["Ohio", "US", 40, -83],
  "us-oregon": ["Oregon", "US", 45.8, -119.7],
  "us-virginia": ["Virginia", "US", 39, -77.5],
  "za-cape-town": ["Cape Town", "ZA", -33.9, 18.4],
};

const COUNTRIES: Record<string, string> = {
  AE: "United Arab Emirates",
  AU: "Australia",
  BH: "Bahrain",
  BR: "Brazil",
  CA: "Canada",
  CH: "Switzerland",
  CL: "Chile",
  DE: "Germany",
  ES: "Spain",
  FR: "France",
  GB: "United Kingdom",
  HK: "Hong Kong",
  ID: "Indonesia",
  IE: "Ireland",
  IL: "Israel",
  IN: "India",
  IT: "Italy",
  JP: "Japan",
  KR: "South Korea",
  MX: "Mexico",
  MY: "Malaysia",
  NZ: "New Zealand",
  SE: "Sweden",
  SG: "Singapore",
  TH: "Thailand",
  TW: "Taiwan",
  US: "United States",
  ZA: "South Africa",
};

export function place(id: string): Place {
  const known = KNOWN[id];
  if (known) return { id, city: known[0], country: known[1], at: [known[2], known[3]] };
  const [country = "", ...city] = id.split("-");
  return { id, country: country.length === 2 ? country.toUpperCase() : "", city: city.map((word) => word.charAt(0).toUpperCase() + word.slice(1)).join(" ") };
}

export const countryOf = (p: Place) => COUNTRIES[p.country] ?? p.country;

/** Where there has never been a computer yet, or there is none now. */
const EMPTY = ["ae-dubai", "bh-manama", "in-hyderabad", "in-mumbai"];
/** What stands on the globe until our server has answered. It is a picture, so no number is taken from it. */
export const USUAL: readonly Place[] = Object.keys(KNOWN).filter((id) => !EMPTY.includes(id)).map(place);

/** What our server has measured of the computers that are on in one place. What it does not know is no home. */
function kindOf(kinds: unknown): Kind | undefined {
  const has = (kind: Kind) => Array.isArray(kinds) && kinds.some((k) => k?.kind === kind && Number(k.computers) > 0);
  const [home, datacenter] = [has("home"), has("datacenter")];
  return home && datacenter ? "both" : home ? "home" : datacenter ? "datacenter" : undefined;
}

/** The answer of `GET /v1/vpn/regions`: where a computer is there now. Null: it is not one. */
export function placesOf(answer: unknown): Place[] | null {
  const regions = (answer as { regions?: { region?: unknown; healthy_providers?: unknown; kinds?: unknown }[] } | null)?.regions;
  if (!Array.isArray(regions)) return null;
  return regions
    .filter((r) => typeof r.region === "string" && Number(r.healthy_providers) > 0)
    .map((r) => ({ ...place(r.region as string), kind: kindOf(r.kinds) }));
}

/** Homes and data centers: only then does it matter to anybody which is which. */
export const hasBothKinds = (places: readonly Place[]) =>
  ["home", "datacenter"].every((kind) => places.some((p) => p.kind === kind || p.kind === "both"));
