# ADR 0011 — A Mac joins without the Terminal, over its owner's browser

Date: 2026-12-26

## Context

Until now an owner added a Mac with a command that holds a code of his account. Many people
have never opened the Terminal. They know a file that one opens and clicks through. Such a
file is the same for everybody, so no code can be in it. How does the Mac get into the right
account then?

The person sits at the Mac, and he is signed in to the website in the browser of that Mac, or
can sign in there. The two have to find each other, and nobody else may get in between.

## Decision

**The way of the owner.** "Download for Mac" on the page "Add a machine" gives one small file.
Apple's installer asks for the password of the Mac. At its end the browser opens `/connect`.
Whoever is not signed in signs in and is back on the same page. The page names the Mac, asks
"Connect this Mac to `<his address>`?", and has a switch for each thing that the Mac may do for
others. He presses Connect, and the page shows the Mac as connected and what comes next. A Mac
that was in an account before stays there: no page, no question.

**The way back goes over the Mac itself** (the loopback redirect of RFC 8252). The program
listens on `127.0.0.1:7777` as it did before. It makes a secret and opens
`https://iogrid.org/connect#<secret, name and size of the Mac>`. On Connect the page gets a
pairing token, the same that the command has, and sends the browser to
`http://127.0.0.1:7777/connect#<secret, token, switches>`. The page there gives them to the
program with a POST. The program pairs itself, keeps what was chosen in its settings, and sends
the browser back to `/connect#connected`.

```
installer or icon -> program: an address, please
program -> browser: https://iogrid.org/connect#secret,facts
owner: signs in, chooses, Connect
website -> browser: http://127.0.0.1:7777/connect#secret,token,switches
browser -> program: POST secret, token, switches     (counts once)
program -> providers-svc: pairs with the token
program -> browser: https://iogrid.org/connect#connected
```

- Everything secret stands behind the `#`, which a browser sends to no server, and both pages
  take it out of the address at once. The website goes to `127.0.0.1` only as a whole page and
  never with a `fetch`: Chrome asks people for a permission then, and Safari may refuse it.
- **No time limit that the owner can notice.** The secret counts for 30 minutes and once. The
  ioGrid icon at the top of the screen says "Not connected yet. Connect this Mac" for as long as
  that is so, and each click makes a new one: a week later, after a restart, or after the page
  was closed. `iogridd connect` does the same for whoever has no icon.
- **When the browser cannot reach the program** (another program has the port, or it is the
  browser of another device), the page says to open it on the Mac with the icon, and offers the
  command.
- The command stays, as the second way on a Mac and the only one on Linux. Its code is the
  owner's own, counts once and for 30 minutes.
- **The account is the one on the page.** The page says whose account it has shown, and
  the server gives no token when somebody has signed in with another one since. The token
  carries a hint of the address (`al…@example.com`), covered by the hash that the server has of
  it, so the Mac can say whose it is and no server keeps anything new.
- **A Mac that says it is connected may not be, or not here.** The page looks whether it is
  among the machines of whoever is signed in. If not, it goes the way of a new Mac, with a
  token. The server takes a removed one back, and refuses one that is in another account.

**Two switches, iPhone and Android, both off.** They take very different things of a Mac: 50
to 85 GB against 5 GB. Each one says what it needs, takes and pays. What a Mac can never do is
grey, with the reason. A Mac below 16 GB is offered one switch, "Android phones": the program
says `only=phones` behind the "#" from version 0.1.9 on, and without it the page asks for the
newer program first. The words of the yes are those of the question in the Terminal; a test
holds them against each other. A choice that the owner has made in another way
(`ios_runner = "native"`) is shown and never changed.

**A third one, "Your internet connection", is grey: not open yet.** The program has its setting,
`share_connection`, for proxy and VPN alike. It is off, also where the line is missing, and then
the program refuses every customer before anything leaves the machine. The same rule holds for
it: on only at the machine (`iogridd configure --share-connection yes`), and off counts at once,
also for what is open. The page cannot send it, so no page can switch it on. Off is for now only
at the machine too, with the same command: the program understands `connection` in an order to
switch off, but the website has no button for it and no service sends that word yet.

**On only at the Mac, off from everywhere.** The switches come with the secret, so they were
set at the Mac, by its owner or by a program in his account there (see "What is left"). No server
of ours can switch anything on, and a stolen account cannot either. That is why a fresh sign-in
is not asked for. Later the owner changes them at the Mac with the same page (the icon says
"Choose what this Mac does for others"). Switching iPhone and Android off needs no Mac: "Your
machines" shows both, and "Switch off" works on any device. The worst that somebody with a stolen
account can do is that a Mac does nothing.

