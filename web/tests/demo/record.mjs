// Makes the recording that the made-up device plays (coordinator/services/demo-gateway/internal/
// made-up-device). There is no video program on our machines, but Chromium has an encoder:
//
//   cd web && node tests/demo/record.mjs > recording.b64
//   base64 -d recording.b64 > ../coordinator/services/demo-gateway/testdata/recording.bin
//
// The pictures are drawn here, so nobody else has rights in them.
import { chromium } from "@playwright/test";

const browser = await chromium.launch();
const page = await browser.newPage();
// WebCodecs is there only on a safe origin.
await page.route("https://record.example/", (r) => r.fulfill({ contentType: "text/html", body: "<title>x</title>" }));
await page.goto("https://record.example/");

const parts = await page.evaluate(async () => {
  const looks = {
    start: { color: "#4257F5", title: "Shop", text: "Tap the button", moves: true },
    tapped: { color: "#12805C", title: "Shop", text: "You tapped", moves: true },
    typed: { color: "#8A4B00", title: "Shop", text: "You typed", moves: true },
    home: { color: "#1F2937", title: "Home", text: "The home screen", moves: false },
    wide: { color: "#6D28D9", title: "Shop", text: "Turned", moves: true },
  };
  const draw = (c, look, at) => {
    const g = c.getContext("2d");
    const { width: w, height: h } = c;
    g.fillStyle = "#FFFFFF";
    g.fillRect(0, 0, w, h);
    g.fillStyle = look.color;
    g.fillRect(0, 0, w, h * 0.16);
    g.fillStyle = "#FFFFFF";
    g.font = "600 34px sans-serif";
    g.textAlign = "center";
    g.fillText(look.title, w / 2, h * 0.12);
    g.fillStyle = "#111827";
    g.font = "28px sans-serif";
    g.fillText(look.text, w / 2, h * 0.32);
    g.fillStyle = look.color;
    g.beginPath();
    g.roundRect(w * 0.2, h * 0.42, w * 0.6, 64, 16);
    g.fill();
    g.fillStyle = "#FFFFFF";
    g.fillText(look.moves ? "Buy" : "Apps", w / 2, h * 0.42 + 42);
    g.strokeStyle = "#9CA3AF";
    g.lineWidth = 2;
    g.strokeRect(w * 0.1, h * 0.76, w * 0.8, 52);
    // What moves: a ball that goes round once in the time of the part.
    const turn = look.moves ? at * 2 * Math.PI : 0;
    g.fillStyle = look.color;
    g.beginPath();
    g.arc(w / 2 + Math.cos(turn) * 60, h * 0.63 + Math.sin(turn) * 24, 18, 0, 2 * Math.PI);
    g.fill();
  };
  const bytes = async (blob) => Array.from(new Uint8Array(await blob.arrayBuffer()));
  const parts = [];
  for (const [name, look] of Object.entries(looks)) {
    const [width, height] = name === "wide" ? [874, 402] : [402, 874];
    const c = new OffscreenCanvas(width, height);
    const video = { name, codec: "avc1.42001f", width, height, fps: 30, sizes: [], keys: [], frames: [] };
    const encoder = new VideoEncoder({
      output: (chunk) => {
        const b = new Uint8Array(chunk.byteLength);
        chunk.copyTo(b);
        if (chunk.type === "key") video.keys.push(video.sizes.length);
        video.sizes.push(b.length);
        video.frames.push(Array.from(b));
      },
      error: (e) => {
        throw e;
      },
    });
    // Annex B has the parameter sets in front of each key frame, as the contract wants.
    encoder.configure({ codec: video.codec, width, height, bitrate: 600_000, framerate: 30, latencyMode: "realtime", avc: { format: "annexb" } });
    const count = 60;
    for (let i = 0; i < count; i++) {
      draw(c, look, i / count);
      const frame = new VideoFrame(c, { timestamp: (i * 1e6) / 30 });
      encoder.encode(frame, { keyFrame: i === 0 });
      frame.close();
    }
    await encoder.flush();
    parts.push(video);
    if (name === "home" || name === "typed") continue; // smaller: the fall-back needs no more
    const jpeg = { name, codec: "jpeg", width, height, fps: 5, sizes: [], keys: [], frames: [] };
    for (let i = 0; i < 5; i++) {
      draw(c, look, i / 5);
      const b = await bytes(await c.convertToBlob({ type: "image/jpeg", quality: 0.6 }));
      jpeg.keys.push(i);
      jpeg.sizes.push(b.length);
      jpeg.frames.push(b);
    }
    parts.push(jpeg);
  }
  return parts;
});
await browser.close();

const head = parts.map(({ frames: _, ...p }) => p);
const file = Buffer.concat([Buffer.from(`${JSON.stringify(head)}\n`), ...parts.flatMap((p) => p.frames.map((f) => Buffer.from(f)))]);
console.error(parts.map((p) => `${p.name} ${p.codec}: ${p.sizes.length} pictures, ${p.sizes.reduce((a, b) => a + b, 0)} bytes, keys ${p.keys}`).join("\n"));
console.log(file.toString("base64").replace(/.{76}/g, "$&\n"));
