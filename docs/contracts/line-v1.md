# The line, version 1

How a request reaches a program on a computer at somebody's home. The computer opens one connection outwards to port 443; over it **we ask and the computer answers**.
Why it is so: [ADR 0015](../adr/0015-the-line.md). The tests of both ends read [`line-v1/vectors.json`](./line-v1/vectors.json); this text explains it.

| End | Code |
|---|---|
| Ours, `program-gateway` | `coordinator/services/build-gateway/internal/line` |
| The computer's | `daemon/crates/line` |

## 1. Opening

```
GET /v1/line HTTP/1.1            at the host that the computer knows for its other calls
Connection: Upgrade
Upgrade: websocket
Sec-WebSocket-Protocol: iogrid-line-1
Authorization: Bearer <the computer's credential, as for its other calls>
```

| Answer | Then the computer |
|---|---|
| `101`, with the same subprotocol | says hello within 5 s |
| `401` | asks for work without programs, and tries again after 10 minutes |
| `403`, `kind_not_allowed` | its owner's account has it for other work only, and pairing it again changes nothing: the same waiting as for `503` |
| `503` | a pod that ends, or programs are off: again after 0.5 s, then 1, 2, 4 … 60 s, each time with a random part of a quarter |
| anything else, or no answer | the same waiting |

Without that subprotocol the answer is `400`. The credential is in the header and never in the address.

## 2. Two kinds of messages

- **Text** is for the line itself: one JSON object of at most 4 KB, with its kind in `t`. A field that an end does not know is left out. A kind that it does not know ends the line.
- **Binary** is a piece, of at most 64 KB, of the bytes of **one HTTP/2 connection** in both directions, in order. Where a piece ends means nothing. We are the HTTP/2 client, the computer is the server. It begins after `welcome`, with our preface.

| `t` | From | Fields | Meaning |
|---|---|---|---|
| `hello` | computer | `version`; `key`, if it has one; `help`, if it has one; `help_others`, if so | Its first message |
| `welcome` | us | `number`, `key` | The line stands. `key` is for the next line, once |
| `alive` | both | | Every 2 s, whatever else is sent |
| `move` | us | | Open a second line now. This one ends when its requests are done, after 30 s at the latest |
| `bye` | us | `why` | Our last message. Then the WebSocket is closed |

## 3. Which line counts

A computer has one line. Each new one gets a **number**, from the database and not from a pod, that is higher than all before it for this computer.

- **With a key** the same running program comes back: after a break in the network, or because of `move`. The key is spent with that; `welcome` brings the next one.
- **Without a key** a program has just started. It gets the line as well, for a computer whose program fell over must come back at once.
- An older line then gets `bye` with `replaced`. When the new one came to another pod (section 6), or with the key and another `help` than before, the old one first serves what is open on it, for 30 s at most. Else it ends at once. Every 10 s a pod writes down that its lines live, and learns there if another pod has a newer one.
- Who gets `replaced` on his **newest** line stays away until the program is started again: another program works with the same credential. On an older line it means nothing.
- `why` = `key`: the key was spent before (the answer to it may have been lost). Come again at once, without one.
- `why` = `words`: something came that this version does not have. Again after 60 s at the earliest.

The computer keeps the key in memory only.

**`help`** is the place, 32 hex digits in lower case, at which this computer helps its own person with signing in ([sign-in-help-v1](./sign-in-help-v1.md)). It is there only while its owner has that switched on; anything else in the field is as if it were not there. We keep it in memory, as long as the line stands. When he switches it on or off, the computer opens a new line with its key, as after `move`. The place belongs to the newest line of that computer, and another computer that names it does not get it. A place stands in no log. A computer that only helps, without programs, has a line just while `help` is on.

**`help_others`** is `true` when its owner has said that it helps other people too ([sign-in-help-find-v1](./sign-in-help-find-v1.md)), and it could do that when it was asked last. Anything else, or no such field, is a no: then we never offer it to anybody. A change opens a new line, as with `help`.

## 4. Alive and gone

Whatever comes counts as a sign of life. After **6 s with nothing** an end closes the line.

- **We** then answer new requests at once with `503` and `computer_gone`. The requests under way fail with the same answer, or their answer breaks off if it has begun. **We never repeat one**: it may have done something.
- **The computer** lets its programs run and opens a new line. Its poll says whether they are still wanted ([programs-v1](./programs-v1.md), section 4).
- It names `program` in its poll only while its line stands, so without a line it gets no new program.

## 5. A request

```
<method> /v1/runs/<run>/http/<path and query as the customer wrote them>
```

`<run>` has 32 hex digits. The computer cuts off what is in front of the program's own path and passes the rest on as HTTP/1.1.

- **Headers.** Ours are the customer's, without his ioGrid key, without the headers that end at each hop (RFC 9110, 7.6.1) and without what our edge has put in. `Host` is `localhost`.
- **The headers of an answer** have at most 48 KB, counted as HTTP/2 does (name, value and 32 bytes for each), and the name and the value of each one at most 16 KB: HTTP/2 packs rare letters into up to 28 bits, and our end takes no text that is longer than 64 KB when packed. With more, the computer answers this one request with `502` and `Iogrid-Line: program`. Our end takes 64 KB; far more than that would end the whole line, with the requests of all others on it.
- **Bodies** flow both ways as they come. HTTP/2 slows the sender down when the other end does not read.
- **At most 16** requests at once for each run, 128 on a line. The run of the owner's own devices has places of its own beside these ([vpn-v1](./vpn-v1.md), section 4).
- `404` with the header `Iogrid-Line: no-run`: this run is not here, or takes no requests now. We answer `503`. The customer's program cannot send this header: the computer takes it out of its answers.
- `502` with `Iogrid-Line: program`: the program did not answer. We answer `502` and `program_failed`.
- No CONNECT, no WebSocket, no push in version 1.

### For help with signing in

```
POST /v1/help/<help>/join        or /ask or /let-in
```

The body has at most 1 KB, the answer 8 KB. Both are those of [sign-in-help-v1](./sign-in-help-v1.md) and, for `let-in`, [sign-in-help-find-v1](./sign-in-help-find-v1.md), unchanged, and so is the status. Nothing of the caller goes along, no header and no address. Any other path or method is `404` with `Iogrid-Line: no-run`. These requests have places of their own, so they take none from a run.

## 6. When we bring a new version

1. The old pod gets the signal, sends `move` on all lines at once and answers new ones with `503`.
2. Each computer opens its second line. It reaches the new pod, if need be after some tries, 0.5 s apart.
3. The old line serves what is open on it, for 30 s at most. It gets no new requests once its number is not the newest.
4. For its first 30 s a new pod lets a request wait up to 10 s for a line that it knows of from the database, instead of answering `503`.

**There is one pod.** A line is in the memory of one pod, and only that one can use it. A second one needs a way from pod to pod first.

## 7. A later version

Another way to talk gets another subprotocol, `iogrid-line-2`; we then take both. A new field in a text message needs no new version. Neither end sends a new kind before the other has named it in a field of `hello` or `welcome`.
