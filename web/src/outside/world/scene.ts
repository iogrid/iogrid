import type { Place } from "./places";

/**
 * The earth at night, drawn as the iPhone app draws it (mobile/iphone, Globe.swift): the land as fine dots, brighter
 * where it is day at this moment, a warm light for each place, and now and then a way from one light to another.
 */
type Vec = readonly [x: number, y: number, z: number];

const RAD = Math.PI / 180;
const ICE = "108, 143, 220";
const LAMP = "243, 165, 42";
const LAMP_LIGHT = "255, 207, 123";
const AIR = "56, 182, 255";

export const onEarth = (latitude: number, longitude: number): Vec => {
  const [a, b] = [latitude * RAD, longitude * RAD];
  return [Math.cos(a) * Math.cos(b), Math.cos(a) * Math.sin(b), Math.sin(a)];
};
const dot = (a: Vec, b: Vec) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];

/** public/land.bin: latitude and longitude of each dot, in hundredths of a degree. */
export const landOf = (file: ArrayBuffer): Vec[] => {
  const n = new Int16Array(file);
  return Array.from({ length: n.length >> 1 }, (_, i) => onEarth(n[2 * i]! / 100, n[2 * i + 1]! / 100));
};

/** Where the sun stands, good to about a degree. */
export function sunAt(ms: number): Vec {
  const days = ms / 86_400_000;
  const year = (2 * Math.PI * ((days - 79.3) % 365.2422)) / 365.2422;
  return onEarth(23.44 * Math.sin(year), 180 - (days % 1) * 360);
}

interface Way {
  from: Vec;
  to: Vec;
  name: string;
  angle: number;
  height: number;
  /** Seconds since it began. */
  age: number;
}
const GROWS = 1.5;
const STAYS = 4.2;
const GOES = 0.9;

/** The part of the canvas that is the earth; the rest is for the air around it and the ways above it. */
export const PART = 1 / 2.7;

export class Scene {
  land: Vec[] = [];
  lights: { place: Place; at: Vec }[] = [];
  /** The light under the pointer. */
  over: string | null = null;
  still = false;

  /** The middle of the picture: latitude and longitude, in radians. */
  private turn: [number, number] = [0.42, 0.25];
  private speed = 0;
  private held = false;
  private ways: Way[] = [];
  private next = 0.6;
  private now = 0;
  private aim = { cosX: 1, sinX: 0, cosY: 1, sinY: 0 };
  private size = 1;
  private radius = 1;

  show(places: readonly Place[]) {
    this.lights = places.flatMap((p) => (p.at ? [{ place: p, at: onEarth(...p.at) }] : []));
    this.ways = [];
  }

  /** One picture for whoever wants no motion: a few ways that stand. */
  stand() {
    this.still = true;
    this.look();
    for (const [a, b] of [["de-frankfurt", "us-virginia"], ["gb-london", "za-cape-town"], ["it-milan", "th-bangkok"]]) {
      const [from, to] = [a, b].map((id) => this.lights.find((l) => l.place.id === id));
      if (from && to) this.begin(from, to, GROWS + 1);
    }
  }

  hold(on: boolean) {
    this.held = on;
    if (on) this.speed = 0;
  }

  drag(dx: number, dy: number, seconds: number) {
    this.turn[1] -= dx / this.radius;
    this.turn[0] = Math.max(-1, Math.min(1.1, this.turn[0] + dy / this.radius));
    this.speed = Math.max(-3, Math.min(3, -dx / this.radius / Math.max(0.008, seconds)));
  }

  /** The light at a point of the canvas, in its own pixels. */
  find(x: number, y: number): Place | null {
    let best: Place | null = null;
    let near = 20;
    for (const { place, at } of this.lights) {
      const [px, py, z] = this.project(at);
      const gap = Math.hypot(px - x, py - y);
      if (z > 0.05 && gap < near) [best, near] = [place, gap];
    }
    return best;
  }

