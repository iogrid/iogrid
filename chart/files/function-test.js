// The function test of ioGrid (templates/tests/function-test.yaml). It uses the product the way the
// website does and needs nothing outside the namespace. Everything it writes belongs to one fixed person,
// so a hundred runs leave no more behind than one. The two arguments are the beginnings of the last line.
"use strict";
const { readFileSync, existsSync } = require("node:fs");
const net = require("node:net");
const [passLine, failLine] = process.argv.slice(-2);
const files = "/var/run/secrets/iogrid";
const person = "function-test@iogrid.invalid";
let token;
const address = (name, port = 8080) => `http://${process.env.RELEASE}-${name}:${port}`;
const pause = (ms) => new Promise((done) => setTimeout(done, ms));

async function call(method, url, { body, as, secret, outside } = {}) {
  const headers = {};
  if (body) headers["content-type"] = "application/json";
  if (as || secret) headers.authorization = `Bearer ${token}`;
  if (as) headers["x-iogrid-user-id"] = as;
  if (outside) headers["x-iogrid-from-outside"] = "1"; // as the public routes do (templates/httproutes.yaml)
  const answer = await fetch(url, {
    method, headers, body: body && JSON.stringify(body), redirect: "manual", signal: AbortSignal.timeout(10_000),
  });
  const text = await answer.text();
  let json;
  try { json = JSON.parse(text); } catch { /* not every answer is JSON */ }
  return { status: answer.status, json, text };
}

function expect(what, good, answer) {
  if (!good) throw new Error(`${what}: ${answer ? `answer ${answer.status}` : "not so"}`);
  console.log(`ok   ${what}`);
}

// Every process is there, and has reached its own database. Ends 60 seconds before the pod's deadline.
async function ready() {
  const end = Date.now() + 240_000;
  const names = ["identity-svc", "providers-svc", "workloads-svc", "vpn-svc", "vpn-gateway", "billing-svc", "antiabuse-svc", "gateway-bff"];
  const urls = [...names.map((n) => `${address(n)}/readyz`), `${address("web", 3000)}/readyz`, `${address("admin", 3000)}/readyz`];
  await Promise.all(urls.map(async (url) => {
    for (;;) {
      const status = await call("GET", url).then((a) => a.status, (e) => e.cause?.code || e.name);
      if (status === 200) return;
      if (Date.now() > end) throw new Error(`${url} is not ready: ${status}`);
      await pause(2000);
    }
  }));
  console.log("ok   every service is ready");
}

// One question to the event server: how many messages a stream holds.
function stored(stream) {
  const [host, port] = process.env.EVENTS.split(":");
  const file = `${files}/events-password`;
  const login = existsSync(file) ? { user: process.env.EVENTS_USER, pass: readFileSync(file, "utf8").trim() } : {};
  return new Promise((done, fail) => {
    const socket = net.connect(Number(port), host);
    let got = "";
    let asked = false;
    socket.setTimeout(10_000, () => socket.destroy(new Error("the event server does not answer")));
    socket.on("error", fail);
    socket.on("data", (data) => {
      got += data;
      if (!asked && got.includes("\r\n")) {
        asked = true;
        socket.write(`CONNECT ${JSON.stringify({ ...login, verbose: false, pedantic: false, lang: "node", version: "1", protocol: 1 })}\r\n`
          + `SUB answer 1\r\nPUB $JS.API.STREAM.INFO.${stream} answer 0\r\n\r\n`);
      }
      const refused = got.match(/^-ERR (.*)\r$/m);
      const message = got.match(/^MSG answer 1 (\d+)\r\n/m);
      if (refused) socket.destroy(new Error(`the event server refuses: ${refused[1]}`));
      if (!message) return;
      const from = message.index + message[0].length;
      if (Buffer.byteLength(got.slice(from)) < Number(message[1])) return;
      const answer = JSON.parse(got.slice(from).split("\r\n")[0]);
      socket.end();
      if (answer.error) fail(new Error(`stream ${stream}: ${answer.error.description}`));
      else done(answer.state.messages);
    });
  });
}

