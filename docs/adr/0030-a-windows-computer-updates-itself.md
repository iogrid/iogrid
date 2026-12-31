# ADR 0030 — A Windows computer gets new versions by itself, through a service of the system

Date: 2027-01-01

## Context

A Mac ([ADR 0012](./0012-a-mac-gets-new-versions-from-us.md)) and a computer with Linux
([ADR 0029](./0029-a-linux-computer-updates-itself.md)) take a new version by themselves. A computer
with Windows asked and showed the same, and then its owner had to run the install command.

On Windows the program lies in `%ProgramFiles%\iogrid`, where only administrators write. It runs as the
service `iogridd` in the account `LocalService`, which has few rights and shares them with other
services. So it cannot change its own program, and it should not be able to.

## Decision

**All of ADR 0012 and ADR 0029 holds for Windows too:** the three ways, who is waited for, our list and
our signature over it, the proof, the way back, the pauses, one piece of code for the way through. This
says only what is different.

### The job is a second service

`installer/install.ps1` sets up the service `iogrid-update`: the same program under a second name, in the
account `LocalSystem`, started with Windows. It stays there and does nothing most of the time.

- **It is not started for each update**, as on a Mac and on Linux. For that `LocalService` would need the right to
  start a service of the system, and every other service in this account would have it too.
- **Its settings are where only administrators write:** it works in the folder that its own program lies in,
  and only there. Nothing on its command line, and nothing in a file, says where that is.
- **It opens nothing in the state folder.** There `LocalService` writes, and could lay a link that leads the
  system somewhere else. The job asks `iogridd` itself for its wish.

**The wish and the proof come over one named pipe,**
`\\.\pipe\ProtectedPrefix\LocalService\iogridd-<number of the process>`. Under that beginning Windows lets only the
account `LocalService` make a pipe, so nobody else takes the name first. Microsoft describes this rule nowhere that we
found, so `installer/test/updates.ps1` looks whether it holds.

`iogridd` says there its version, whether it has reached our service, since when, and what it wants. The job asks the
service manager for the process of the service `iogridd`, and Windows for the process behind the pipe.
Only when both are the same it believes the answer. Of the wish it takes one line with a version, and that has to
be newer than the job and than the program that is installed: a .msi changes only that one. Whoever found a way to
answer there all the same could do what `LocalService` can, below, and no more.

**What it says** stands in `%ProgramFiles%\iogrid\update`: `update.json` for the page of the owner, and
`update.log`. Everybody on the computer can read both, and there is no secret in them. The folder `job` beside
them has the new version, the old one, and how far a change is.

**The change itself is `install.ps1` of the new version,** called with `-Update`. The job takes it out of the
program that our signature has named, and gives it to PowerShell as a text, because some computers forbid files
with scripts. It changes the program and the settings of the service `iogridd`, and nothing of the identity.

**The old version is saved as a copy.** A second name for the same file, as on Linux, would share the
rights of that file. A program that runs cannot be overwritten on Windows, but it can get another name: so
the job puts a new one in its place, also in its own.

**What the job starts ends with it.** So an installer that was left over cannot go on beside the way back.

**Nobody uses the computer** means what it means everywhere: no customer is at work there. A service of Windows
does not see the keyboard and the mouse of the person in front of it.

### Before the job gets there

What lies in that folder runs with all rights. So the installer gives the folder back to the system and
to administrators, and looks then whether anybody else can change it, the files in it, or the folder above it. If
so, there is no job, and the owner reads that new versions do not come by themselves.

A new program is checked and run in a new folder beside it. When others could change the folder of the program before, or
it was a link, the installer moves it away and makes a new one: whoever has something open in the old one keeps his
rights on it. The old program waits beside it too, and is deleted there only when it is back in its place or a new
one runs.

The state folder is different, because every account may make a folder in `%ProgramData%`, and `LocalService` writes in this
one. The installer sets its rights only in the moment it makes it, and never on one that is there. A link is
refused, one of another account is moved away and not used, and one with other rights becomes a new one with
the same identity.

`LocalService` may also give this folder another name at any moment and put a link in its place, while the installer
writes there as an administrator. So a file stays open in the folder as long as a person's installer works: Windows
gives such a folder no other name. The installer asks Windows where that file really lies, because the link may have
been there first. It writes only new files. In `installer/test/e2e.ps1` a program in that account tries the
exchange, once while files are copied and once while the installer goes back.