  step(seconds: number) {
    const dt = Math.min(0.05, seconds);
    this.now += dt;
    if (this.still) return;
    if (!this.held) {
      this.speed += (0.055 - this.speed) * (1 - Math.exp(-1.4 * dt));
      this.turn[1] += this.speed * dt;
    }
    for (const way of this.ways) way.age += dt;
    this.ways = this.ways.filter((way) => way.age < GROWS + STAYS + GOES);
    this.next -= dt;
    if (this.next <= 0) {
      this.next = 2.3;
      this.set();
    }
  }

  /** A new way, between two lights that can be seen and will be for a while. */
  private set() {
    const seen = this.lights.filter(({ at }) => this.project(at)[2] > 0.32);
    const taken = this.ways.flatMap((w) => [w.from, w.to]);
    const free = seen.filter(({ at }) => !taken.includes(at));
    const from = free[Math.floor(Math.random() * free.length)];
    if (!from) return;
    const far = free.filter(({ at }) => {
      const angle = Math.acos(Math.min(1, dot(at, from.at)));
      return angle > 0.35 && angle < 1.7;
    });
    const to = far[Math.floor(Math.random() * far.length)];
    if (to) this.begin(from, to);
  }

  private begin(from: Scene["lights"][number], to: Scene["lights"][number], age = 0) {
    const angle = Math.acos(Math.max(-1, Math.min(1, dot(from.at, to.at))));
    this.ways.push({ from: from.at, to: to.at, name: to.place.city, angle, height: 0.07 + angle * 0.1, age });
  }

  private look() {
    this.aim = { cosX: Math.cos(this.turn[0]), sinX: Math.sin(this.turn[0]), cosY: Math.cos(this.turn[1]), sinY: Math.sin(this.turn[1]) };
  }

  /** x and y on the canvas, z towards the eye. More than one radius from the middle is above the ground. */
  private project(p: Vec): Vec {
    const { cosX, sinX, cosY, sinY } = this.aim;
    const near = p[0] * cosY + p[1] * sinY;
    const right = p[1] * cosY - p[0] * sinY;
    return [this.size / 2 + right * this.radius, this.size / 2 - (p[2] * cosX - near * sinX) * this.radius, p[2] * sinX + near * cosX];
  }

  draw(g: CanvasRenderingContext2D, size: number, font: string, date = Date.now()) {
    this.size = size;
    this.radius = size * PART;
    this.look();
    const [c, r] = [size / 2, this.radius];
    g.clearRect(0, 0, size, size);

    const air = g.createRadialGradient(c, c, 0, c, c, r * 1.35);
    air.addColorStop(0.7, `rgba(${AIR}, 0.3)`);
    air.addColorStop(0.8, `rgba(${AIR}, 0.09)`);
    air.addColorStop(1, `rgba(${AIR}, 0)`);
    this.fill(g, c, c, r * 1.35, air);
    const ground = g.createRadialGradient(c - r * 0.35, c - r * 0.45, 0, c - r * 0.35, c - r * 0.45, r * 1.7);
    ground.addColorStop(0, "#12296a");
    ground.addColorStop(1, "#060e26");
    this.fill(g, c, c, r, ground);

    this.ground(g, sunAt(date));
    const edge = g.createLinearGradient(c, c - r, c, c + r);
    edge.addColorStop(0, `rgba(${AIR}, 0.8)`);
    edge.addColorStop(1, `rgba(${AIR}, 0.06)`);
    g.strokeStyle = edge;
    g.lineWidth = 1.2;
    g.beginPath();
    g.arc(c, c, r, 0, 2 * Math.PI);
    g.stroke();

    this.shine(g);
    for (const way of this.ways) this.draws(g, way, font);
  }

  private ground(g: CanvasRenderingContext2D, sun: Vec) {
    const shades = Array.from({ length: 6 }, () => new Path2D());
    const most = Math.max(1.5, this.radius * 0.0128);
    for (const point of this.land) {
      const [x, y, z] = this.project(point);
      if (z < 0.02) continue;
      const light = (0.2 + 0.8 * z) * (0.5 + 0.5 * Math.min(1, Math.max(0, dot(point, sun)) * 2.2));
      const d = (most * (0.45 + 0.55 * z)) / 2;
      const shade = shades[Math.min(5, Math.floor(light * 6))]!;
      shade.moveTo(x + d, y);
      shade.arc(x, y, d, 0, 2 * Math.PI);
    }
    shades.forEach((shade, i) => {
      g.fillStyle = `rgba(${ICE}, ${0.16 + 0.115 * i})`;
      g.fill(shade);
    });
  }

