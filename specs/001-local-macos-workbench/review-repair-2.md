# Review repair 2: durable recovery selection

Date: 2026-12-14. Development response to the second review, not a Review Gate verdict. Reviewed HEAD is `183cc95adda58f51d9989fa0b4f1cbdd621eaa11`; fixed base remains `962d55abc1839aae60b056430c996c8160651009`. Both review rounds and the approved specification/plan are preserved.

## Blocking finding and repair

The second review reproduced an activation write that successfully renamed `instance.json`, then failed synchronizing its parent directory. Recovery previously restarted the original instance without restoring the persisted selector, so writes acknowledged after rollback could disappear on the next configuration reload.

`restore.ts` now invokes `manager.recoverSelection(previous)` before restarting the original instance. Recovery rewrites the previous selector using the existing atomic file write and directory synchronization, parses the existing file back and compares its complete configuration. Only then does it clear pending recovery and permit startup. An incomplete recovery leaves the instance in error with writers stopped and both data copies retained. The upgrade wrapper does not automatically reopen such a pending recovery. Start retries the durable recovery before creating relays or starting services; another restore is refused while recovery is pending.

On a new process startup, `loadInstance()` confirms the selected directory entry before returning the configuration. A directory-confirmation error blocks startup rather than silently accepting an uncertain selection. Only ENOENT from reading the configuration file initializes a new identity; ENOENT from subsequent directory synchronization cannot replace an existing identity. Recovery reads the existing selector directly and never invokes the missing-file initialization path. No new configuration schema, migration or release compatibility shim is needed.

## Regression evidence

The actual filesystem is used for file writes and rename. Fault injection wraps only the relevant open/sync operations; it does not replace rename or return an invented selector. Cases cover activation failure before rename, one directory EIO after observing the staged selector, durable rollback followed by an acknowledged write and normal configuration reload, persistent EIO with blocked real Start and blocked restart, recovery after the fault clears, and ENOENT during directory confirmation without creating another identity. Together with the existing write-pause and local tests, 23 targeted regressions pass.

The real Docker fixture upgrades internal test release local.14 to local.17. It confirms old writers stay paused, core records and the complete historical execution row survive, injected `pg_restore` failure returns to a matching persisted/runtime selection, and a comment accepted after rollback remains visible after stop, real `loadInstance()`, startup and local reauthentication. Corrupt-backup rejection, WebSocket upgrade and both uninstall paths also pass. All fixture-owned containers/data are removed. Filesystem fault injection is synthetic; it is not represented as a physical power-loss experiment.

## Checks executed in this repair

| Check | Exit | Result |
| --- | --- | --- |
| Frozen install, Node 22.23.4 / pnpm 10.28.2 | 0 | Lockfile unchanged |
| Installed Spec Kit prerequisite entry | 0 | Explicit feature directory; existing tasks/plan preserved; requirements checklist 6/6 |
| Root `pnpm typecheck` | 0 | 14/14 tasks, 13 cached |
| Root `pnpm lint` | 0 | 8/8 tasks, 7 cached; existing unrelated warnings retained |
| Root `VITEST_MAX_WORKERS=2 pnpm test --concurrency=1 --env-mode=loose` | 0 | 9/9 tasks, 7 cached; desktop 110 files / 1225 tests |
| Focused local regression suite | 0 | 23 passed |
| Root `pnpm check:ui-tokens` | 0 | 1536 source files |
| Runtime fixture syntax check | 0 | Valid |
| Real Docker runtime, upgrade and post-rollback reload fixture | 0 | local.14 to local.17, complete persistence/recovery assertions passed |
| Browser request capture | 0 | 141 renderer requests, zero external destinations; not a whole-machine capture |
| Final `package:local --smoke` | 1 | Image builds, Vite application build and ad-hoc signing completed; dmgbuild failed because the host had no free space for its writable intermediate image |
| Direct compressed DMG creation using the already built/signed app | 0 | `hdiutil create -volname 'Multica Local' -srcfolder <prepared-folder> -format UDZO -ov <output>`; contains the signed app and `/Applications` link |
| Strict application codesign verification | 0 | Passed both before packaging and inside the mounted DMG |
| `hdiutil verify`, read-only mount/content checks and detach | 0 | Embedded release is local.17 at the expected source; mount removed |
| Split-part verification, streaming reconstruction hash, `bash -n reassemble.command` | 0 | All six parts reconstruct the original DMG hash; no second full-size reconstructed copy was written on this low-space host |
| `git diff --check` | 0 | Clean patch |

The initial focused fault-injection harness could not spy on the native ESM namespace export. It was corrected to use a mock module factory that preserves real filesystem operations, then the focused and full frontend suites passed. Go, migrations and packaging-script implementation are unchanged; their earlier results are historical, not claimed as rerun. Raw logs remain private under `.multica/checks/`. Only this task's generated intermediate output was cleaned to complete the alternate DMG path; no remote publication occurred.

## Replacement internal artifact and remaining acceptance

- Product source: `417dfb2123defe253b573994a13685d6d5710286`. Subsequent changes only record evidence/tasks.
- `multica-local-0.15.1-local.17-mac-arm64.dmg`, 457469679 bytes.
- SHA-256: `8da62c70941b55d30a9b6896f7f056bd1a6f5266ae89957df98cc6cbb083d439`.
- Six parts, reconstruction script, checksums and release manifest accompany the issue delivery. **local.17 supersedes local.14, which does not contain this repair.** The undistributed intermediate local.16 is also superseded.
- Standard DMG with ad-hoc signing, not notarized. Requires Apple silicon macOS 13+ and local Docker Desktop/Compose. The alternate image creation changes the disk-image layout, not the signed application or its embedded release.

Developer ID/notarization remain deferred until formal distribution. Clean-Mac packaged launch/native maintenance, complete offline operation, second-machine isolation, installed optional sources and all-process traffic capture remain required at internal acceptance after review under the existing requester approval. They are not marked passed. Development does not execute the optional Review Gate hook or change its review-cycle history; the next verdict belongs to the reviewer.