To fill the folder where only administrators write, and then to give it its rights and its name, was not chosen.
Windows hands the new rights down to the files one by one, and in that moment `LocalService` can already come in.

For a version that comes by itself only the installed program counts as `iogridd`. Everybody can give that name to a
program of his own, and could hold back each new version with it. The command that a person runs stops every program with
that name. It asks only those of this person, of the system and of `LocalService` which identity they have.

| Nothing comes by itself where | What the owner reads |
|---|---|
| others than administrators can still change the folder of the program | the install command |
| only the .msi was run, and not the command of the page that pairs the computer | the install command |
| the program was built without our key, or is older than this | the install command, once |
| Windows has no `curl.exe` (before Windows 10, 1803) | the install command |

### What somebody could do

What ADR 0029 says of our download server, our API, our releases and our signing service holds here too.

| Who has | can | cannot |
|---|---|---|
| an account on the computer without the rights of an administrator | read which version is there and what the job says | change a program, a list or a setting that the job uses; answer in the place of `iogridd` |
| the account `LocalService`, also through another service | ask for a genuine newer version at a bad moment, or keep one from proving itself, so the old one comes back | become the system, or name a file, an address, or an older version |

### What must stay the same between versions

The program that makes the change is the OLD one. Beside what ADR 0029 lists:

- the system in the list is called `windows-amd64`;
- `install.ps1` begins with `# Installs or updates the iogrid`, takes `-Update <folder>` and finds
  `iogridd.exe` in it. It ends with 0 when it is done, with 3 when the old program was stopped, and with
  another number when nothing was begun. Its lines begin with `[iogrid] `, and "does not come up" in them
  means that the new program is at fault;
- the names of both services, of the pipe, and in its answer `version`, `reached`, `up`, `away` and `wish`;
- `update.json`, and what an older job has left in its folder;
- `iogridd update-host --can`, and `--remove`, which the .msi calls.

A change that comes by itself puts back the program and the settings of `iogridd` that this version knows. A version
that needs other settings has to work with the ones of today until the install command was run.

## Consequences

- People with Windows run the install command once more, for the first version with this.
- `iogridd uninstall` and the .msi take the job away. A .msi from before this does not know it, so with such a one
  `iogridd uninstall` comes first.
- When the power goes off in the moment between two names, when the job takes its own new place, there is no job after it. `iogridd`
  goes on, and the owner reads the install command, which repairs it.
- A customer's VPN connection stops for the seconds of the restart, as everywhere.

## Known, and for later

The first gives a program more rights than it had. The others can hold a version back, or undo one.

- **A program that the person has started by hand** runs with the rights of an administrator when the command has gone
  back, because the installer starts it again. An update that comes by itself starts no such program.
- A newer .msi that is run in the middle of a change is undone: the job puts back the version from before the change.
- The job calls the new program for its installer with its own whole environment. All its other calls get a short one.
- An `iogridd` that takes a question and says nothing leaves a waiting thread in the job for each one.
- Somebody in the network who lets a new version through and then cuts `iogridd` off for ten minutes ends that one
  version on this computer. A later one is still taken. This is so on a Mac and on Linux too.
- The new job takes its place without a proof that it works as a job.
- In the seconds in which Windows starts the job again, the installer does not see that it is at work.
- Another account can take port 7777 in the moment `iogridd` starts again, or hold its program open so that it cannot be
  replaced. Then the old version goes on, and the new one counts as failed.

## Not chosen

- **An update in the account of the person:** the program does not run there, and a folder that the person can write is a
  folder that everything he starts can write.
- **A task of the Task Scheduler:** `LocalService` would need the right to start it, or it would look only now and then.
- **The Windows Installer (.msi) for the change:** it goes back when it fails itself, but not when the new program runs
  and does not reach our service.
- **Authenticode for whose a file is:** the certificate can be missing, and then nothing would come. Our own signature is
  there for the other systems already.
- **To ask whether the certificate of our download server was taken back:** `curl` on Windows stops when it gets no answer to that,
  and some networks do not let it ask. Our signature says what is taken, whoever has sent it.