  private shine(g: CanvasRenderingContext2D) {
    const scale = Math.max(1, this.radius / 260);
    this.lights.forEach(({ place, at }, i) => {
      const [x, y, z] = this.project(at);
      if (z <= 0) return;
      const over = place.id === this.over;
      const breath = this.still ? 0.5 : 0.5 + 0.5 * Math.sin(this.now * 1.6 + i * 1.9);
      const halo = (over ? 24 : 11 + 4 * breath) * scale;
      const edge = Math.min(1, z * 3);
      const glow = g.createRadialGradient(x, y, 0, x, y, halo);
      glow.addColorStop(0, `rgba(${LAMP}, ${(over ? 0.75 : 0.5) * edge})`);
      glow.addColorStop(1, `rgba(${LAMP}, 0)`);
      this.fill(g, x, y, halo, glow);
      this.fill(g, x, y, (over ? 3.6 : 2.5) * scale, `rgba(${over ? "255, 255, 255" : LAMP_LIGHT}, ${edge})`);
    });
  }

  private draws(g: CanvasRenderingContext2D, way: Way, font: string) {
    const part = 1 - (1 - Math.min(1, way.age / GROWS)) ** 3;
    const fade = this.still ? 1 : Math.min(1, (GROWS + STAYS + GOES - way.age) / GOES);
    const on = (t: number) => {
      const [a, b] = [Math.sin((1 - t) * way.angle), Math.sin(t * way.angle)];
      const up = (1 + way.height * Math.sin(Math.PI * t)) / Math.sin(way.angle);
      return this.project([0, 1, 2].map((i) => (way.from[i]! * a + way.to[i]! * b) * up) as unknown as Vec);
    };
    const seen = ([x, y, z]: Vec) => z > 0 || Math.hypot(x - this.size / 2, y - this.size / 2) > this.radius;
    const line = new Path2D();
    let down = false;
    for (let i = 0; i <= 60 * part; i++) {
      const p = on(i / 60);
      if (!seen(p)) down = false;
      else if (down) line.lineTo(p[0], p[1]);
      else {
        line.moveTo(p[0], p[1]);
        down = true;
      }
    }
    const [from, to] = [on(0), on(1)];
    const shade = g.createLinearGradient(from[0], from[1], to[0], to[1]);
    shade.addColorStop(0, `rgba(255, 255, 255, ${0.75 * fade})`);
    shade.addColorStop(1, `rgba(${LAMP}, ${fade})`);
    g.lineCap = g.lineJoin = "round";
    g.strokeStyle = `rgba(${LAMP}, ${0.2 * fade})`;
    g.lineWidth = 7;
    g.stroke(line);
    g.strokeStyle = shade;
    g.lineWidth = 2;
    g.stroke(line);
    if (part < 0.98) return;
    for (let i = 0; i < 3 && !this.still; i++) {
      const t = (way.age * 0.34 + i / 3) % 1;
      const p = on(i % 2 ? 1 - t : t);
      if (!seen(p)) continue;
      this.fill(g, p[0], p[1], 5, `rgba(255, 255, 255, ${0.22 * fade})`);
      this.fill(g, p[0], p[1], 2, `rgba(255, 255, 255, ${fade})`);
    }
    if (to[2] < 0.1) return;
    // Where it leads, beside its light.
    g.font = `600 ${Math.round(Math.max(13, this.radius * 0.036))}px ${font}`;
    g.textBaseline = "middle";
    g.shadowColor = "rgba(5, 10, 28, 0.9)";
    g.shadowBlur = 10;
    g.fillStyle = `rgba(255, 255, 255, ${fade})`;
    g.fillText(way.name, to[0] + 13, to[1] - 1);
    g.shadowBlur = 0;
  }

  private fill(g: CanvasRenderingContext2D, x: number, y: number, r: number, style: string | CanvasGradient) {
    g.fillStyle = style;
    g.beginPath();
    g.arc(x, y, r, 0, 2 * Math.PI);
    g.fill();
  }
}
