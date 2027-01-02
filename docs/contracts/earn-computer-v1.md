# The application that grows, version 1

How the panel of the VPN adds the parts with which a computer earns, and switches them. Why it is so: [ADR 0036](../adr/0036-the-application-grows.md). The **small one** is `iogrid-vpn` with its panel, the **big one** is `iogridd`. The VPN itself is [another contract](./vpn-computer-v1.md), and nothing of it changes.

Four talk to each other:

```
panel ── 1. which parts, how are they, on, off, connect ──> iogridd
  └───── 2. add a part, take all away (asks for the administrator) ──> iogrid-vpn earn ── the system's package manager
  └───── which parts are open today (so does iogrid-vpn earn) ─────> api.iogrid.org
```

| | Linux | macOS | Windows |
|---|---|---|---|
| The socket of `iogridd` | `/run/iogrid/iogridd.sock` | `/Library/Application Support/iogrid/run/iogridd.sock`, there since ADR 0011 | next |
| Who installs | `/usr/bin/iogrid-vpn earn` | `/Library/PrivilegedHelperTools/io.iogrid.vpn parts add`, [section 4](#4-what-the-app-of-a-mac-asks-iogrid-vpn-parts) | next: the signed installer |
| The question for the administrator | polkit, action `org.iogrid.vpn.earn` | of the system | of the system |
| What was added here | `/var/lib/iogrid-vpn/added.json`, for root alone | no note: there is one package, and it is there or not | next |

## The parts

| Word | What | Where |
|---|---|---|
| `internet` | Share my internet: people of the VPN go out through this home | Linux, macOS, Windows, from the version on that has ADR 0033 |
| `programs` | Programs of customers, each locked in, with the graphics card if a program needs one | Linux with systemd, a Mac with an Apple chip and macOS 26 |
| `models` | ioGrid's AI models | a Mac with an Apple chip |
| `iphone`, `android` | Builds and phones | a Mac with an Apple chip |

Whoever does not know a word leaves the part out.

**A part can be switched on only on a day on which it is open.** Our service says which ones are, to everybody and without a sign-in:

```
GET https://api.iogrid.org/api/v1/earn/open
{"open":["programs"]}
```

Each other answer, and none within 5 seconds, means that nothing is open. Such a part is shown as "Coming: customers cannot order this yet" and has no switch,
and the command says the same. So a part opens with a setting of ours (`IOGRID_EARN_OPEN` of gateway-bff) and needs no new version of the application. What somebody
has on stays on when the part closes, also when it is broken or waits for the account; it can be put right and switched off, and off it is coming again.

## 1. What the panel asks `iogridd`

The socket is the one of [`control.rs`](../../daemon/crates/core/src/control.rs): one question for each connection, a line of JSON of at most 8 KB. The answer is any number of lines `{"say":"..."}` and a last one, `{"ok":true}` or `{"ok":false,"error":"..."}`. The system says who asks.

| Line | Who | Last line of the answer |
|---|---|---|
| `{"cmd":"modules"}` | everybody at the computer | `{"ok":true,"modules":{…}}` |
| `{"cmd":"switch","module":"programs","on":false}` | root, and who set it up | as `modules`, after the change |
| `{"cmd":"switch","module":"iphone","on":true,"agreed":true}` | the same | the same. `agreed`: the person has read every sentence of `means`, and has said yes to that |
| `{"cmd":"connect"}` | the same | before it one line `say` with the address for the browser. It counts once, for 30 minutes, in a browser of this computer and of the account that has asked. One that root has asked for counts from each account |
| `{"cmd":"join","token":"…"}` | the same, and only on a Mac | as `modules`, once this Mac is in the account of which that is a pairing token (`POST /api/v1/provide/pairing-tokens`, good once, for half an hour). A Mac of another account moves, and is a new one there |
| `{"cmd":"sizes"}` | everybody at the computer, and only on a Mac | `{"ok":true,"kept":[…]}`: what could stay here if ioGrid were taken away, [below](#what-stays-on-a-mac) |

The address is `https://iogrid.org/connect#v=1&s=…&system=linux&name=…&memory=…&cpus=…&programs=on|off`, and `&machine=…` when the computer has been in an account before. The page there brings the permission of the account back to `POST http://127.0.0.1:7777/connect`, as on a Mac ([ADR 0011](../adr/0011-a-mac-joins-without-the-terminal.md)). **The address has a secret in it and never stands on a command line:** every account of the computer can read those.

Who may not hears `{"ok":false,"error":"…","why":"not_allowed"}`. A yes to a part that has `means`, without `agreed`, hears `"why":"read_first"`, and nothing changes: so a program that does not know of those sentences cannot say yes for a person who has not seen them. When our service did not answer a `join`, `why` is `offline`, and nothing has changed. An `iogridd` from before answers `this iogridd does not know that`: then it is too old, and the panel offers the newer one.

```json
{"ok":true,"modules":{
  "version":"0.1.23","mine":true,"connected":true,"account":"somebody@example.org",
  "parts":[{"id":"programs","state":"on","words":"waits for a program","cards":[{"name":"NVIDIA GeForce RTX 4090","cannot":""}]}]}}
```

| Field | |
|---|---|
| `mine` | whether the one who asks may change something |
| `connected` | whether this computer is in an account |
| `account` | in which one. Empty for who may not change anything |
| `state` | `off`; `starting`: it has been switched on and is not ready yet; `needs_account`: one step is left, in the browser; `waits`: it is on and takes nothing now, `words` says why; `on`: it runs, looked at just now; `broken`: it is on and does not run, `words` says why |
| `words` | one short sentence for people, or empty |
| `cards` | only at `programs`, and only when it runs. `cannot` says why no program can have that card |
| `means` | what the person has to read before he switches the part on, a sentence each: what runs here, what it takes, what he gets. Not there: nothing. On a Mac every part has it, on Linux none so far |
| `cannot` | why the part cannot be switched on here, or what comes first. Not there: it can |
| `here` | whether what the part downloads is on this computer already, and nothing of it is missing. Not there: it downloads nothing |

**Off counts at once**: what runs for customers in that part is ended within seconds. **On** lets `iogridd` start again when the computer is in an account, and so does the account itself. For a few seconds nobody answers then; that is `starting` and no fault. A computer without an account goes to `needs_account` at once.

The settings are those of `iogridd configure`, in the same file. Whoever changes them there sees it here, and the other way round. On a Mac they are also those of its local page (`iogridd services`) and of the page that connects it: each of them switches by the same function.

On a Mac `programs` needs `models` on, and goes off with it. `internet` needs an account first, because a yes to it counts for one account. `iphone` and `android` are `waits` while the VPN of this Mac is on: a virtual machine has no internet then.

## 2. Adding and taking away: `iogrid-vpn earn`

| Command | |
|---|---|
| `iogrid-vpn earn` | which parts this computer can have, and how each is |
| `sudo iogrid-vpn earn programs on` | if the part is open, or on already: adds what is missing, starts it, switches it on, and shows the address that connects the computer if it is in no account |
| `iogrid-vpn earn programs off` | switches it off. What was added stays. With `sudo`, unless one has set it up oneself |
| `sudo iogrid-vpn earn remove` | switches everything off and takes away what was added here, nothing else |

The panel runs the same file as root, through the system's question, with one more word at the end, `--lines`. Then it says what it does as lines of JSON:

```json
{"step":"list"}
{"step":"wait"}
{"step":"fetch","percent":40}
{"step":"install","percent":75}
{"step":"start"}
{"step":"done","percent":100}
```

`wait`: another program installs something just now, and this goes on after it, for 5 minutes at most. `remove` is the step of taking away. `percent` is of the whole way and never goes back. The last line is `{"step":"done","percent":100}` or `{"error":"<code>"}`:

| Code | In words |
|---|---|
| `coming` | Coming: customers cannot order this yet. Said before anybody is asked for a password. |
| `offline` | ioGrid's list of programs cannot be reached. Look at your network, then try again. |
| `busy` | This computer is installing something else just now. Try again when that is done. |
| `no_room` | There is not enough free space for this part. |
| `not_here` | This system cannot have this part. |
| `other_iogrid` | ioGrid was set up on this computer in another way already. It stays as it is: switch it on your page on iogrid.org. Also when something is to be taken away. |
| `not_allowed` | Only an administrator can do that. |
| `not_signed` | What came from the network does not carry our signature. Nothing was installed. |
| `read_first` | Read what this part means, then say yes. Only on a Mac so far. |
| `no_dialog` | This desktop cannot ask for the administrator. In a terminal: sudo iogrid-vpn earn programs on. Only the panel says it. |
| `broken` | That did not work, and nothing was switched on. |

Rules for who builds it:

1. It runs as root and takes two words, each from a list that stands in the program. No path, no address, no name of a package, nothing from the surroundings of who called it.
2. It writes down each thing just before it adds it, and takes out again what did not come. `remove` takes away only what stands there, and nothing beside an ioGrid that came in another way.
3. It writes the number of the person who asked into `/etc/iogrid/installed-by`, for root alone to change. That person may switch on and off from then on.
4. It does not touch the service of the VPN, its settings or its tunnel.
5. Breaking it off does no harm: the next run goes on where that one stopped. After a fall of the power while packages come, it takes those out and brings them anew, and `remove` takes the halves too.
6. What did not come up is not left running: the services that it has started are off again.

On a computer without a browser the last step needs another one: `iogrid-vpn earn programs on` shows `https://iogrid.org/connect?code`, whose page gives a code that counts once, and waits for the code.

### The packages

| Package | Brings | About |
|---|---|---|
| `iogrid` | `iogridd`, and two units for the system, which are off: `iogridd.service` and `iogrid-programs.service` | 20 MB |
| `iogrid-programs` | gVisor and containerd in `/usr/local/lib/iogrid-programs`. Their version is its version | 100 MB, 300 MB on the disk |

Both come from `releases.iogrid.org`, signed with the key `iogrid.asc`. The package `iogrid-vpn` brings that key and the entries for apt and dnf in `/usr/share/iogrid-vpn/`. They are laid into `/etc` with the first part, unless such an entry is there.

## 3. What the page asks the panel

Beside `/ask` of the VPN, behind the same door:

| | |
|---|---|
| `GET /earn` | `{"can":true,"why":"","there":true,"awaited":false,"modules":{…},"offers":["programs"],"ready":["programs"],"open":["programs"],"work":{"part":"programs","step":"fetch","percent":40},"trouble":"","removable":true}` |
| `POST /earn` with `{"part":"programs","on":true}` | starts it, and answers as `GET`. What is there is switched on at the socket; what is missing is added first |
| `POST /earn` with `{"connect":true}` | opens the browser of the person with an address of this door, which leads on to the real one: once, and only for his account |
| `POST /earn` with `{"remove":true}` | takes away what was added |

`can` is false where the system can have no part, and `why` is a code from above. `there`: whether `iogridd` answers. `awaited`: it does not, and it is on, so it is just starting. A part that was off before comes back off, and the page shows it so. `offers`: the parts that this computer can have. `ready`: those of them for which a switch is enough; with the others the page first says what will be fetched. `open`: the parts that are open today, asked anew every 30 seconds while the page is open; `null` while our service has not answered for the first time. `work` is there while something is being added or taken away; one at a time. Its first step is `ask`: the system's question for the administrator stands on the screen. Whoever closes that question has changed nothing, and that is no trouble. `trouble`: the code with which the last one ended.

Where no part can be added yet, as on Windows today, the answer is `{}`, and the page leads to iogrid.org. A Mac has no such page: its app asks what follows.

## 4. What the app of a Mac asks: `iogrid-vpn parts`

On a Mac there is one app, in Swift, and no panel. It runs the program of the VPN, `/Library/PrivilegedHelperTools/io.iogrid.vpn`:

| Command | Who | |
|---|---|---|
| `parts` | everybody | how everything is |
| `parts on <part> --agreed` | who set ioGrid up here | switches it on. Without `--agreed`, which says that the person has read every sentence of `means`: `read_first` |
| `parts off <part>` | the same | switches it off. A part that is off already is no error |
| `parts join` | the same | puts this Mac into the account of the person, without a browser. It reads one line from its standard input, `{"token":"…"}`, a pairing token that the app has got with the sign-in of the person. It ends when the Mac is in the account. The same account again changes nothing; out of another account the Mac moves to this one, and is a new one there |
| `sudo … parts add` | root | brings the whole ioGrid to a Mac that has the VPN alone. It switches nothing on. Where it is there and answers, nothing happens |
| `parts sizes` | everybody | what could stay on this Mac if ioGrid were taken away, and how much goes each time |
| `sudo … parts remove [--keep <word>,<word>] [--forget]` | root | takes the whole ioGrid, the VPN and the app off this Mac, but for what `--keep` names. Without a word everything stays that can. `--forget` takes that too, but for what `--keep` names, and the number of the VPN with a paid month on it |

Each answer is one line of JSON. All but the last two answer with how everything is then, on standard output, and end with 0. A no is `{"error":"<code>"}` with a code of section 2, on standard error, and the
command ends with 1. With `"words"` it says more than its code, in a sentence for people.

```json
{"parts":[{"id":"iphone","there":true,"on":false,"open":true,"state":"off","means":["…"],"cannot":"","words":"","download_bytes":69000000000,"disk_bytes":85000000000}],
 "account":"somebody@example.org",
 "whole":{"there":true,"awaited":false,"version":"0.1.25","mine":true,"connected":true,"download_bytes":15000000},
 "work":{"part":"","step":"","done":0,"of":0,"error":""}}
```

| Field | |
|---|---|
| `state`, `words`, `means`, `cannot` | as in section 1. `means` is empty while the whole ioGrid is not here: it says what each part means on this Mac. Then `cannot` tells only whether the Mac itself can |
| `on` | `state` is another than `off` |
| `open` | somebody can use this part today, or it is on |
| `there` | what the part needs is on this Mac, also what it has to download. Without the whole ioGrid: it was kept, and the next ioGrid finds it |
| `download_bytes`, `disk_bytes` | at most so much comes over the network, 0 when it is here already, and stays on the disk. Without the whole ioGrid, whose size is in `whole` |
| `account` | the account that this Mac works for. Empty: none, or the one who asks may change nothing |
| `whole.awaited` | it is there and does not answer. For some seconds after each change that is no fault |
| `work` | what comes just now. `part` is empty while it is the whole ioGrid. `step`: `fetch`, with `done` and `of` in bytes; `wait`, another installation goes first; `install`, with `done` of 100; `start`; `done`. With `error` it has ended so. An end is shown for a minute, then `work` is empty again |

**How a package comes on a click.** Our list of versions is not asked, because this is no update that comes by itself ([ADR 0035](../adr/0035-the-vpn-takes-its-next-version-itself.md)): a person has asked, and has given his
password. What counts is macOS. The package is that of the version that this program has, from our own address. It is fetched into a folder that only root opens, and there, before anything of it is unpacked, macOS has to say that it carries
the installer signature of our team and that Apple has notarized it. Then its papers have to name our identifier and exactly this version, and the programs in it our team. Anything else is `not_signed`, and it is deleted. Apple's
installer installs it from that same folder. One runs at a time, the next one hears `busy`. Who ends the app, or the command while it fetches, has changed nothing; once Apple's installer has begun, it goes on to its end.

The installer's own script asks nothing and opens nothing then: the app shows how far it is, and it is not started again. The VPN stays as it is, on or off.

### What stays on a Mac

What a person has downloaded for a day he can keep when he takes ioGrid away: the next installation finds it, and nothing comes twice.

```json
{"kept_can":[{"id":"iphone","name":"Downloads for iPhone apps","bytes":91000000000},{"id":"settings","name":"Settings","bytes":4096}],"always_bytes":61000000}
```

| `id` | |
|---|---|
| `iphone`, `android` | the images for these builds, also one that is half here |
| `models` | ioGrid's AI models, and what runs them |
| `settings` | the key of this Mac in the account, and what was chosen. With it the next ioGrid here is in the account at once, as the same Mac |

Only what is here is in the list, also after an earlier removal that has kept it. When nobody can say what is here, because `iogridd` does not answer or the note is missing, all four are in it with 0 bytes, and so the person is asked about each. An empty list means that there is nothing. `always_bytes` is the app and the programs.
An `id` has only small letters. `parts remove` does not know another word, and changes nothing then.

1. **Keep first, delete after.** `iogridd` is ended, and everything that it has started. Then a note says what stays: `kept.json` in the folder of `iogridd` for root, and a copy in `/Library/Application Support/iogrid` for everybody to read. Both are on the disk before
   the first file goes. When they cannot be written, nothing is deleted, and the person hears why.
2. What stays is moved nowhere. Its folder belongs to root from then on, and nobody else gets in, because the account of `iogridd` goes too.
3. The whole ioGrid goes first, the VPN and the app last. Whatever stops it in the middle, the app is there to ask again, and the same once more goes on from there.
4. An `iogridd` from before this does not know `--keep`. Then nothing is deleted, and it is never asked again without that word.
5. The next installation gives the folder to the new `iogridd`. **Every part is off then**, also with kept settings: whoever takes ioGrid away has taken back each yes. What was kept of a part that is off is not cleared away as it would be otherwise. That ends when the part is switched on.
6. **Only `--forget` deletes what could stay.** Without a word it stays, also the next time. When there is nothing of that kind, all goes without a word too, the number of the VPN with it.
7. When the note is missing or broken, what lies in the folder counts, and a new note says it. What is not ours in there stays. An `iogridd` that finds its note broken switches every part off.
8. Root starts nothing that others than root can change, nor what lies in a folder that they can change. Then nothing is removed, and `words` has the line that repairs it.
9. What can never be done holds up nothing. macOS may refuse to delete the account of `iogridd`, and a file of the VPN may not go when its service has gone: the rest goes on.

The app that has asked is not ended. It is gone from the disk, says so, takes its own job out of `launchd` and ends. `iogridd uninstall --keep <word>,<word>` does the same for the whole ioGrid alone; without `--keep` it takes all away, as ever. A yes is answered with `{"kept":["iphone"]}`, which is what really stays. With `"words"` something could not be removed, and it says what, with the line for the Terminal: whoever shows "Done" shows that too.

A new field, a new state or a new code may come in this version. What is here keeps its name and its meaning.
