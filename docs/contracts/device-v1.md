# A program gets its key, version 1

How a program on somebody's own computer gets a key of their workspace without anybody copying one. It is the device authorization grant of [RFC 8628](https://www.rfc-editor.org/rfc/rfc8628). Why it is so, and what can go wrong: [ADR 0023](../adr/0023-a-program-asks-for-its-key.md). The code: `coordinator/services/build-gateway/internal/device`.

Address: `https://build.iogrid.org`. Both calls are a `POST` without a key, with a form (`application/x-www-form-urlencoded`) or JSON. A field that we do not know is left out. **While this way is off, both answer 404.** Anything else than 404 means that it is there.

## 1. Ask

`POST /v1/device/code`

| Field | |
|---|---|
| `client_id` | the program, in small letters, digits and `-`, at most 40: `agenity` |
| `client_name` | what the person reads, 1 to 40 letters: `Agenity`. The key gets this name |
| `scope` | one of the two: `ai` opens [`/v1/ai`](../operator/ai-models.md), `programs` opens [`/v1/programs`](./programs-v1.md) and what is below it, and is there only while ioGrid takes programs. Whoever needs both asks twice |

```json
{
  "device_code": "<43 characters, for the program alone>",
  "user_code": "WDJB-MJHT",
  "verification_uri": "https://iogrid.org/connect/app",
  "verification_uri_complete": "https://iogrid.org/connect/app?code=WDJB-MJHT",
  "expires_in": 600,
  "interval": 5
}
```

Open `verification_uri_complete` in the browser of the person, and **show `user_code` beside it**: they compare the two. Where there is no browser, show `verification_uri` and the code.

## 2. Come for the key

`POST /v1/device/token`, every `interval` seconds

| Field | |
|---|---|
| `grant_type` | `urn:ietf:params:oauth:grant-type:device_code` |
| `device_code` | from the first answer |
| `client_id` | the same as before |

Nobody can say yes to `programs` for a workspace that may not order any yet: the page says so, and the question stays open.

After the yes: `{"access_token": "iog_...", "token_type": "Bearer"}`. **The key comes once.** Keep it as you keep a password. It is good for its `scope` alone, until somebody ends it on the website under "Builds and keys" or whoever said yes leaves the workspace.

Before that, 400 with `{"error": "...", "error_description": "..."}`:

| `error` | What to do |
|---|---|
| `authorization_pending` | nobody has answered yet: go on |
| `slow_down` | wait 5 seconds longer between two calls, from now on |
| `access_denied` | the person has said no: stop |
| `expired_token` | the ten minutes are over, or the key was lost on our side: ask anew, if the person wants |
| `invalid_grant` | there is no such code, or its key was handed out: stop |
| `invalid_scope` | there is no such `scope`, or for `programs`: ioGrid takes none at the moment. Go on without it, or ask for `ai` alone |
| `invalid_request`, `unsupported_grant_type` | a mistake of the program |

Other answers: 429 `temporarily_unavailable` (20 questions in ten minutes from one address), 503 `temporarily_unavailable` and 500 `server_error`: keep the code, wait, and come again.