**How the Mac hears that.** It asks `workloads-svc` for work every ten seconds, and the answer
says "switched off: iPhone, order 3" until the Mac says that order 3 is done. This is the only
order that a Mac takes from us, and the program has no word for "on". It writes the change into
its settings together with the number, so each order counts once: what the owner switches on
again at the Mac later stays on. An older program does not know it. The page then has no switch
and says that the switches come with an update.

**A customer who works there is not cut off.** After a change, on or off, the Mac takes nothing
new (`renews` in its poll). A build goes to its end. An open phone tells its customer, is saved and
closed, and opens again on another Mac: a phone may stay open for weeks, and the program would
wait as long ([ADR 0012](0012-a-mac-gets-new-versions-from-us.md#a-phone-that-has-to-go)). Then the program starts again with the new settings.

**Large parts only after a yes, and gone after a no.** The package has the program and the icon.
Tart, Softnet and, for Android, Apple's Rosetta belong to root, and the program is not root. A
third service of launchd, `org.iogrid.tools`, runs as root only while the program asks it. It
knows three words, `put`, `put-with-rosetta` and `remove`, and what it does is the part
`vm-tools` of `install.sh`, which the program carries with it: fixed versions, fixed checksums,
one place for both. After a no the program deletes the images and downloads of that switch, and
without any switch the two tools too. Rosetta stays: other programs may need it.

**Too little space is no reason for grey.** The switch says how much is free, how much is needed
and how much is to be made free. The page cannot ask the Mac again before it is connected, so it
counts down after Connect, with what the Mac says to the server once a minute.

### What somebody could try

| Attack | What happens |
|---|---|
| A stranger sends a customer the link of HIS Mac, and the customer presses Connect | His browser goes to his own computer. Nobody waits there with that secret, so nothing is connected and the stranger gets nothing. The token runs out |
| A website sends the browser to `127.0.0.1` with a token of its own account, to get the Mac | It does not know the secret: 244 random bits, once, 30 minutes |
| A website asks the port with a script, or lets its own name lead there | The program answers only to the host `127.0.0.1:7777`, takes a POST only from its own page, and lets no page put it into a frame |
| The link is opened on a telephone or another computer, where anything may listen on that port | The page connects only in a browser on a Mac. Elsewhere it says "Open this on the Mac itself" and asks for no token |
| Whoever breaks into the account of the service wants to run a program as the owner, over the icon | The icon and `iogridd connect` open only `https://iogrid.org/connect#`, whatever the service answers |
| Text in a link ("call this number") | The link has numbers and the name of the Mac, cut to 64 letters. Every sentence is the page's own |
| Another person with an account on the same Mac | Only an administrator, or who has installed it, gets an address; the kernel says who asks. The secret is on no command line and in no log |
| Whoever breaks into the account of the service wants root | The socket of the root service takes one of three words: two fetch the same files with the same checksums, and one deletes that folder. Root does neither where others can change a folder above it |
| Somebody with the owner's account, or one of our servers, wants to let programs run on his Mac | There is no such order. They can switch off, and then the Mac earns nothing until its owner is there |

What is left:

- Whoever controls our website could draw the switches wrongly while an owner has them open at
  his Mac. Not the one of "Share my internet": the program asks for that again itself
  ([ADR 0033](0033-a-home-is-a-place-of-the-vpn.md), decision 2).
- A program that runs in the OWNER's account on his Mac is, for macOS, the owner. It can ask for
  the address too, and with it switch something on, or connect a Mac that is in no account yet to
  somebody else. Therefore the icon always shows the account and what is on, and says "Changed"
  beside itself until the owner has looked. That helps him to notice, and protects from nothing:
  such a program can silence the word too, and the icon shows an address in a short form
  (`al…@gmail.com`) that can be of somebody else.
- On a Mac where ioGrid does not run, another program can listen on that port. If its owner
  opens a stranger's link there and presses Connect, it gets a token, and with that somebody can
  add a machine of his own to the owner's account. The owner sees it under "Your machines", and
  private work needs a machine that he has had checked.

### Who keeps what

| Who | What |
|---|---|
| The Mac | the owner's yes for each switch, in its own settings; the hint of the account; the hash of the secret and its end, in the closed folder of the service, so that a new start of the program in between costs nothing |
| `providers-svc` | the hash of the pairing token, as before |
| `workloads-svc` | in the row of the Mac: the number of the last order to switch off, what it was about, and the last one that the Mac has done. Also whether the Mac waits for a new start |
| The browser | the secret and the facts of the Mac, until it is connected, at most 30 minutes |

## Apple's signature

macOS refuses a downloaded package without a signature of Apple, which is worse than the
Terminal. So the setting `IOGRID_MAC_DOWNLOAD_URL` of `web` is empty until there is a signed
one, and then no page offers a file. In the same way `IOGRID_PROGRAM_HAS_SWITCHES` is empty until
the installers fetch version 0.1.7: until then the pages promise no switch, and the installers
name none.

Two keys, a *Developer ID Application* for the two programs and a *Developer ID Installer* for the
package, are made in the signing service and never leave it: not to GitHub, not to a Mac, not
to a build host. The release goes in two steps around it, and the files wait in the release of
the version:

| Step | Who | From | To |
|---|---|---|---|
| 1 | `installer-ci.yml`, on a Mac of GitHub | the source | `Mac.tar.gz`: both programs, unsigned |
| 2 | the signing service | `Mac.tar.gz` | `Mac-signed.tar.gz`: hardened runtime, time stamp, no entitlements |
| 3 | `mac-release.yml`, step `package`, on a Mac of GitHub | `Mac-signed.tar.gz` | `iogrid-unsigned.pkg` |
| 4 | the signing service | `iogrid-unsigned.pkg` | `iogrid-signed.pkg`: signed, with a time stamp |
| 5 | `mac-release.yml`, step `publish` | `iogrid-signed.pkg` | `iogrid.pkg`: accepted by Apple (notarization), with the ticket, for everybody |

Steps 3 and 5 have no key that signs. They check what came back (`installer/macos/signed.sh`): that the
signature is of our own account at Apple (the variable `APPLE_TEAM_ID` of the repository), that
the programs and the package are those that were sent, apart from the signature, that this Mac
would open it, and that it installs. The service writes `Distribution` and `PackageInfo` anew, so
that nothing hidden in them gets signed; these two are compared by what they say, all other files
byte by byte. Whatever fails there is not published. With the package goes
a small file with the commit and the sums of what is in it, and the signing service signs nothing
else: a person releases the sum of each package there, after its texts were compared with those of
the commit on GitHub.

What the owner of the Apple account does, once: on developer.apple.com under *Certificates*
he presses "+", chooses *Developer ID Application*, gives it the first request file and
downloads the certificate; then the same with *Developer ID Installer* and the second file. Both
downloads are public.

Apple's look at the package (notarization) is asked for by our release and not by the signing
service. It needs a key for App Store Connect. The repository has one already, for the app on the
iPhone, so nobody has to make or carry another before the first release. That key has wide rights in
our account at Apple, more than this needs, and is lent to one step of one job. A key with fewer
rights is better: the role *Developer* is enough here, and with such a key only the three secrets
that the step reads have to change.

The step has the key in a file for its own account alone, which is gone when the step ends. The job
runs only by hand and from `main`, cannot write into the repository, and has no action of somebody
else in it. What runs is the script on `main`. A tag can be put on any commit and moved, so the tag
of a release gives only the source that is built and compared, in a folder of its own, and it is
refused if it is not on `main`. That also means that a fault in a script needs no new tag and no
new signatures. We use no environment of GitHub: the secret belongs to the repository, other
workflows use it, and so a rule on an environment would keep nobody from it who can write here.

Apple's own `notarytool` and `stapler` do it, on a Mac of GitHub. The questions that macOS asks
before it opens a package can only be asked on a Mac, so the job is there anyway, and no program
of anybody else gets near the key. `rcodesign` would do it on Linux, but it would be one more
program to trust with the key, and the Mac would still be needed.

Before the package goes to Apple, it is compared with the order: its SHA-256 comes by another way,
from the log of the signing service; the seal of the service has to be of the key that has signed
the package; and the commit, the package sent, the programs and every text in it have to be those of
the release (`installer/macos/sealed.py`). Apple's ticket lies behind the package, so afterwards the
file has to begin with the signed package, byte by byte. Only `Accepted` goes on, and the job that
publishes gets the sum of that file and takes no other.

## What we rejected

- **A code in the file.** Each download would be another file, and Apple signs each one.
  A file is also passed on, and with it the account.
- **The website remembers the link, and the Mac asks whether somebody has pressed Connect** (a
  device code, RFC 8628). The page cannot know whose Mac has made the link. Name and number in
  it come from whoever has made it, and he can tell the customer the number on the phone. That
  weakness is named in section 5.4 there.
- **An address of our own for the program (`iogrid://`).** Any program can claim it, and
  browsers ask before they open one.
- **A download that brings everything.** Most of it is for one switch, and some owners want none.
- **Windows the same way now.** The package exists and the program is the same, but nothing
  there can be switched on or earns. It gets this page when that changes.

*Patterns:* the loopback redirect of native apps; a capability in the fragment of an address;
least privilege for each process; progressive disclosure of the switches. Pairing stays
idempotent: a lost answer is asked for again with the same key.

**Status:** Accepted
