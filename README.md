# moread

moread is a web reader and editor for FidoNet (FTN) mail. It works on the
SQLite message base of the [motoss](https://github.com/uncleeugene/motoss)
tosser, the same base gossiped reads, so you can read and write your mail in
a browser instead of a terminal.

It is early work: it reads, replies, writes netmail and echomail, and hands
what you write to motoss to send.

## What it does

- Lists your areas with unread counts: netmail first, then local and echo
  areas by group.
- Shows a message the way its author wrote it: the body in a monospace font
  (ASCII art stays aligned), quotes coloured by level, the tearline and
  origin, and on request the kludges, SEEN-BY and PATH. Text is decoded from
  the message's CHRS, the area's default charset or your configured one, and
  CP866's "Н" (0x8D) is never dropped. `IBMPC` is read as your configured
  DOS codepage (CP866), not CP437. A message that says the wrong charset can
  be shown in another one, chosen next to the toolbar; replying quotes it as
  shown, and the next message is back on Auto.
- Threads: from a message to the one it answers, and to its replies. The
  thread view (T) puts every reply under the message it answers, drawn
  with box-drawing lines; threads are ordered by their newest message and
  can be collapsed (X).
- Writes messages as GoldED does: a template (gossiped's `.tpl` works),
  quotes with initials (` EE> `, ` AB>> `), MSGID and REPLY, CHRS, TZUTC,
  tearline and origin, in the area's charset or one chosen beside Save
  (text that does not fit goes as UTF-8). Netmail gets INTL, FMPT and TOPT, and the Pvt, Crash,
  Hold and Kill/Sent flags. With motoss's nodelist index it suggests
  addresses as you type a sysop's name.
- Keeps read marks and last-read positions in the base, per reader, as the
  spec says. With the same name as gossiped's username the two editors
  share them. Reading netmail addressed to you sets its Received bit.
- Searches all areas at once: type in the filter box and press Enter.
  Words match by their beginning and all must match; `"a phrase"`,
  `from:`, `to:` and `subj:` narrow it down. Found words are marked in the
  message. With motoss's `search_index` on, moread searches motoss's index
  in the message base; otherwise it keeps a full-text index of its own,
  next to the message base, built on first start. It switches by itself
  when motoss's index comes or goes.
- Reply in another area (Shift+R, GoldED's move-reply): pick the area,
  and the reply says where the original was posted.
- Deletes any message, yours or anyone's (Del, or ⌫ on a Mac), and many
  at once: Ctrl/⌘+click and Shift+click select messages, Shift+←/→
  extends, `*` selects everything the filter shows, and the bar above
  the list marks them read or unread, adds every message from the same
  sender, or deletes them. A flood of a thousand messages goes with a
  filter, `*` and Del.
- Keyboard first: ←/→ between messages, Space to read on, `[`/`]` to the
  previous/next area, Shift+`[`/`]` to the previous/next area with unread
  mail, R to reply, N to reply by netmail, E for a new message, ? for all
  keys. When areas with unread mail are scrolled out of the area list, a
  bar at its edge says how many (click it to go there); the page's title
  shows the unread total.
- Two layouts: rows (the list above the message) and columns (areas, list
  and message side by side); by default columns on a wide window. L switches.
- Light, dark and GoldED themes; the GoldED one follows gossiped's colours
  (silver on black, yellow quotes, a navy status bar).

## How mail goes out

moread never writes packets. It stores what you write in the message base
with `state = 'local'` (message base spec, Section 8.2), and the next
`motoss scan` exports it.

**New mail** needs no setup: moread watches the message base it shares
with motoss. When motoss stores mail, moread notices within a couple of
seconds, makes it searchable and tells every open page, which refreshes
and says how many messages came.

**Working with momail.** With `mailer` set in `moread.yaml` (momail's
API address and token), moread works with the node's mailer directly:
**⇅ Toss**, logging out and (if you like) saving ask momail to run the
tosser; the status bar shows what the mailer does ("Tossing…", "Calling
2:5083/444…", "Toss 15:28: 5 new, 1 sent"), with a message when a toss or
a call you started ends; and the **Mailer** dialog (Shift+M) shows the
tosser's last run, sessions in progress, mail waiting to go out and your
links, with a **Call** button each. If momail has named jobs (its `jobs`
section), the dialog lists them too, with each one's last run and a **Run**
button. This needs a momail that runs the tosser as a job (its `tosser`
section) and has `/api/stream`.

**The Toss button** can do more than toss: `toss_button` in the
configuration gives it a label and steps, run in order (`toss`,
`run JOB`, `call ADDRESS`, `poll ADDRESS [FLAVOR]`, `scan`; all but `toss`
need momail's API), for example `do: [toss, "poll 2:5083/444"]` to fetch
mail from your uplink as well. The Mailer dialog can change it too; that
is kept in the data folder (`moread-settings.json`) and wins until you
reset it there. Logging out and saving always just toss.

**Asking for a toss without momail's API.** moread creates a semaphore file, the **poke flag**
(`flags.poke` in `moread.yaml`), when you log out, when you press
**⇅ Toss** (Shift+S), and, if you like, after every message you save.
Whatever runs motoss removes it and runs `motoss scan`:

- momail can watch it itself, with a `semaphores` entry in its
  configuration (momail 0.4.0-alpha or newer), and runs motoss at once:

  ```yaml
  semaphores:
    - path: "/home/ftn/.run/flags/moread.poke"
      command: "motoss -c /home/ftn/motoss.yaml toss scan"
  ```

- or run `contrib/toss-on-poke.sh` every minute from any scheduler.

A **new-mail flag** (`flags.new_mail`) is still watched if you set one, for
setups where moread cannot see the base change (it then also refreshes the
pages), but it is not needed.

Without flags, schedule `motoss toss scan` yourself; or, when motoss runs
in the same container as moread, set `scan_command` and moread starts it
after each message.

## One configuration for the node

A node that runs moread with momail and motoss can keep one file for all
three, `node.yaml` ([the spec](https://github.com/uncleeugene/motoss/blob/main/docs/node-config-spec.md);
`motoss node-config` writes it from the files you have;
[monode](https://github.com/uncleeugene/monode) has examples for a node and
a point, `node.reference.yaml`, which explains every setting and how the
programs work together, and a Docker setup for all three). moread then needs
almost nothing of its own: it takes the message base, the nodelist index,
your name, the main address and the poke flag from the shared sections,
and momail's API address and token from the mailer section. Its own
settings go in the `reader` section; there `mailer.url` alone (in Docker,
the mailer's service name) overrides the address and keeps the token.

Without `-c`, moread looks for `$MOREAD_CONFIG`, `$FTN_CONFIG`,
`./moread.yaml`, `~/.config/ftn/node.yaml` and `/etc/ftn/node.yaml`, in that
order, and logs which it uses.

## Running it

```sh
go build .
cp moread.example.yaml moread.yaml && $EDITOR moread.yaml   # message_base, name
./moread -c moread.yaml
```

On first start moread prints a **setup code** in its log. Open
http://127.0.0.1:8090, enter the code and choose your password. moread keeps
it (as a bcrypt hash) in `moread-auth.json` in its data folder, by default
the message base's folder; the page can change it later (the key button in the top bar).

Instead of the setup code you can set `MOREAD_PASSWORD` for the first
start, or put a `password_hash` in `moread.yaml` (`moread passwd` makes
one); a hash in the configuration always wins.

In Docker, see `Dockerfile` and `docker-compose.yaml`: moread mounts the
same data volume as motoss. The base must be on a local volume, and both
programs must run as the same user. After `docker compose up -d`, the
setup code is in `docker compose logs moread`.

## Security

moread asks for a password (bcrypt) and keeps you logged in with a signed,
HttpOnly, SameSite=Strict cookie. Requests that change something must carry
an `X-Moread` header, which other sites cannot send. After 10 failed logins
in 15 minutes, logins from that address are refused for a while. The page
has a strict Content-Security-Policy, and message text is only ever put on
the page as text.

On first start, only someone with the setup code from moread's log can
choose the password, so an open port cannot be claimed by whoever finds it
first. The code changes on every start until a password is set, and wrong
codes count towards the same lock-out as wrong passwords.

moread speaks plain HTTP. To reach it from anywhere but the machine itself,
put a reverse proxy with HTTPS in front of it and set `secure_cookie: true`.

## License

MIT, see [LICENSE](LICENSE).
