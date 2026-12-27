/**
 * The page of the measuring stand (demo-device/lab.sh): the page's own code for the line, the ways and the pictures, without what is
 * around them. It writes down each picture that he sees, with the time at which it was painted on the phone.
 */
import { Connection } from "../../../src/lib/demo/connection";
import type { Edges } from "../../../src/lib/demo/edges";
import { Screen } from "../../../src/lib/demo/screen";
import { Ways, type Route } from "../../../src/lib/demo/ways";

/** When it was seen, how old it was then, how many fingers the phone had by then, and where it came from. */
type Seen = [at: number, age: number, fingers: number, direct: 0 | 1];

const FIELD = 24;
const canvas = document.querySelector("canvas")!;
const video = document.querySelector("video")!;
const small = new OffscreenCanvas(16, 2).getContext("2d", { willReadFrequently: true })!;
small.imageSmoothingEnabled = false;

const lab = {
  begun: Date.now(),
  pictures: [] as Seen[],
  routes: [] as [number, Route][],
  links: [] as [number, string][],
  touches: [] as number[],
  touch: () => {},
  tap: (every: number) => {
    lab.touch();
    setInterval(lab.touch, every);
  },
};
Object.assign(window, { lab });

let shown = -1;
const read = (from: HTMLCanvasElement | HTMLVideoElement, width: number, height: number, direct: 0 | 1) => {
  if (!width) return;
  const now = Date.now();
  small.drawImage(from, (width - 16 * FIELD) / 2, height - 2 * FIELD, 16 * FIELD, 2 * FIELD, 0, 0, 16, 2);
  const { data } = small.getImageData(0, 0, 16, 2);
  let word = 0;
  for (let i = 0; i < 32; i++) word = word * 2 + (data[4 * i]! > 128 ? 1 : 0);
  // The same picture again, when the glass goes from one way to the other, is no new one.
  if (word === shown) return;
  shown = word;
  const age = ((now & 0xffffff) - Math.floor(word / 256) + 0x1000000) % 0x1000000;
  lab.pictures.push([now - lab.begun, age, word % 256, direct]);
};

let route: Route = "relay";
const edges = { changed: (from: unknown) => from === canvas && route !== "direct" && read(canvas, canvas.width, canvas.height, 0), shape() {} };
const screen = new Screen(canvas, video, (m) => ways.send(m), () => ways.picture(), edges as unknown as Edges);
const film = () => {
  if (route === "direct") read(video, video.videoWidth, video.videoHeight, 1);
  video.requestVideoFrameCallback(film);
};
video.requestVideoFrameCallback(film);

const at = new URLSearchParams(location.search);
const connection: Connection = new Connection(`${at.get("edge")!.replace("http", "ws")}/v1/demos/${at.get("id")}/view`, "any", {
  message: (m) => {
    if (m.t === "hello") screen.begin(m);
    else if (m.t === "line") screen.paced(m.paces === true);
    else ways.message(m);
  },
  picture: (p) => screen.picture(p),
  anew: () => ways.anew(),
  link: (to) => lab.links.push([Date.now() - lab.begun, to]),
  closed: (why) => lab.links.push([Date.now() - lab.begun, why]),
});
const ways: Ways = new Ways(
  video,
  (m) => connection.send(m),
  (to) => {
    route = to;
    lab.routes.push([Date.now() - lab.begun, to]);
    screen.use(to);
  },
  true,
  connection.doubt,
);
lab.touch = () => {
  lab.touches.push(Date.now() - lab.begun);
  ways.send({ t: "touch", phase: "down", x: 0.5, y: 0.5, id: 0 });
  setTimeout(() => ways.send({ t: "touch", phase: "up", x: 0.5, y: 0.5, id: 0 }), 40);
};
connection.start();
