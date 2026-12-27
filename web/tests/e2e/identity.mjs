// Stands in for identity-svc, which needs PostgreSQL; with-backend.sh starts it. It knows the
// two questions that gateway-bff and the website ask before somebody signed in may go on, and
// answers as the real one does for an account that is there. tests/journey has the real one.

import { createServer } from "node:http";

const { LISTEN_ADDR = "", IOGRID_SERVICE_TOKEN: token } = process.env;
const [host, port] = LISTEN_ADDR.split(":");

createServer((req, res) => {
  const say = (status, body = "") => res.writeHead(status, { "content-type": "application/json" }).end(body);
  const asked = `${req.method} ${req.url}`;
  if (asked === "GET /readyz") say(200);
  else if (req.headers.authorization !== `Bearer ${token}`) say(401);
  else if (/^GET \/internal\/v1\/users\/[0-9a-f-]{36}\/gone$/.test(asked)) say(200, '{"gone":false}');
  else if (asked === "POST /internal/v1/invited") say(204);
  else say(404);
}).listen(Number(port), host);
