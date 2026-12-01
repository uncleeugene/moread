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

## Smaller items

- **Phone layout.** Narrow screens get the rows layout and a sliding area
  list, but it has not been worked over: header, toolbar and the editor
  need a proper pass.
- **Nodelist lookup on real data.** Address suggestions while writing
  netmail are built but only tested with made-up entries: no nodelist was
  indexed on the test node.
- **Not yet tried against real links:** momail's toss after a real BinkP
  session (`after_session`), and the Call buttons in moread's Mailer
  dialog. Both are covered by tests with stand-ins only.
- **Live transfer progress.** momail's `/api/stream` sends session start
  and end only; moread's Mailer dialog polls `/api/mailer` every 2 seconds
  for the file being moved. A progress event from momail would replace the
  polling.
- **Test `node.example.yaml` in momail and moread too.** Only motoss's tests
  load it. moread could load it from the motoss module it depends on, once
  it depends on a motoss release that has the file (it still requires
  motoss v0.3.1); momail does not depend on motoss.
- **momail: regenerate the OpenAPI client** (`openapi/`): `openapi.yaml`
  has the `toss` action, `/api/stream` and the tosser's status, the
  generated client does not.
- **momail: create the log file's folder.** momail opens its log file
  without creating the folder, so a fresh data folder needs `logs` made
  by hand (motoss/docker/README.md says so). motoss and moread create
  theirs.
- **momail releases are built by hand** while GitHub Actions is locked by a
  billing issue on the account; the release workflow fails on every tag
  until it is sorted out in GitHub's settings.

## On the test node

- Replace supervisord with two containers: motoss/docker/ has the compose
  file (momail with motoss, and moread) and a node.yaml with the
  containers' paths.
- Switch `~/fido` to one `node.yaml`:
  `motoss node-config --mailer ~/fido/momail/config.yaml --tosser
  ~/fido/motoss/motoss.yaml -o ~/.config/ftn/node.yaml`, then add
  `tosser: {after_session: true}` to the mailer section.
- The station's name and location are spelled differently in momail
  ("Momail test station", "Almaty, Kazakhstan") and motoss ("MoMail test
  station", "Almaty,Kazakhstan"): align them.
- momail and motoss both use `~/fido/inbound/temp` as `temp_inbound`, for
  different things (files being received; bundles being unpacked): give
  them separate folders.

## Done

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
  (motoss `docs/node-config-spec.md`, `node.example.yaml`): `node`,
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
