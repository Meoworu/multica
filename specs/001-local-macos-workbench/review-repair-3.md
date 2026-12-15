# Review repair 3: activation decisions survive process restart

Date: 2026-12-14. Development response, not a Review Gate verdict. Reviewed HEAD is `e5d0f24c5be03bdc0d58db1d3b48cd2358885051`; fixed base remains `962d55abc1839aae60b056430c996c8160651009`. All three review rounds and the approved spec/plan are preserved.

## Finding and repair

The third review restored a backup older than the active instance. After actual selector replacement, a directory-sync failure followed by failure to create the rollback file left only an in-memory recovery flag. Reconstructing the manager could choose the backup and hide records acknowledged after that backup. Merely confirming the current selector's directory entry could not recover the lost intent.

Before changing the selector, restore now durably writes private `activation.json`, schema 1, containing the complete original and candidate configurations and a decision. It uses the existing atomic private write, file sync and parent-directory sync. The original/candidate data directories remain intact. The journal is outside the backup payload, so importing a backup cannot import stale installation decisions.

| Persisted decision | Startup/recovery behavior |
| --- | --- |
| `pending` | Restore the original selector and settle the decision as `previous` before services can accept writes |
| `previous` | Confirm/reconstruct the original selector and synchronize the directory before startup |
| `candidate` | Confirm/reconstruct the committed candidate selector before startup; do not incorrectly undo a completed decision because of a later sync error |

The settled journal remains authoritative rather than being deleted, avoiding an ambiguous cleanup boundary. Commit writes the candidate selector first and the candidate decision second. Errors before the decision leave durable undo information. Errors after the decision are resolved from that decision; if candidate recovery is durably confirmed, restore completes successfully rather than reporting a rollback that did not occur. Any unresolved I/O failure leaves services stopped. A subsequent transaction cannot overwrite an unresolved journal or a stale manager's selection.

`loadInstance()` resolves this record before ordinary identity loading/initialization. Normal Start also resolves it before opening services; the explicit internal staging start skips resolution while the owning restore validates its candidate. The process-local pending flag remains useful for retry UI, but is no longer the sole recovery authority. Both malformed journals and failed recovery block startup. Existing installations without a journal retain their original format. Keep-data uninstall retains it; delete-data uninstall removes the entire owned root, including the journal. No instance-schema migration or external service is introduced.

## Evidence

The targeted suite has 26 passing cases. New real-filesystem tests preserve an old-backup record plus a newer acknowledged original record, inject EIO after observing the actual renamed candidate selector and ENOSPC before rollback rename, verify cold recovery remains blocked while the fault persists, then load into a fresh manager after clearing the fault. The original ID and both original records survive; another acknowledged write survives a subsequent load. Additional controls cover the already committed decision and malformed journals. File writes and rename remain real; only the relevant I/O calls and Docker transport are replaced.

The extended opt-in Docker fixture runs the same double-fault path on real PostgreSQL and actual restore files. Its backup predates an acknowledged comment. While faults remain, loading fails; after clearing them, loading and a newly constructed manager choose the original instance and retain the comment. A second comment written after cold recovery survives another stop/reload/new-manager/start/login cycle. The complete historical execution row, core CRUD, attachment content, upgrade write pause, ordinary rollback, corrupt-backup rejection, WebSocket upgrade and both uninstall paths also pass. All fixture-owned containers/data are removed. This is I/O fault injection and fresh-manager startup, not a physical power-loss experiment.

| Current check | Exit | Result |
| --- | --- | --- |
| Frozen install, Node 22.23.4 / pnpm 10.28.2 | 0 | Lockfile unchanged |
| Spec Kit prerequisite entry | 0 | Explicit feature directory; existing tasks/plan preserved; requirements checklist 6/6 |
| Root `pnpm typecheck` | 0 | 14/14 tasks, 13 cached |
| Root `pnpm lint` | 0 | 8/8 tasks, 7 cached |
| Root `VITEST_MAX_WORKERS=2 pnpm test --concurrency=1 --env-mode=loose` | 0 | 9/9 tasks, 7 cached; desktop 110 files / 1228 tests |
| Focused local suite | 0 | 26 passed |
| Root `pnpm check:ui-tokens` | 0 | 1536 source files |
| `node --check e2e/local-workbench.runtime.mjs` | 0 | Valid |
| Opt-in Docker runtime on Node 22 | 0 | local.17 to local.19; double-fault cold recovery and post-recovery write/reload assertions passed |
| Browser capture | 0 | 141 renderer requests, zero external destinations; not a whole-machine capture |
| `package:local --resources-only` | 0 | Source-matched images, immutable manifest, licenses and image bundle |
| `electron-vite build --config electron.vite.local.config.ts` | 0 | Local main bundle |
| `electron-builder --dir` with local config, arm64, ad-hoc identity, notarization disabled and publish never | 0 | Signed application folder |
| Source app strict codesign verification | 0 | Passed |
| Direct HFS+ compressed DMG creation and `hdiutil verify` | 0 | Standard internal test DMG with Applications link |
| Read-only mount, embedded image/source/version checks, mounted app signature and detach | 0 | All passed; mount removed |
| Part verification, streaming reconstruction hash and reconstruction-script syntax | 0 | Six parts match the original image hash |
| `git diff --check` | 0 | Clean patch |

The resource-only/app-folder/direct-DMG pipeline avoids the writable intermediate that exhausted disk in the previous repair; that helper was not rerun here. Only this task's generated build copies were cleaned. Go, migrations and packaging-script implementation are unchanged; their earlier results remain historical, not claimed as rerun. Raw outputs stay private under `.multica/checks/` because package-manager and build output contain local details.

## Current artifact and remaining acceptance

- Product source: `ec893d67245f994e78c0d83e1db7cf428db37ec5`; subsequent changes only update evidence/tasks.
- `multica-local-0.15.1-local.19-mac-arm64.dmg`, 451063788 bytes.
- SHA-256: `03654aeadb8b9705daf77d12232a7a9ce5ac481f988093f5c0919fb95d5546b9`.
- Six parts, reconstruction script, checksums and release manifest accompany delivery. **local.19 supersedes local.17**, which lacks persistent activation intent.
- Apple silicon macOS 13+ and local Docker Desktop/Compose are required. The application is ad-hoc signed, not notarized. No remote push/publication occurred.

Developer ID/notarization remain deferred until formal distribution. Clean-Mac packaged launch/native maintenance, complete offline operation, second-machine isolation, installed optional sources and all-process traffic capture remain required at internal acceptance after review under the existing requester approval. They are not passed or waived. Review Gate 1.1.0 remains for the reviewer; development preserves the three-round history and does not issue its own verdict or override.
