# phones-v1: how a phone's data gets into a machine and out of it again

A phone that stays has data; the machine under it is new each time ([ADR 0008](../../adr/0008-phones-that-stay.md)). One stretch of time in
one machine is an **opening**, and each opening has the next number of its phone. The program of the device fetches the data before the phone
starts and saves it afterwards, straight to `build-gateway`. The picture and the fingers are [demo-v1](../demo-v1/README.md), as ever.
[`vectors.json`](./vectors.json) has whole conversations. The tests of `build-gateway` play them against the service, those of the program
for the device against its stand-in of the service, so both ends mean the same.

## What the order gives

Beside what demo-v1 says, only for a phone whose data is kept:

| | |
|---|---|
| `PHONE_DATA_URL` | `https://…/v1/phones/<phone>/openings/<number>`, without a slash at its end |
| `PHONE_KEY`, a secret | 43 letters, for `begin` and nothing else |

**No `PHONE_DATA_URL`: nothing is fetched and nothing saved.** The phone is a temporary one, or its data is not kept yet. Neither is an error.
One without the other is a fault of the order: the program ends before it starts a phone.
The app comes with every order, as before (`DEMO_APP`), also when the data has it already. A phone without any app is saved and comes back like every other one.

## The five calls

Each is `PHONE_DATA_URL` and what stands here, with `Authorization: Bearer <key>`. Answers and errors are JSON, but for the data itself.

### 1. `POST /begin`: who I am, and what there is

The program makes a key of its own: 256 random bits as 43 letters (base64url, no `=`), like all keys here. It sends the SHA-256 of these 43
letters, and shows `PHONE_KEY` with it, once:

`{"key_sha256":"0f00…cd1a"}` gives `200`

```json
{"opening": 7,
 "data": {"version": 12, "recipe": "android-1", "platform_version": "34", "size": 3040870, "sha256": "0505…9aec", "saved_at": "2026-12-26T01:05:00Z"},
 "save_every_seconds": 300, "end_within_seconds": 600, "most_bytes": 1073741824}
```

- **`data` is `null`: nothing was ever saved.** The phone starts empty. Only then: whatever else goes wrong with the data, no phone starts.
- From here on the other calls take the program's own key only. It stays in the memory of the program: in no file, no environment and on no
  command line, for an app in the phone may be able to read those. So `begin` comes **before any program runs that is not ours**.
- The answer was lost: the same call with the same sum gives the same answer. With another sum: `409 key_spent`.
- `save_every_seconds`: how often to save while somebody uses the phone. `0`: only at the end.
- `end_within_seconds`: how long after the end of the visit the service waits for `done` before it takes the machine away.
- `most_bytes`: a package may not be larger. 1 GiB takes 7 minutes at 20 Mbit/s, so it fits into `end_within_seconds` from the line of a home.

### 2. `GET /data`: the package

`200` with the bytes of the version that `begin` has named, `Content-Length` and `X-Iogrid-Sha256`. The program compares size and checksum
before it unpacks anything. No `Range`: a transfer that breaks off is begun again. `404 no_data` when there is nothing; `409 saved_already` once
this opening has saved.

### 3. `PUT /data`: a save

| Header | |
|---|---|
| `Content-Length` | must be there, and above 0 |
| `X-Iogrid-Sha256` | of the package, 64 hexadecimal digits |
| `X-Iogrid-Save` | the number of this save in this opening: 1, 2, 3. A new package has the next number; **the same package sent again has the same one** |
| `X-Iogrid-Recipe` | `android-1`, `iphone-1` or `iphone-2` (a whole iPhone, with all its apps): how the package was made, and what can unpack it |
| `X-Iogrid-Platform-Version` | of the system that wrote the data: `34` for Android (its API level), `26.5` for iOS |

`200 {"version":13}`. **Only this answer says that the save counts.** Then it is the state of the phone, and the one before is kept for the case that
it cannot be read. The service never looks into a package: what is in it, and how it is protected against a broken one, is up to the
program (`demo-device/internal/keep`).

### 4. `POST /apps`: the apps are on the phone, or not

Only from a phone with several apps (demo-v1, `DEMO_APPS`), once, when it has tried to install all of them and before its owner gets it. It says which of them the phone
did not take, by the package or `CFBundleIdentifier`, each with the reason in one line, up to 400 characters: what our program says about it, and the system's own words where there are some.
`{"not_installed":{"org.example.notes":"this app needs a newer Android than 14 (its minSdk is above 34) (INSTALL_FAILED_OLDER_SDK)"}}` gives `204`, and `{"not_installed":{}}` says that all of them are there.

So whoever opens the phone hears it at once. An app that was not in the list of this opening, or of which there is another build in it by now, changes nothing. The same again: `204`.
The program waits for the answer 3 seconds at most and goes on without it: a service from before has no such call (`404`), and hears of these apps with `done`, without a reason.

### 5. `POST /done`: the phone has saved

