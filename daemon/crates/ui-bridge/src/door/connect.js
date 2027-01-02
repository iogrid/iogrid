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

async function connect(order) {
  const answer = await fetch("/connect", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(order),
  });
  const said = await answer.json();
  if (said.ok) {
    show(`${THIS} is connected`, said.words, "Go on", said.next);
    location.replace(said.next);
  } else if (said.asks) {
    ask(order, said);
  } else {
    show("It did not work", said.words, "Try again", said.next);
  }
}

function send(order) {
  connect(order).catch(() => {
    show(
      "It did not work",
      `The ioGrid program on ${THIS.toLowerCase().replace("mac", "Mac")} did not answer. ${AGAIN}`,
    );
  });
}

// Nothing is done yet. The sentences are the program's own, whatever the website has shown.
function ask(order, said) {
  show("Share my internet?", said.words);
  const question = document.getElementById("question");
  const lines = said.asks.map((sentence) => {
    const line = document.createElement("li");
    line.textContent = sentence;
    return line;
  });
  document.getElementById("means").replaceChildren(...lines);
  const { share, mbits, gb, ...rest } = order;
  const answers = { yes: { ...order, agreed: true }, no: rest };
  const buttons = Object.entries(answers).map(([name, then]) => {
    const button = document.getElementById(name);
    button.onclick = () => {
      question.hidden = true;
      show("One moment", "This computer does what you have chosen.");
      send(then);
    };
    return button;
  });
  question.hidden = false;
  // A click that was meant for the page before is no answer.
  setTimeout(() => {
    for (const button of buttons) button.disabled = false;
  }, 1000);
}

if (part.get("s")) {
  send({
    secret: part.get("s"),
    token: part.get("token") ?? "",
    iphone: wish("iphone"),
    android: wish("android"),
    own: wish("own"),
    awake: wish("awake"),
    share: wish("share"),
    mbits: number("mbits"),
    gb: number("gb"),
  });
} else {
  show(
    "Nothing to do here",
    `To connect it: ${AGAIN}`,
  );
}
