// What this Mac does, for its owner. See services.rs.
"use strict";

const AGAIN =
  "Click the ioGrid icon at the top of the screen. If there is none, run this in the Terminal: iogridd services";
const CLOSED = `This page is closed. If a new one has opened, go on there. To open one: ${AGAIN}`;
/** Between two looks, in ms. */
const LOOK = 2000;
/** The program starts again when the switch of the AI changes, and nobody answers for a while: it is gone after so
 * many looks. When it is back it knows this page no more, and `iogridd services` opens a new one. */
const PATIENCE = 36;

const by = (id) => document.getElementById(id);
const words = by("words");

const [secret, at] = location.hash.slice(1).split("&");
// Neither the address bar nor the history keeps it.
history.replaceState(null, "", location.pathname);

/** Said when it changes only, so that nobody hears it every two seconds. */
function say(where, text) {
  if (where.textContent !== text) {
    where.textContent = text;
  }
}

/** How it is now; `null`: this Mac knows no such page. */
async function click(what) {
  const answer = await fetch("/services", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ secret, what }),
  });
  return answer.ok ? await answer.json() : null;
}

/** The QR code. The Mac says where it is black. */
function draw({ size, path }) {
  const make = (name, its) => {
    const it = document.createElementNS("http://www.w3.org/2000/svg", name);
    Object.entries(its).forEach(([key, value]) => it.setAttribute(key, value));
    return it;
  };
  // A reader needs four empty fields around it.
  const all = size + 8;
  const picture = make("svg", {
    viewBox: `-4 -4 ${all} ${all}`,
    role: "img",
    "aria-label": "QR code that lets one iPhone in",
    "shape-rendering": "crispEdges",
  });
  picture.append(
    make("rect", { x: -4, y: -4, width: all, height: all, fill: "#fff" }),
    make("path", { d: path, fill: "#000" }),
  );
  return picture;
}

/** When this page has seen an iPhone come. The Mac keeps the day only, so those of before have no time here. */
let came;

function whoCame(phones) {
  const now = new Date().toLocaleTimeString([], { timeStyle: "short" });
  came = new Map(phones.map(({ key }) => [key, !came ? null : came.has(key) ? came.get(key) : now]));
}

function row(phone, number) {
  const line = document.createElement("li");
  const name = document.createElement("span");
  const time = came.get(phone.key);
  const how = phone.by_itself ? "of somebody else, came" : "let in";
  name.textContent = `iPhone ${number + 1}, ${how} on ${phone.day}${time ? ` at ${time}` : ""}`;
  const out = document.createElement("button");
  out.type = "button";
  out.textContent = "Remove";
  out.setAttribute("aria-label", `Remove iPhone ${number + 1}`);
  out.addEventListener("click", () => wants({ do: "take-out", key: phone.key }));
  line.append(name, out);
  return line;
}

const drawn = {};
/** Draws a part again when it has changed only: a button that is pressed stays there. */
function renew(where, what, parts) {
  const now = JSON.stringify(what);
  if (drawn[where] !== now) {
    drawn[where] = now;
    by(where).replaceChildren(...parts());
  }
}

/** `125` is "2 hours and 5 minutes". */
function long(minutes) {
  const some = (many, one) => (many ? [`${many} ${one}${many === 1 ? "" : "s"}`] : []);
  return [...some(Math.floor(minutes / 60), "hour"), ...some(minutes % 60, "minute")].join(" and ");
}

function awake({ on, builds, slept }) {
  by("awake-on").checked = on;
  const last = slept && (slept.hours === 1 ? "last hour" : `last ${slept.hours} hours`);
  say(
    by("awake-how"),
    [
      !on && builds && "This Mac may sleep, and hears of no order then.",
      slept && (slept.minutes ? `In the ${last} it slept for ${long(slept.minutes)}.` : `In the ${last} it did not sleep.`),
    ]
      .filter(Boolean)
      .join("\n"),
  );
}

function models(now) {
  const its = by("models-on");
  its.checked = now.on;
  its.disabled = !now.on && now.cannot !== null;
  say(by("models-gb"), String(now.gb));
  say(by("models-free"), String(now.free_gb));
  say(
    by("models-how"),
    (!now.on && now.cannot) ||
      [now.waits && `Not yet: ${now.waits}.`, now.on && now.how].filter(Boolean).join("\n"),
  );
}

/** It comes with the models only, so it is there when those are on. */
function programs(now) {
  by("programs").hidden = !now.models.on;
  const { on, cannot, free_gb, how } = now.programs;
  const its = by("programs-on");
  its.checked = on;
  its.disabled = !on && cannot !== null;
  say(by("programs-free"), `${free_gb} GB of the disk stay free.`);
  say(by("programs-how"), on ? how : (cannot ?? ""));
}

function help(now) {
  const { on, paused, waits, others, phones, helped } = now.help;
  const its = by("help-on");
  its.checked = on;
  its.disabled = !on && now.help_cannot !== null;
  const last = helped && new Date(helped * 1000).toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
  say(
    by("help-how"),
    on
      ? [
          paused && "This Mac is paused, so it does not help now.",
          now.help_needs,
          last ? `It helped last on ${last}.` : "It has not helped yet.",
        ]
          .filter(Boolean)
          .join("\n")
      : (now.help_cannot ?? ""),
  );
  by("help-more").hidden = !on;
  by("others-on").checked = others;
  by("others-on").disabled = !others && now.help_cannot !== null;
  by("code").hidden = !(on && waits && now.code);
  renew("drawing", now.code, () => (now.code ? [draw(now.code)] : []));
  whoCame(phones);
  renew("phones", phones, () => phones.map(row));
}

function show(now) {
  say(
    words,
    now.wrong ??
      "The first switch is on by itself on a Mac that builds apps, and the second on every Mac. Each of the other four is off until you switch it on.",
  );
  words.classList.toggle("wrong", now.wrong !== null);
  awake(now.awake);
  by("direct-on").checked = now.demo_direct;
  models(now.models);
  programs(now);
  help(now);
  const first = by("parts").hidden;
  by("parts").hidden = false;
  if (first && at === "help") {
    by("help-on").focus();
    by("help").scrollIntoView();
  }
}

let missed = 0;
let turn = Promise.resolve();
let next;

/** One after the other. After each one the page looks again in a moment. */
function wants(what) {
  clearTimeout(next);
  turn = turn.then(async () => {
    clearTimeout(next);
    const now = await click(what).catch(() => undefined);
    if (now) {
      missed = 0;
      show(now);
    } else {
      missed += 1;
      if (now === null || missed >= PATIENCE) {
        by("parts").hidden = true;
        say(words, CLOSED);
        return;
      }
      say(words, "ioGrid on this Mac starts again. One moment.");
    }
    next = setTimeout(() => wants({ do: "look" }), LOOK);
  });
}

by("awake-on").addEventListener("change", (e) => wants({ do: "awake", on: e.target.checked }));
by("direct-on").addEventListener("change", (e) => wants({ do: "demo-direct", on: e.target.checked }));
by("models-on").addEventListener("change", (e) => wants({ do: "models", on: e.target.checked }));
by("programs-on").addEventListener("change", (e) => wants({ do: "programs", on: e.target.checked }));
by("help-on").addEventListener("change", (e) => wants({ do: "help", on: e.target.checked }));
by("others-on").addEventListener("change", (e) => wants({ do: "help-others", on: e.target.checked }));
by("let-in").addEventListener("click", () => wants({ do: "let-in" }));

if (secret) {
  wants({ do: "look" });
} else {
  say(words, CLOSED);
}