`{"last_save":3}` gives `204`. It says: the phone is off, the last save that counts is this one, and nothing more comes. **The service takes the machine
away at once and the owner can open the phone again,** so it is the last thing that the program does before it ends with 0. `last_save` is 0
when this opening has saved nothing. Without a `why` that means that the app was never open in it, so the data is as it was: nobody has lost anything.

When the end of this opening is in no save, or the phone never came, the reason goes with it: `{"last_save":2,"why":"too_large"}`.

| `why` | | What the owner reads |
|---|---|---|
| `too_large` | a save was refused with `413` | what came after the last save is lost; remove something |
| `not_sent` | the service, its store or the line did not take it in time | what came after the last save is lost |
| `not_packed` | the phone did not shut down, or the package could not be made | the same |
| `unreadable` | the data came, and its size, its checksum or its content is wrong, or the phone does not start with it | he can open the phone with the version before. Nothing is overwritten until he has chosen |
| `other_system` | the program does not know the recipe, or the data is from a newer system than that of this machine. No phone was started | the data is safe, the phone cannot be opened at the moment. We get an alarm |

A phone with several apps (demo-v1, `DEMO_APPS`) says here what happened to one of them, by its package or `CFBundleIdentifier`. The field is there only when there is something to say:
`{"last_save":3,"apps":{"org.example.notes":"removed","org.example.shop":"not_installed"}}`

| | |
|---|---|
| `removed` | its owner has removed it on the phone itself. The service takes it out of the list, unless he has put another build of it there meanwhile. That may be the last one: the phone stays, without any app |
| `not_installed` | it did not get onto the phone in this opening. What was saved of it is carried along, and the card of the phone says so. The reason came with `apps` |

Another word, or an app that was not in the list of this opening, changes nothing.

The same `done` again: `204`. With the last three the save of a pause is over as well; the service waits for nothing.

## When

1. Hello to the relay (demo-v1), `begin`, `GET /data`, unpack, start the phone, bring the app in, first picture. As long as this lasts the
   device says `booting`, as ever; demo-v1 has no new word.
2. Every `save_every_seconds`, when something was touched since the last package was made: pack, `PUT /data`. One at a time.
3. The end of the visit: the relay closes with 1000, or the program gets TERM, or the relay is lost for good. No more pictures, the phone shuts
   down in order, pack, `PUT /data` with the next number, `done`, exit. This save is made whenever the app was open, touched or not: an app that starts may
   renew its sign-in, and many servers take the old one back in that moment. A save that is on its way when the visit ends is not waited for: a newer one follows.
4. Without `done` the service waits until the order has ended or `end_within_seconds` are over, whichever comes first. Then the last save that
   arrived is the state of the phone.

## Saves that come late, twice or in part

| | |
|---|---|
| **cut in the middle** (the line breaks, the Mac vanishes) | nothing of it counts and nothing of it is kept. The version before is still the state of the phone. The program sends the package again, from its start and with the same number |
| **the answer is lost** | the same package with the same number gives the same answer; it does not count twice |
| **the same number, another content**, or a number below the last one | `409 old_save`. The last one stays |
| **wrong checksum** | `400 checksum_mismatch`, nothing is kept. Send it again |
| **late, and this opening is still the newest** | it counts, also after the visit has ended |
| **an old opening saves after a newer one was begun** | `409 not_newest`, for ever. The service begins no new opening before the old one is `done`, its order has ended or its time is over, so this is a machine that everybody took for dead |
| **the phone was deleted** | a save counts as long as its owner can bring it back: he then finds the newest state. Afterwards `410 phone_gone` |

## Errors

`{"error":"<code>","message":"<a sentence>"}`, as everywhere in this service.

| Status | Codes | The program |
|---|---|---|
| 400 | `checksum_mismatch`, `transfer_broke_off` (nothing came for a minute, or less than 50 KB a second) | tries again |
| 400, 411 | `invalid_header`, `invalid_body`, `length_required` | stops: it has a fault |
| 401 | `bad_key`: the phone, the opening or the key is not that one. The same after `done` | stops |
| 404 | `no_data` | stops |
| 409 | `key_spent`, `saved_already`, `old_save`, `not_newest`; `data_unreadable`: a save of an opening whose data the service itself could not read | stops |
| 410 | `phone_gone` | stops |
| 413 | `too_large`: above `most_bytes` | stops, `done` with `too_large` |
| 507 | `store_full`, `store_unavailable` | tries again |
| 408, 429, 500, 502, 503, 504 | whatever they say | tries again |
| no answer | | tries again |

**Tries again** = after 1, 2, 4, 8 and then every 15 seconds, or after `Retry-After`; for `begin` and the package that is fetched for 5 minutes in
all (a transfer in which bytes arrive goes on), for the last save as long as `end_within_seconds` last, less what `done` takes. A save in between is not tried again when the next one is due.
**Stops** in `begin` or while fetching: no phone starts, and the order ends with an error. An answer that is not JSON came from something on the way;
its status counts.
