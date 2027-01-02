# A signed-in device and its VPN, version 1

Somebody signs in with an email, and each of their devices gets a key of its own for the VPN. All of them pay from one balance, by the gigabyte. There is no limit of devices, and no free share beside the balance. Devices that nobody signed in go on as before, with the calls that they have.

The server's end is `coordinator/services/gateway-bff/internal/handlers/vpn_account.go` (section 1) and `coordinator/services/vpn-svc/internal/server/balance.go` (section 2).

Amounts are whole numbers as text, in thousand-millionths of a GRID: `"1600000000"` is 1.6 GRID. A GB is 1,073,741,824 bytes, both directions together. Each refusal is JSON with a `code`, and a `message` to show. A program goes by the `code`, and takes one that it does not know as "try again later".

## 1. With the sign-in of the person

All to `https://api.iogrid.org`, with `Authorization: Bearer <access token>` of `POST /v1/auth/code/use`. `401` `unauthenticated`: renew the sign-in and ask again.

**Make the key of this device**, once after the sign-in:

```
POST /api/v1/vpn/devices   {"name": "MacBook Air"}
201  {"id": "0b9c…", "name": "MacBook Air", "created_at": "2027-01-02T09:00:00Z", "key": "iog_…", "customer_id": "5d1f…"}
```

`key` is there this one time, so keep it where the system keeps passwords. `name` has 1 to 60 characters. Two devices may have the same name. When the answer is lost, ask again: the key that never arrived is of no use to anybody, and it stands in the list until somebody ends it. `400` `invalid_argument`: the name is empty or too long. `429`: too many keys in a short time. `409` `no_workspace`, here and at the balance: the person owns no workspace that could pay, which happens only to somebody who deleted it or came by an invitation; show the `message`.

**List the devices:**

```
GET /api/v1/vpn/devices
200 {"devices": [{"id": "0b9c…", "name": "MacBook Air", "created_at": "2027-01-02T09:00:00Z"}]}
```

**End the key of a device**, when its owner signs it out, or takes another one off:

```
DELETE /api/v1/vpn/devices/0b9c…
204
```

Its VPN goes off within about a minute. `404` `not_found`: the person has no such device, or it was ended before. Both are good when signing out. A program that signs out ends its key first and its sign-in after that.

**The balance:**

```
GET /api/v1/vpn/balance
200 {"available": "1600000000", "price_per_gb": "1000000000", "gift": "given"}
```

`price_per_gb` can change, so never write it into a program. `gift` is about the 2 GRID that each person gets once: `given`: they are in the balance, or were, whichever device asked for them, or another account with the same mailbox has had them; `waiting`: they are not there yet, because many people signed in today. Somebody who signs in with a wallet and no mail address does not get them. Each call of this kind asks for them again, and so does the first key. `"frozen": true` stands there only when we have stopped the account.

## 2. With the key of the device

All to `https://api.iogrid.org`, with the key as `api_key` in the body where there is one, else as `X-API-Key`. Never with the sign-in of the person. A device with a key never goes on with the number that it had before: when the key is refused, its VPN is off until somebody signs in.

**Connect** with `POST /v1/vpn/sessions/mobile`, or `/v1/vpn/sessions/home`, as before. The answer has one field more:

```
201 {"session_id": "77aa…", …, "balance": {"available": "1600000000", "price_per_gb": "1000000000"}}
```

| Refusal | Meaning | Say |
|---|---|---|
| `402` `balance_empty` | Less than one hundredth of a GB is left. The answer has `balance` too | "Your GRID is used up." Then how to get more |
| `403` `account_frozen` | We have stopped the account | the `message` |
| `401` | The key has ended | "This device was signed out." Then the sign-in |
| `503` | We cannot look at the balance now | "Try again in a few minutes." |

**While it is on**, ask at most once a minute:

```
GET /v1/vpn/sessions/77aa…
200 {"session_id": "77aa…", …, "balance": {"available": "1590000000", "price_per_gb": "1000000000"}}
```

What is used is taken from the balance about once a minute, in hundredths of a GB. When the balance is empty the VPN goes off, for all devices of the person, and the answer says why:

```
200 {"session_id": "77aa…", …, "ended": "balance_empty", "balance": {"available": "0", "price_per_gb": "1000000000"}}
```

`ended` is `balance_empty` or `account_frozen`, and missing for every other end. `balance` is missing while we cannot look at it: show the last one. After more GRID has come the device connects again with a new session. It does not do that by itself: whoever switched the VPN on did not ask for it to come back an hour later.

**Before connecting**, a device that has no sign-in at hand reads the same with `customer_id`:

```
GET /v1/vpn/customers/5d1f…/plan
200 {"balance": {"available": "1600000000", "price_per_gb": "1000000000"}}
```

A paid month that runs on this key goes first: until it is over nothing is taken from the balance, and the answer has `paid_until` as well.
