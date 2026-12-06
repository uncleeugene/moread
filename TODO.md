# TODO

Planned work that is not started, then smaller open ends, then what is
done (kept for its decisions).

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

## Someday: momail with modems (EMSI, ZModem, Hydra)

Old-style sessions, for fun: first with telnet nodes over TCP, then a real
modem.

1. **A session that is not BinkP.** Today a session is BinkP over TCP.
   Separate the two: the outbound queue, flavors, polls, triggers, jobs,
   history and dashboard stay as they are; a session type speaks a
   protocol over a transport (TCP or serial).
2. **EMSI handshake** (FSC-0056): addresses, password, capabilities.
   Mostly text, the easy part. FTS-0001/YooHoo only if someone asks.
3. **ZModem / ZedZap** (CRC-32, escaping, resume from an offset): the
   minimum everyone speaks, and most of the work.
4. **Over TCP first:** nodes with `ITN` (telnet) or `IFC` (raw ifcico,
   port 60179) in the nodelist take EMSI and ZModem over TCP. Real
   old-style sessions with no hardware.
5. **Serial and a Hayes modem:** open the port, `ATZ`, `ATDT...`, wait for
   `CONNECT 33600`, hang up when DCD drops; answer calls with `ATA`.
   Small code, many modem quirks.
6. **Hydra** (both directions at once): what serious nodes used. A second,
   larger protocol.
7. **The scheduler and the nodelist:**
   - phone numbers and modem flags (`V34`, `V32B`, `ZYX`);
   - online hours (`CM`, `Txy`) and Zone Mail Hour;
   - dialing rules (nodelist numbers to what is dialed here);
   - choosing per node: BinkP with `IBN`, else EMSI over TCP with `ITN`,
     else dial when it has a phone number and a modem is configured.

Testing with no phone line: `tcpser` emulates a Hayes modem over TCP;
peers can be mbcico, ifcico, or BinkleyTerm in DOSBox (which emulates a
modem too). With hardware: an analog phone adapter on a VoIP line and two
USB modems; 9600-14400 bps is realistic over VoIP.

Estimate: EMSI and ZModem over TCP, a few sessions; serial and Hayes, one
or two more; Hydra, a few; the scheduler and nodelist side, one or two.

## Smaller items

- **Phone layout.** Narrow screens get the rows layout and a sliding area
  list, but it has not been worked over: header, toolbar and the editor
  need a proper pass.
- **Nodelist lookup on real data.** Address suggestions while writing
  netmail are built but only tested with made-up entries: no nodelist was
  indexed on the test node.
- **Not yet tried against real links:** the Call buttons in moread's Mailer
  dialog, and Toss button steps other than `toss` (`call`, `poll`, `run`,
  `scan`): tests with stand-ins only. momail's toss after a real BinkP
  session (`after_session`) has worked: a test session with 2:5083/85 on
  2026-12-01 tossed 11 packets.
- **Live transfer progress.** momail's `/api/stream` sends session start
  and end only; moread's Mailer dialog polls `/api/mailer` every 2 seconds
  for the file being moved. A progress event from momail would replace the
  polling.