async function main() {
  token = readFileSync(`${files}/service-token`, "utf8").trim();
  await ready();
  const identity = address("identity-svc"), api = `${address("gateway-bff")}/api/v1`;

  for (const app of ["web", "admin"]) {
    const page = await call("GET", `${address(app, 3000)}/account`);
    expect(`${app}: the sign-in page answers`, page.status === 200, page);
    const csrf = await call("GET", `${address(app, 3000)}/api/auth/csrf`);
    expect(`${app}: a sign-in can be started`, csrf.status === 200 && !!csrf.json?.csrfToken, csrf);
  }

  const signIn = (options) => call("POST", `${identity}/internal/v1/users/sign-in`,
    { ...options, body: { kind: "magic_link", email: person, email_verified: true } });
  let a = await signIn();
  expect("accounts: a sign-in without the service token is refused", a.status === 401, a);
  a = await signIn({ secret: true, outside: true });
  expect("accounts: the service token does not count from outside", a.status === 401, a);
  a = await signIn({ secret: true });
  const me = a.json?.id;
  expect("accounts: the person is written", a.status === 200 && !!me, a);
  a = await signIn({ secret: true });
  expect("accounts: the same person is found again", a.status === 200 && a.json.id === me && !a.json.created, a);

  a = await call("GET", `${api}/me`);
  expect("API: nobody gets in without a token", a.status === 401, a);
  a = await call("GET", `${api}/me`, { as: me, outside: true });
  expect("API: the service token does not count from outside", a.status === 401, a);
  a = await call("GET", `${api}/me`, { as: me });
  expect("API: the person is known", a.status === 200 && a.text.includes(me), a);

  const theirs = (list) => (list.json?.workspaces || []).find((w) => w.name === "function-test");
  a = await call("GET", `${api}/workspaces`, { as: me });
  if (!theirs(a)) {
    a = await call("POST", `${api}/workspaces`, { as: me, body: { name: "function-test", plan: "free" } });
    expect("accounts: a workspace is written", a.status === 201, a);
    a = await call("GET", `${api}/workspaces`, { as: me });
  }
  const found = theirs(a)?.id, workspace = found?.value || found;
  expect("accounts: the workspace is read back", a.status === 200 && !!workspace, a);

  const keys = `${api}/customer/api-keys`, of = `?workspace_id=${workspace}`;
  a = await call("POST", keys, { as: me, body: { workspace_id: workspace, label: "function-test" } });
  const key = a.json?.id;
  expect("billing: an API key is written", a.status === 201 && !!key, a);
  a = await call("GET", keys + of, { as: me });
  expect("billing: the API key is read back", a.status === 200 && a.json.keys.some((k) => k.id === key), a);
  a = await call("DELETE", `${keys}/${key}${of}`, { as: me });
  expect("billing: the API key is taken back", a.status < 300, a);

  const providers = `${address("providers-svc")}/iogrid.providers.v1.ProviderRegistrationService`;
  const owner = { owner_user_id: { value: me } };
  a = await call("POST", `${providers}/IssuePairingToken`, { body: owner });
  expect("machines: no pairing without the service token", a.status === 401, a);
  a = await call("POST", `${providers}/IssuePairingToken`, { as: me, body: owner, outside: true });
  expect("machines: the service token does not count from outside", a.status === 401, a);
  a = await call("POST", `${providers}/IssuePairingToken`, { as: me, body: owner });
  expect("machines: a pairing token is written", a.status === 200, a);
  a = await call("POST", `${providers}/ListProviders`, { as: me, body: owner });
  expect("machines: the list is read", a.status === 200, a);

  a = await call("POST", `${address("workloads-svc")}/iogrid.workloads.v1.WorkloadSubmissionService/ListWorkloads`,
    { secret: true, outside: true, body: {} });
  expect("jobs: the service token does not count from outside", a.status === 401, a);
  a = await call("GET", `${api}/customer/workloads${of}`, { as: me });
  expect("jobs: the list is read", a.status === 200, a);
  a = await call("GET", `${address("vpn-svc")}/v1/vpn/customers/${me}/sessions`, { secret: true, outside: true });
  expect("VPN: the service token does not count from outside", a.status === 401, a);
  a = await call("GET", `${api}/customer/vpn/sessions${of}`, { as: me });
  expect("VPN: the list is read", a.status === 200, a);

  const before = await stored("AUDIT");
  a = await call("POST", `${address("antiabuse-svc")}/iogrid.antiabuse.v1.AbuseFilterService/CheckDomain`,
    { secret: true, body: { domain: "function-test.invalid", port: 443 } });
  expect("abuse checks: a destination is checked", a.status === 200, a);
  for (let i = 0; i < 15 && (await stored("AUDIT")) <= before; i++) await pause(1000);
  expect("events: the check is stored", (await stored("AUDIT")) > before);
  expect("events: the stream of the metering exists", (await stored("BILLING")) >= 0);
}

main().then(
  () => { console.log(`${passLine}sign-in, accounts, keys, machines, jobs, VPN, abuse checks and events work`); },
  (error) => { console.log(`${failLine}${error.message}`); process.exitCode = 1; },
);
