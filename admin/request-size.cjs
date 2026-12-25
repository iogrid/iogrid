// A request to web and admin has a body of at most 64 KB, which arrives within 20
// seconds. larger-bodies.cjs names the routes that take more. Above the size the
// answer is 413, after the time 408, and the app does not hear of the request.
//
// The image starts the server with `node -r ./request-size.cjs`, so the rule
// stands below Next.js. It holds for each route, page and server action and for
// the middleware, also for those of tomorrow: none of them has to ask for it.
// They get a request when all of its body is there.
//
// web/ and admin/ have the same copy, because each image is built from its own
// folder; a test compares the two.
"use strict";

const http = require("node:http");

const larger = require("./larger-bodies.cjs");

const SIZE = 64 << 10;
const WITHIN = 20_000; // as the services wait
// So many bodies of more than SIZE are held at a time, each until its answer is
// out. They are counted before anybody knows who sends them.
const LARGER_AT_ONCE = 16;
// For so long the rest of a refused body is taken and dropped. Whoever is cut off
// while he sends does not see the answer.
const REST = 2_000;

/**
 * Returns a listener for the requests of a server that hands them on to
 * `listener` with their whole body.
 */
function whole(listener, { routes = larger, within = WITHIN, rest = REST } = {}) {
  let largerNow = 0;

  return function (req, res) {
    const stated = Number(req.headers["content-length"] ?? 0);
    if (stated === 0 && !req.headers["transfer-encoding"]) {
      return listener.call(this, req, res);
    }
    const limit = routes[`${req.method} ${req.url.split("?", 1)[0]}`] ?? SIZE;
    let held = Buffer.alloc(0);
    let used = 0;
    let counted = false;
    let refused = false;
    let end;

    const refuse = (status, code, message) => {
      refused = true;
      held = undefined;
      clearTimeout(late);
      answer(req, res, status, code, message);
      end = setTimeout(() => res.end(), rest);
    };
    const tooLarge = () =>
      refuse(413, "too_large", `the body of the request is larger than ${limit >> 10} KB`);
    const late = setTimeout(
      () => refuse(408, "late_body", "the body of the request did not arrive in time"),
      within,
    );
    // Also when the caller has left. An answer that waits behind another one of its
    // connection does not hear of that by itself, so the connection is asked, too.
    const { socket } = req;
    const over = () => {
      clearTimeout(late);
      clearTimeout(end);
      held = undefined; // a request in front of it may work on, and keeps hold of the connection
      if (counted) largerNow--;
      counted = false; // both can tell of the same end
      res.off("close", over);
      socket.off("close", over);
    };
    res.on("close", over);
    socket.on("close", over);

    // Node hands each piece of a body to `push`, and null after the last one.
    req.push = (piece) => {
      if (piece === null) {
        clearTimeout(late);
        delete req.push;
        if (used > 0 && !refused) req.push(held.subarray(0, used));
        req.push(null);
        if (!counted) over(); // a small one holds nothing any more
        if (refused) res.end();
        else listener.call(this, req, res);
        return false;
      }
      if (refused) return true;
      used += piece.length;
      if (used > limit) {
        tooLarge();
        return true;
      }
      if (used > SIZE && !counted) {
        if (largerNow === LARGER_AT_ONCE) {
          refuse(503, "busy", "too many large requests at the moment, please try again");
          return true;
        }
        largerNow++;
        counted = true;
      }
      if (used > held.length) {
        const more = Buffer.allocUnsafe(Math.min(limit, 2 * used));
        held.copy(more);
        held = more;
      }
      piece.copy(held, used - piece.length);
      return true;
    };
    if (stated > limit) tooLarge();
  };
}

// The pages read "code" and "message" from JSON. A browser that has sent a form by
// itself shows plain words, and the page throws them after a server action.
function answer(req, res, status, code, message) {
  const words = req.headers["next-action"] || /\btext\/html\b/.test(req.headers.accept ?? "");
  const body = words ? message : JSON.stringify({ code, error: code, message });
  res.writeHead(status, {
    "content-type": words ? "text/plain; charset=utf-8" : "application/json",
    "content-length": Buffer.byteLength(body),
    "cache-control": "no-store",
    connection: "close",
  });
  res.flushHeaders(); // `write` sends nothing after a HEAD
  res.write(body);
}

const { createServer } = http;
http.createServer = (...args) => {
  const listener = args.pop();
  if (typeof listener !== "function") {
    throw new Error("request-size.cjs: a server is made together with the listener for its requests");
  }
  const server = createServer(...args, whole(listener));
  // Node leaves out the headers above a count, and the length of a body could be one
  // of them. All of them together have at most 16 KB.
  server.maxHeadersCount = 0;
  return server;
};

module.exports = { whole, SIZE, WITHIN, LARGER_AT_ONCE };
