# TODO: moread

Planned work, then smaller open ends, then what is done (kept for its
decisions). Other programs of the suite keep their own TODO; trying
things on the live node: monode's TODO.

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
- **Not yet tried against real links:** the Call buttons in moread's Mailer
  dialog, and Toss button steps other than `toss` (`call`, `poll`, `run`,
  `scan`): tests with stand-ins only. momail's toss after a real BinkP
  session (`after_session`) has worked: a test session with 2:5083/85 on
  2026-12-01 tossed 11 packets.
- **Selection in thread view.** `*` selects collapsed threads' messages
  too (they match the filter); Shift ranges cover only what is shown.
  Consider whether that is what one expects.
- **Live transfer progress.** The Mailer dialog polls `/api/mailer` every
  2 seconds for the file being moved; switch to a progress event on
  momail's `/api/stream` once momail has one (momail's TODO).
- **TestDeleteMany fails under `-race`:** deleting 1001 messages takes
  longer than the test server's 2-second write timeout with the race
  detector on (EOF on the delete request). Passes without `-race`.
- **Releases are built by hand** (the zips) while GitHub Actions is locked
  by a billing issue on the account; the release workflow fails on every
  tag until it is sorted out in GitHub's settings.

## Done

### CHRS IBMPC and charset pickers (moread 0.7.0, monode builds it)

Messages marked `IBMPC 2` were read as CP437 and showed as box-drawing
garbage. ftnkit now reads IBMPC as the configured DOS codepage (CP866
by default), and moread writes to an IBMPC area in it too.

A charset picker in the message toolbar shows one message in another
charset (Auto by default, not remembered; a reply quotes it as shown),
and one in the editor writes in a charset other than the area's (kept
when an unsent message is edited).

### The `bbs` section (node configuration 1.1, moread 0.6.4)

moread accepts avocado's `bbs` section in `node.yaml` and leaves it alone
(motoss's spec, 3.4). Released with momail
0.8.3-alpha, motoss 0.4.2 and moread 0.6.4; monode builds them.

### The shared packages move to ftnkit

`charset`, `compose` and `mailer` now live in
[ftnkit](https://github.com/uncleeugene/ftnkit), so that avocado can use
them without fetching moread. moread requires ftnkit v0.1.0.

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

### Earlier

- Reply in another area (Shift+R); search with motoss's index when the base
  has one (moread 0.4.0).
