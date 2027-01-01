# @iogrid/sdk

TypeScript SDK for [ioGrid](https://iogrid.org). It is not on npm yet: use it from this repository.

```bash
git clone https://github.com/iogrid/iogrid
(cd iogrid/sdks/typescript && pnpm install && pnpm build)
npm install ./iogrid/sdks/typescript   # in your project
```

Node 18.17 or newer, Bun, Deno, browsers and edge runtimes. ES modules and CommonJS.

## Quick start

One call works today: it opens a VPN connection. You need an [invitation](https://manassa.om/#contact),
a key and the id of your workspace. Both are at [iogrid.org/builds](https://iogrid.org/builds).

```ts
import { IogridClient } from '@iogrid/sdk';

const apiKey = process.env.IOGRID_API_KEY!;
const iogrid = new IogridClient({ apiKey });

const s = await iogrid.requestMobileSession({
  customer_id: process.env.IOGRID_CUSTOMER_ID!, // the id of your workspace
  region: 'auto',
  client_public_key: process.env.WG_PUBLIC_KEY!, // made with: wg genkey | tee private.key | wg pubkey
  api_key: apiKey,
});
console.log(s.peer_endpoint, s.peer_public_key, s.customer_inner_cidr);
```

The answer has all that a WireGuard program needs for the connection. 2 GB a month are free. A month without a limit costs 60 GRID;
it is bought in the iPhone app.

## What is not open yet

The other methods are for what cannot be ordered yet, and the server answers them with `404`:

| Methods | State |
|---|---|
| `createWorkload` with `BANDWIDTH`, `DOCKER` or `GPU`, and `getWorkload`, `listWorkloads`, `cancelWorkload`, `streamWorkloadEvents` | refused today |
| `createApiKey`, `listApiKeys`, `deleteApiKey` | not there yet: make and end keys at [iogrid.org/builds](https://iogrid.org/builds) |
| `getUsage`, `getInvoices` | not there yet: see [iogrid.org/balance](https://iogrid.org/balance) |

**Builds of iPhone and Android apps** can be ordered by invitation, with the tool `iogrid` or an API of their own, and
not with this SDK: [how to](../../docs/how-to/submit-ios-build.md).

## Error handling

The SDK throws `IogridError` when the server refuses. Decide by `status`, not by the text of the message.

```ts
import { IogridError } from '@iogrid/sdk';

try {
  await iogrid.requestMobileSession(request);
} catch (err) {
  if (err instanceof IogridError && err.status === 503) {
    console.error('no computer is free in this region: try again in 15 seconds');
  } else {
    throw err;
  }
}
```

## Cancellation and timeouts

Every method takes an `AbortSignal`. `timeoutMs` in the constructor (30 s) is the limit of each request; `0` switches it off.

## Configuration

```ts
new IogridClient({
  apiKey: 'iog_…',                       // required
  baseUrl: 'https://api.iogrid.org',     // default
  timeoutMs: 30_000,                     // 0 = no timeout
  userAgent: 'my-app/1.0',               // appended to the SDK UA
  fetch: customFetch,                    // for tests / Cloudflare Workers
});
```

## License

Apache-2.0
