// The page on this computer between two pages of the website. See door.rs.
"use strict";

const title = document.getElementById("title");
const words = document.getElementById("words");
const next = document.getElementById("next");

const mac = navigator.userAgent.includes("Mac");
const THIS = mac ? "This Mac" : "This computer";
const AGAIN = mac
  ? "Click the ioGrid icon at the top of the screen. If there is none, run this in the Terminal: iogridd connect"
  : "Open ioGrid, then “Earn with this computer”, and press “Connect”. Without a desktop: iogridd connect";

function show(what, why, link, address) {
  title.textContent = what;
  words.textContent = why;
  if (address) {
    next.textContent = link;
    next.href = address;
    next.hidden = false;
  }
}

const part = new URLSearchParams(location.hash.slice(1));
// Neither the address bar nor the history keeps it.
history.replaceState(null, "", location.pathname);

// On, off, or as it is.
const wish = (name) => ({ on: true, off: false })[part.get(name)];
const number = (name) => (part.has(name) ? Number(part.get(name)) : undefined);

async function connect() {
  const answer = await fetch("/connect", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({
      secret: part.get("s"),
      token: part.get("token") ?? "",
      iphone: wish("iphone"),
      android: wish("android"),
      own: wish("own"),
      awake: wish("awake"),
      share: wish("share"),
      mbits: number("mbits"),
      gb: number("gb"),
    }),
  });
  const said = await answer.json();
  if (said.ok) {
    show(`${THIS} is connected`, said.words, "Go on", said.next);
    location.replace(said.next);
  } else {
    show("It did not work", said.words, "Try again", said.next);
  }
}

if (part.get("s")) {
  connect().catch(() => {
    show(
      "It did not work",
      `The ioGrid program on ${THIS.toLowerCase().replace("mac", "Mac")} did not answer. ${AGAIN}`,
    );
  });
} else {
  show(
    "Nothing to do here",
    `To connect it: ${AGAIN}`,
  );
}
