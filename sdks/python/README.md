# iogrid

Python SDK for [ioGrid](https://iogrid.org). It is not on PyPI yet: install it from this repository.

```bash
pip install "iogrid @ git+https://github.com/iogrid/iogrid#subdirectory=sdks/python"
```

Async, built on [httpx](https://www.python-httpx.org/). Python 3.10 or newer.

## Quick start

One call works today: it opens a VPN connection. You need an [invitation](https://manassa.om/#contact),
a key and the id of your workspace. Both are at [iogrid.org/builds](https://iogrid.org/builds).

```python
import asyncio
import os

from iogrid import IogridClient


async def main() -> None:
    api_key = os.environ["IOGRID_API_KEY"]
    async with IogridClient(api_key=api_key) as iogrid:
        s = await iogrid.request_mobile_session({
            "customer_id": os.environ["IOGRID_CUSTOMER_ID"],  # the id of your workspace
            "region": "auto",
            "client_public_key": os.environ["WG_PUBLIC_KEY"],  # wg genkey | tee private.key | wg pubkey
            "api_key": api_key,
        })
        print(s["peer_endpoint"], s["peer_public_key"], s["customer_inner_cidr"])


asyncio.run(main())
```

The answer has all that a WireGuard program needs for the connection. 2 GB a month are free. A month without a limit costs 60 GRID;
it is bought in the iPhone app.

## What is not open yet

The other methods are for what cannot be ordered yet, and the server answers them with `404`:

| Methods | State |
|---|---|
| `create_workload` with `BANDWIDTH`, `DOCKER` or `GPU`, and `get_workload`, `list_workloads`, `cancel_workload`, `stream_workload_events` | refused today |
| `create_api_key`, `list_api_keys`, `delete_api_key` | not there yet: make and end keys at [iogrid.org/builds](https://iogrid.org/builds) |
| `get_usage`, `get_invoices` | not there yet: see [iogrid.org/balance](https://iogrid.org/balance) |

**Builds of iPhone and Android apps** can be ordered by invitation, with the tool `iogrid` or an API of their own, and
not with this SDK: [how to](../../docs/how-to/submit-ios-build.md).

## Error handling

The SDK raises `IogridError` when the server refuses. Decide by `status`, not by the text of the message.

```python
from iogrid import IogridError

try:
    s = await iogrid.request_mobile_session(request)
except IogridError as err:
    if err.status != 503:
        raise
    print("no computer is free in this region: try again in 15 seconds")
```

## Configuration

```python
IogridClient(
    api_key="iog_…",                            # required
    base_url="https://api.iogrid.org",          # default
    timeout=30.0,                                # per-request seconds, None = no timeout
    user_agent="my-app/1.0",                    # appended to the SDK UA
)
```

## License

Apache-2.0
