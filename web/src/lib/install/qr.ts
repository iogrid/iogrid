/**
 * A QR code (ISO/IEC 18004), drawn here so that no service of others gets the link and no new
 * package comes into the page. It makes one size only, version 5 with 37 x 37 modules, at the
 * level L, with the mask 0: that is one block without interleaving, and holds 106 bytes. A link
 * has 72. test/install-qr.test.ts compares it with the drawing of another program.
 */
export const SIZE = 37;
const DATA = 108;
const CHECK = 26;
/** The level L and the mask 0, with their own check bits: a constant of the standard. */
const FORMAT = 0b111011111000100;

/** The check bytes: the remainder of a division in GF(256) (Reed-Solomon). */
function check(data: number[]): number[] {
  const times = (a: number, b: number) => {
    let z = 0;
    for (let i = 7; i >= 0; i--) z = (z << 1) ^ ((z >>> 7) * 0x11d) ^ (((b >>> i) & 1) * a);
    return z;
  };
  const divisor = Array<number>(CHECK).fill(0);
  divisor[CHECK - 1] = 1;
  for (let i = 0, root = 1; i < CHECK; i++, root = times(root, 2)) {
    for (let j = 0; j < CHECK; j++) divisor[j] = times(divisor[j]!, root) ^ (divisor[j + 1] ?? 0);
  }
  const rest = Array<number>(CHECK).fill(0);
  for (const byte of data) {
    const factor = byte ^ rest.shift()!;
    rest.push(0);
    divisor.forEach((d, i) => (rest[i]! ^= times(d, factor)));
  }
  return rest;
}

/** The dark modules, row by row; undefined for a text that is too long. */
export function qr(text: string): boolean[][] | undefined {
  const bytes = [...new TextEncoder().encode(text)];
  if (bytes.length > DATA - 2) return undefined;
  // Half a byte says "these are bytes", one how many, and the end has another half.
  const halves = [4, bytes.length >> 4, bytes.length & 15, ...bytes.flatMap((b) => [b >> 4, b & 15]), 0];
  const data: number[] = [];
  for (let i = 0; i < halves.length; i += 2) data.push((halves[i]! << 4) | halves[i + 1]!);
  for (let fill = 0xec; data.length < DATA; fill ^= 0xec ^ 0x11) data.push(fill);
  const all = [...data, ...check(data)];

  const rows = Array.from({ length: SIZE }, () => Array<boolean | undefined>(SIZE).fill(undefined));
  const set = (x: number, y: number, dark: boolean) => {
    if (x >= 0 && y >= 0 && x < SIZE && y < SIZE) rows[y]![x] = dark;
  };
  const bit = (i: number) => ((FORMAT >> i) & 1) === 1;
  for (let i = 0; i < SIZE; i++) {
    set(6, i, i % 2 === 0);
    set(i, 6, i % 2 === 0);
  }
  /** Squares inside each other around a point: the three corners, and the small one that helps to straighten. */
  const squares = (x: number, y: number, reach: number, light: number[]) => {
    for (let dy = -reach; dy <= reach; dy++) {
      for (let dx = -reach; dx <= reach; dx++) set(x + dx, y + dy, !light.includes(Math.max(Math.abs(dx), Math.abs(dy))));
    }
  };
  for (const [x, y] of [[3, 3], [SIZE - 4, 3], [3, SIZE - 4]] as const) squares(x, y, 4, [2, 4]);
  squares(SIZE - 7, SIZE - 7, 2, [1]);
  for (let i = 0; i < 15; i++) {
    // Twice: around the corner at the top left, and shared by the other two.
    if (i < 8) set(8, i < 6 ? i : i + 1, bit(i));
    else set(i === 8 ? 7 : 14 - i, 8, bit(i));
    if (i < 8) set(SIZE - 1 - i, 8, bit(i));
    else set(8, SIZE - 15 + i, bit(i));
  }
  set(8, SIZE - 8, true);

  // The bits go up and down in columns that are two modules wide, from the right to the left.
  let i = 0;
  for (let right = SIZE - 1; right > 0; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < SIZE; step++) {
      const y = (right + 1) & 2 ? step : SIZE - 1 - step;
      for (const x of [right, right - 1]) {
        if (rows[y]![x] !== undefined) continue;
        const dark = (((all[i >> 3] ?? 0) >> (7 - (i & 7))) & 1) === 1;
        rows[y]![x] = dark !== ((x + y) % 2 === 0);
        i++;
      }
    }
  }
  return rows as boolean[][];
}

/** The same as the path of an SVG picture, one unit for a module. */
export function qrPath(text: string): string | undefined {
  return qr(text)
    ?.flatMap((row, y) => row.flatMap((dark, x) => (dark ? [`M${x} ${y}h1v1h-1z`] : [])))
    .join("");
}
