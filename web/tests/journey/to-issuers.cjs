// Loaded into the website with NODE_OPTIONS=--require: its connections to Google and Apple go
// to the made-up ones of issuers.ts. The names stay, and so does the check of the certificate.
const tls = require("node:tls");

const [port, ...hosts] = process.env.MADE_UP_ISSUERS.split(" ");
const connect = tls.connect;
tls.connect = (options, ...rest) =>
  connect(hosts.includes(options?.servername) ? { ...options, host: "127.0.0.1", port: Number(port) } : options, ...rest);