- **momail: the OpenAPI description and client** (`openapi.yaml`,
  `openapi/`): the client lacks the `toss` and `run` actions,
  `/api/stream`, the tosser's and the jobs' status, and TLS (the
  sessions' and links' `tls`, `forget_tls`; these are in `openapi.yaml`
  since #21). Update the rest of the description, then regenerate
  (`openapi-generator` is not installed on the Mac).
- **momail: how long the session history is kept.** `sessions.jsonl`
  keeps 90 days (`HistoryKeepDays`), fixed. The old `session.log` kept
  everything until it rotated, so a look further back than 90 days in
  `analyze_logs.py` is no longer possible. A setting, if that is wanted.
- **Try on the node** (rebuilt from monode: momail 0.8.2-alpha, motoss
  0.4.1, moread 0.6.2). Nothing here was tried outside tests:
  - **The base upgrade:** the first container to open it adds the two
    indexes of format 1.1 (a second or two on 840 MB). Then delete a few
    hundred messages in moread: should take well under a second. If one
    transaction per message is still slow, add a batch delete to motoss.
  - **Tor and I2P:** a call to a `.onion` link, being called at your own
    `.onion` (`data/tor` must be `chmod 700`), the same for I2P. The
    README's I2P address command assumes i2pd's console page
    `?page=i2p_tunnels` (unconfirmed).
  - **TLS:** `tls_port: 24553`, then a call from another TLS mailer
    (BinkIT, Mystic, NetBBS) and to one (`tls: pinned`). A plain session
    with a live binkd, to see it ignore `BINKPS:24553` (its source says
    it does).
  - **`analyze_logs.py`:** whatever runs it (the "Mailer statistics"
    posts?) must be given `sessions.jsonl`; `session.log` gets no new
    sessions since 0.6.2-alpha (and is gone from
    `~/fido/momail/config.yaml`, kept as `config.yaml.bak`). The old
    `session.log` can then be deleted.
- **momail: refuse plain sessions from links that call over TLS.** Today
  a link that calls in over TLS can still call (or be impersonated) plain
  at 24554, and momail hands it its mail unencrypted: TLS on calls out is
  never downgraded, on calls in it is. To do:
  - Remember, per link, that it called in over TLS in a password-checked
    session (`momail-tls.json`, next to the learned port and pin).
  - From then on refuse a plain incoming session from that address, once
    it gives its address (M_ADR), before any files: "call over TLS on
    port N" in M_ERR and the log. A per-link setting too, for links
    configured to call over TLS (`tls_incoming: required`), and `off`
    to never refuse.
  - No lock-out: momail's first M_NUL already announces `BINKPS:<port>`
    before the refusal, so a momail that forgot our TLS learns it again
    and calls over TLS next time. binkd and other mailers never call in
    over TLS, so they are never refused unless configured.
  - Dashboard: show "calls in over TLS" in the TLS column; Forget TLS
    forgets it too.
  - Tests with two momails: TLS call in, then a plain one refused, then
    the caller recovering by itself.
- **motoss: the first search index build is silent and blocks a toss.**
  With `search_index: true` (on in monode's examples), the
  first run on an unindexed base indexes every message in one go, inside
  the toss and holding the base lock, and logs nothing: on an 840 MB base
  it sat for minutes after "configuration: ..." (2026-12-02). momail's
  tosser job waits meanwhile. Decided: keep building it automatically
  (the setting is the opt-in), but
  - give each run a time budget (about 30 s), then carry on with the toss;
    the next run continues (the build already picks unindexed messages, so
    it resumes for free);
  - log progress: "search index: 120,000 of 412,000 messages indexed;
    continuing next run", then "search index: complete (412,000
    messages)";
  - `motoss reindex` runs to the end, with progress lines.
  Until it is complete moread keeps using its own index, as now.
- **motoss: purging mail and purging files as two steps.** `purge` does
  both: `PurgeFiles` (old files of file areas, by their `purge_days`) and
  then the messages (areas' `purge_days`, `max_messages`). They should run
  separately, e.g. `motoss purge` for messages and `motoss purge-files`
  (names to settle) for files, each with its own report line and its own
  `--json` step. Decide whether `purge` alone keeps doing both for
  existing schedules, or warns once and does messages only. Update the
  docs that mention it (monode's `node.reference.yaml` and examples, which
  schedule `motoss purge` nightly, and motoss's README).
- **Selection in thread view.** `*` selects collapsed threads' messages
  too (they match the filter); Shift ranges cover only what is shown.
  Consider whether that is what one expects.
- **Releases are built by hand** (the zips of all three) while GitHub
  Actions is locked by a billing issue on the account; the release
  workflow fails on every tag until it is sorted out in GitHub's settings.
- **Live tests that reach the network** post only to 85.talks and send
  netmail only to 2:5083/85; point 2:5083/85.100 is for testing. Scratch
  configs otherwise get made-up hosts and passwords.

## Done

### momail: `tls_announce_port` (momail 0.8.2-alpha; monode builds it)

- The TLS port momail announces, for one reached at another number (a
  port mapping, a router forwarding 443); `-1` announces nothing (momail
  still answers TLS, other momails call it plain unless told). Default
  0: `tls_port`. The start-up log says what is announced. momail #22.
- monode: in `node.reference.yaml` and its README (with Forget TLS), and
  loaded by its test.

### momail: TLS on the dashboard's Links tab (momail 0.8.1-alpha; monode builds it)

- A TLS column: Learned / Pinned / Verified with the port and the
  pinned certificate (full fingerprint and dates on hover), or plain,
  off; an unreadable `momail-tls.json` shows why.
- **Forget TLS** (confirmed) forgets the announced port and the pin: an
  auto link is called plain until it announces again, and the next TLS
  call pins its new certificate. API: `tls` in `/api/links`, the
  `forget_tls` control action. An unreadable state file is never
  overwritten.
- The state file is re-read when its size changes too, and no longer
  writes zero dates. momail #21, released as 0.8.1-alpha.

### momail: BinkP over TLS (momail 0.8.0-alpha; monode builds it)

- binkps: `tls_port` (24553) answers TLS from the first byte, as BinkIT,
  Mystic and NetBBS do (research 2026-12-06: no standard, no agreed
  nodelist flag or SRV record; STARTTLS-style upgrades argued against);
  `tls_cert`/`tls_key` or a self-signed pair momail makes next to
  log_file.
- Per link `tls`: auto (default), pinned, verified, off; `tls_port` per
  link, `host` stays the plain address.
- momail's announcement: `BINKPS:<port>` in every session's OPT line.
  binkd's OPT parser skips words it does not know, silently (read in its
  protocol.c). A password-checked session teaches the port; the link is
  then called over TLS only, pinned on the first TLS call, never plain
  again (`tls: off` undoes it). Ports and pins in `momail-tls.json`,
  re-read when edited (remove a pin to accept a new certificate).
- TLS shown in the session summary, history and dashboard.
- Tested between two momails over real sockets, race detector clean.
  Open ends: see "Try on the node" and "momail: refuse plain sessions
  from links that call over TLS".

### Releases: motoss 0.4.1, momail 0.7.0-alpha, moread 0.6.2

- motoss 0.4.1: message base format 1.1, indexes on `reply_to_id` and
  `copy_of_id` (deleting was a full table scan per message). Opening a
  1.0 base upgrades it. moread 0.6.2 uses it (it was still on motoss
  0.3.1).
- momail 0.7.0-alpha: Tor and I2P (below).
- monode builds all three; its tests load the proxy settings with momail
  0.7.0-alpha.

### momail over Tor and I2P (momail 0.7.0-alpha)

- Calls to `.onion` / `.i2p` hosts go through `tor_proxy` / `i2p_proxy`
  (SOCKS5, the proxy resolves the name); a link's `proxy` (tor, i2p, none,
  host:port) overrides; `proxy_dial_timeout` (120 s). Checked at load.
  `golang.org/x/net` pinned at v0.47.0 to keep Go 1.25.6.
- monode: `tor` and `i2pd` containers as compose profiles sharing
  momail's network (SOCKS on 127.0.0.1; hidden service / server tunnel
  forwarding 24554 to momail); README section.
- Not tried with real Tor or I2P yet: see "Try on the node".

### Deleting, selecting, area keys, the Toss button (moread 0.6.0)

- Any message can be deleted (Del or ⌫), received ones too: the spec's
  delete (§8.4) is a plain DELETE, and duplicate detection does not use
  the messages table. moread's own search index forgets them; motoss's
  contentless index keeps stale rows until motoss cleans it, which is
  harmless (readers join with messages, §5.6).
- Selecting several: Ctrl/⌘+click, Shift+click, Shift+←/→, `*` (all the
  filter shows), "Same sender"; Read, Unread, Delete on the selection.
  `POST /api/messages/delete` and `/api/messages/flags` take ids; the page
  sends them 2000 at a time. 1200 deleted in about half a second.
- `[`/`]` previous/next area, Shift (`{`/`}`) the ones with unread, by key
  position, so any keyboard layout works. Hints at the area list's edges
  for unread areas out of sight; the unread total in the title.
- `toss_button: {label, do}` in the configuration, or set in the Mailer
  dialog (kept in `moread-settings.json` in data_dir, wins until reset).
  Steps map to momail's API: toss, run, call_now, queue_poll, force_scan.
- Released as moread 0.6.0. 0.6.1 fixed the selection bar in a narrow
  list (columns layout), which ran under the message pane and hid Delete.
- moread's `Dockerfile` had `VERSION=0.4.0` built in, so images from
  0.5.0 and 0.6.0 called themselves 0.4.0. It now reports main.go's
  version unless `VERSION` is given; monode passes `VERSION` with the tag
  (it builds 0.6.1), and its momail image has bash.

### monode: the Docker setup in its own project

github.com/uncleeugene/monode: the compose file and `momail.Dockerfile`
(moved from motoss's `docker/`), `node.reference.yaml` (moved from
motoss), and new `examples/node.yaml` (uplink, downlink, point) and
`examples/point.yaml` (one boss, polled hourly with `action: "poll ..."`,
routes through it, `autocreate`), with made-up addresses and passwords.
`config/` holds the real `node.yaml` and is ignored by git. Its tests load
the examples and the reference with motoss and check the reference names
every motoss setting. motoss, momail and moread link there.

### momail's logs (0.6.2-alpha)

- momail creates its log folders, so a fresh data folder needs no
  `mkdir logs`.
- `session_log` is no longer written. Sessions go to the main log (a
  `SESSION` line) and to `session_history` (`sessions.jsonl`, 90 days,
  with failure reasons). `analyze_logs.py` reads that file and still
  accepts an old `session.log`. An old `session_log` setting only fills a
  new history once, and momail warns that the key is no longer used.

### Jobs: the API and the semaphores meet

Released in momail 0.6.0-alpha (the dashboard's panel in 0.6.1-alpha) and
moread 0.5.0; documented in `node.reference.yaml` (now in monode).

- **Named jobs** (momail `jobs:`): commands momail runs the way it runs the
  tosser (one at a time, requests during a run fold into one more,
  `after_session`), each run with its exit code and last lines of output
  in `/api/status` and on `/api/stream` (`job_started`, `job_finished`).
  The tosser is the job `toss`; `tosser:` is the short way to write it.
- **Started from anywhere:** the API (`run` with `job`), moread's Mailer
  dialog (Run buttons, a toast when it ends), and semaphores, tasks and
  triggers (`run: NAME`; `toss: true` = `run: toss`).
- **momail's dashboard** has a Jobs panel too (momail#15): state, last
  run, output, Run buttons. Its warning banners can now be closed until
  the page is reloaded (nothing is stored).
- **Actions** the other way round: a semaphore, task or trigger can do what
  the API does with `action:` (`call`, `poll ADDRESS [flavor]`, `scan`,
  `mute`, `unmute`, `reload`).

Decisions:

- Each semaphore, task or trigger does exactly one of `command`, `run` or
  `action`; momail refuses a config with none or several.
- Jobs have names rather than being addressed by command, so the API never
  runs arbitrary commands: only what `jobs:` lists.

### Node suite: momail + motoss + moread

Released in motoss 0.4.0, momail 0.5.0-alpha and moread 0.4.0.

- **Talking to each other.** motoss `--json` reports each run; momail runs
  the tosser as one job (after sessions that brought files, semaphores,
  tasks, the API action `toss`; requests during a run fold into one more)
  and announces sessions and tosses on `GET /api/stream`; moread, with
  `mailer: {url, token}`, asks momail to toss and shows what it does
  (status bar, Mailer dialog). New mail needs nothing: moread watches the
  shared SQLite base (`PRAGMA data_version`).
- **One configuration, found without `-c`.** `node.yaml`
  (motoss `docs/node-config-spec.md`; examples in monode): `node`,
  `paths` and `links` shared, a section per program; looked up through
  `$<PROGRAM>_CONFIG`, `$FTN_CONFIG`, the program's own file,
  `~/.config/ftn/node.yaml`, `/etc/ftn/node.yaml`. `motoss node-config`
  writes it from a node's files so that every program reads exactly what
  it read before.

Decisions:

- motoss stays a separate program, not part of momail: it works just as
  well on its own and stays usable with other mailers. momail runs it and
  reads its report.
- HTTP with a token between the programs. Not used: message brokers (one
  more service on a hobby node), gRPC (heavy, not for browsers), Unix
  sockets (awkward across containers), requests through the SQLite base
  (momail would depend on the base format).
- `paths.outbound` is the root (momail's meaning; motoss uses its
  `outbound` folder). `temp_inbound` is never shared: the programs mean
  different things by it. The link `password` is shared, with
  `mailer.password` / `tosser.password` to set them apart.
- Semaphores stay, for nodes that run only the mailer or only the reader.

### Earlier

- Reply in another area (Shift+R); search with motoss's index when the base
  has one (moread 0.4.0).
