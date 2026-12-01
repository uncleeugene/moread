# TODO

Planned work that is not started. Newest decisions first in each section.

## Node suite: momail + motoss + moread

When a node runs all three, they should work as one suite. Semaphores stay
for people who use only the mailer or only the reader. This spans all
three repositories; the plan lives here.

### Talking to each other

What passes between them, and where it stands:

| From → to | What | Today |
|---|---|---|
| motoss → moread | new mail | Solved: moread watches the shared SQLite base. |
| motoss → momail | new packets to send | Solved: momail watches the outbound. |
| momail → motoss | packets arrived, toss now | Triggers run a shell command after a session. |
| moread → motoss | scan what I wrote | Semaphore. |
| all → you | what happened, did it work | Missing: tossing is fire-and-forget. |

The gap is feedback and control, not speed. momail is the hub: the one
daemon that always runs, with a token-protected HTTP API, a live status
stream (WebSocket) and actions (`call_now`, `queue_poll`, `run_task`).

1. **motoss: a machine-readable run report** (`--json`): what each step
   did, per area and per link, and errors. The statistics file already
   writes one JSON line per step; reuse that format.
2. **momail: running the tosser as a first-class job** (still a separate program).
   - A `tosser` section with the motoss command.
   - One queue for every reason to run it: after a session, a semaphore,
     cron, an API call. Requests during a run fold into one more run.
   - API action `toss`.
   - Events on the existing stream: session started/ended, files
     received, toss started/finished (with the report), call
     started/finished.
3. **moread: optional `mailer: {url, token}`.**
   - Toss goes through momail's API, with live progress in the status
     bar: "Tossing… 12 messages in 3 areas → Calling 2:5083/444… → Sent".
   - A Poll uplink button; a mailer status line (last session, files
     waiting); errors shown on the page.
   - Without it, flags as now.

Decided: motoss stays a separate program, not part of momail. It works
just as well on its own, and stays usable with other mailers. momail
runs it and reads its report (steps 1 and 2).

Not used: message brokers (NATS, MQTT, Redis: one more service to run on
a hobby node), gRPC (heavy, not for browsers), Unix sockets (awkward
across containers), requests through the SQLite base (momail would depend
on the base format). HTTP with a token on the containers' internal network
covers it.

Each step is useful on its own, in the order 1 → 2 → 3.

### One configuration file, found without `-c`

Today each program has its own file, found only by `-c` or in the current
directory (momail `config.yaml`, motoss `motoss.yaml`, moread
`moread.yaml` or `MOREAD_CONFIG`). The files repeat each other: addresses,
sysop, inbound and outbound paths, nodelist folder, links and passwords.

**Lookup**, the same in all three, first found wins:

1. `-c FILE`;
2. the program's variable (`MOMAIL_CONFIG`, `MOTOSS_CONFIG`,
   `MOREAD_CONFIG`), then `FTN_CONFIG` for the common file;
3. the program's own file in the current directory (as today);
4. the common file in `$XDG_CONFIG_HOME/ftn/` (`~/.config/ftn/`), then
   `/etc/ftn/`; on Windows `%APPDATA%\ftn\`.

A program's own file keeps working; the common file is for nodes that run
the suite.

**A common file** (`node.yaml`, say) with shared sections and one per
program:

```yaml
node:            # everyone: name, sysop, location, addresses
paths:           # everyone: inbound, insecure_inbound, temp_inbound,
                 #   outbound, message_base, nodelist_dir, flags, logs
links:           # address, name, password; per-program extras nested
  - address: 2:5083/444
    password: ...
    mailer: { ... }
    tosser: { areafix_password: ..., groups: [...] }
mailer: { ... }  # momail only
tosser: { ... }  # motoss only: areas, routes, areafix...
reader: { ... }  # moread only
```

Each program reads the shared sections and its own, and ignores the
others. momail refuses unknown keys today, so it must check only its own
sections strictly.

**Integration for free:** with the mailer's API in the same file, moread
finds momail's address and token itself, so step 3 above needs no setting.

**Things to get right:**
- motoss rewrites its configuration (areafix subscriptions, areas created
  from incoming mail), keeping comments. In a shared file it must edit only
  `tosser` and the per-link `tosser` parts.
- momail reloads when its config file changes (`-w`). A motoss rewrite
  must not restart the mailer: reload only when momail's own parts change.
- One file holds every password: keep it `chmod 600`. In Docker, motoss
  needs it writable; momail and moread can mount it read-only.
- Converting: a command that merges the three existing files into one
  (motoss already converts hpt configs, so it is the natural owner).

## MSG and Squish message bases (for hpt nodes)

Let moread read and write the bases hpt uses, so it works on nodes that
have not moved to motoss. Not needed for motoss nodes: `motoss
import-squish` moves Squish areas into the SQLite base in one step.

Estimate: three to five sessions. The risk is in writing Squish.

Order:

1. **A common interface inside moread.** `store`, `web`, `search` and the
   new-mail watcher talk to SQLite directly. Put them behind one interface
   (areas, list, get, add, change unsent, delete, last-read, flags,
   changes since), with today's code as its SQLite version. No visible
   change; also makes moread easier to test.
2. **Squish**: what most hpt echomail uses.
3. **MSG**: mostly netmail.
4. JAM, if anyone asks.

What to reuse:

- Reading Squish: motoss's `squish` package (used by `import-squish`):
  stable UMSGIDs and reply links.
- The area list: motoss's `hptimport` parses the husky config (areas,
  paths, includes). Areas live there, not in the bases.
- Writing MSG and Squish, and their lastread files: gossiped's
  `pkg/msgapi/msg.go` and `squish.go`. Copy and adapt, do not import:
  they depend on gossiped's terminal-UI config, and gossiped needs Go 1.26.

Parts:

| Part | Size | Notes |
|---|---|---|
| Common interface | Medium | See above. |
| MSG read, write, lastread | Small | Simple format. Areas get renumbered (hpt, packers): moread's ids must survive that. |
| Squish read, write, lastread | Medium–large | Keep the `.sqd` frame chain, free list and `.sqi` index consistent while hpt may toss into the same files: lock exactly as hpt/smapi does. Test against real hpt-written bases. |
| Hand-over to hpt | Small | Append the area tag to `echotoss.log` and poke; the scheduler runs `hpt scan -f echotoss.log`. |
| New mail | Small | Watch file sizes and times (no `data_version` here). |
| Search and threads | Medium | Ids from area + UMSGID (or msg number); re-index an area when its files change. Threads from stored reply links, else MSGID/REPLY. |
| Read marks | Small | These formats keep only a last-read pointer per area. Per-message read and marked flags go to a small file of moread's own. |

Known limits compared with the SQLite base: no per-message read state that
other programs see, no atomic writes (a crash mid-write can damage a
Squish area, as with any Squish editor), slower on very large areas.

## Planned

- **Reply in another area** (GoldED's move-reply). Forward lets you
  choose the area; a reply always goes to the original's area (or to
  netmail).
- **motoss's shared search index.** When motoss maintains the spec's
  `messages_fts` (`meta.fts = 1`), use it instead of moread's own index.
  Needs motoss to build it first.

## Smaller items

- **Phone layout.** Narrow screens get the rows layout and a sliding area
  list, but it has not been worked over: header, toolbar and the editor
  need a proper pass.
- **Nodelist lookup on real data.** Address suggestions while writing
  netmail are built but only tested with made-up entries: no nodelist was
  indexed on the test node.
