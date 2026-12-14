# Review repair 1: upgrade write continuity

Date: 2026-12-14. This is a development response, not a Review Gate verdict. The reviewer owns the next review and its cycle count.

## Review input and response

Reviewed HEAD: `5b9bafb273795a932cca094860698846e658a7c1`. Fixed base remains `962d55abc1839aae60b056430c996c8160651009`. The first review identified one blocking upgrade write-loss defect and two suggestions. The approved specification and plan are unchanged.

| Finding | Repair / evidence |
| --- | --- |
| Old writers resumed between snapshot and upgrade activation | `upgrade.ts` prepares target images, creates a snapshot without resuming old writers, then invokes staged restore. The native upgrade menu uses this single orchestration under the existing exclusive lock. Old writers remain stopped through preflight, migration/readiness and durable activation |
| Failure recovery and standalone backups | Snapshot failures resume the old writers. The upgrade wrapper also recovers failures in restore preflight, before restore's own staging recovery is entered. Staged restore failures retain/restart the original instance. Independent backups still resume writers normally |
| Start / Retry trusted cached ready state | `manager.start()` now checks frontend and API health even when state is ready. Healthy repeated starts remain idempotent; unhealthy services and relays are recreated |
| No configured optional publisher sources | Added independent enabled/disabled tests with synthetic pinned metadata and mocked fetch. No real organizational feed is invented or enabled. The installed-app enabled-source traffic acceptance remains deferred, and the initial installer still has no optional online source |

## Regression checks

`upgrade.test.ts` uses actual backup/restore orchestration with a synthetic Docker transport and per-instance record files. Five cases cover concurrent attempts during the post-snapshot preflight, preservation of previously acknowledged records, successful writes after activation, snapshot/preflight/staged-restore failure recovery, persisted instance identity and ordinary independent-backup behavior. No agent CLI or model runtime is executed.

The opt-in real Docker fixture now calls the same `upgrade()` operation as the native menu. It attempts an authenticated issue write after the snapshot while restore preflight runs and verifies the write cannot succeed. It upgrades the previous internal test release `0.15.1-local.11` to `0.15.1-local.14`; task/comment/settings/attachment bytes and the complete historical execution row remain intact. Failure rollback, corrupted-backup rejection, frontend WebSocket and both uninstall paths also pass. All fixture-owned Docker containers and data are removed at the end.

| Check executed in this repair | Exit | Result |
| --- | --- | --- |
| Frozen dependency install, Node 22.23.4 / pnpm 10.28.2 | 0 | Lockfile unchanged |
| Spec Kit 1.5.0 prerequisite entry | 0 | Explicit feature directory; existing tasks/plan preserved; requirements checklist 6/6 |
| Root `pnpm typecheck` | 0 | 14/14 tasks; 13 cached |
| Root `pnpm lint` | 0 | 8/8 tasks; 7 cached |
| Root `VITEST_MAX_WORKERS=2 pnpm test --concurrency=1 --env-mode=loose` | 0 | 9/9 tasks; 7 cached; desktop 110 files / 1221 tests |
| Root `pnpm check:ui-tokens` | 0 | 1536 source files |
| Focused local regression suite | 0 | 19 passed, including 5 upgrade cases |
| `node --check e2e/local-workbench.runtime.mjs` | 0 | Syntax valid |
| Opt-in Docker runtime with previous-release descriptor and browser capture | 0 | Full upgrade/recovery fixture passed; 141 renderer requests, zero external destinations |
| `package:local --smoke` | 0 | Source-matched ARM64 images and replacement DMG built |
| `codesign --verify --deep --strict` | 0 | Ad-hoc application signature valid |
| `hdiutil verify` | 0 | DMG checksum valid |
| `bash reassemble.command` | 0 | All six parts and reconstructed DMG hash match |
| `git diff --check` | 0 | Clean patch |

An initial optional-source test failed because it compared a URL object directly with a string. The assertion was corrected to compare its string representation, and both the focused suite and root frontend suite subsequently passed. No product test failure is hidden. Go/migrations, shell scripts and packaging-script implementation are unchanged; their earlier successful checks are retained as historical evidence rather than claimed as rerun. Raw logs remain private under `.multica/checks/` and are not attached because they contain machine/package-manager details.

## Replacement test artifact

- Product source: `de1d973b7477957fcdcb9d3a76ef28c369553e5d`. Later repair documentation does not change product code.
- Version: `0.15.1-local.14`; file: `multica-local-0.15.1-local.14-mac-arm64.dmg`.
- Size: 438260145 bytes; SHA-256: `53502916a63a89c7c646bb1c3e94b6591b155796a35e444f50d2f79f8ff9428b`.
- Six attachment parts, a reconstruction script, checksums and release manifest accompany the issue delivery. **The previous 0.15.1-local.11 package is superseded and does not contain this repair.**
- The checksum-verified official dmgbuild 1.2.0 helper is supplied through supported `CUSTOM_DMGBUILD_PATH`. No remote push/publication occurred.

Developer ID signing/notarization remain deferred until formal distribution. Clean-Mac packaged launch and native maintenance, complete offline use, second-machine isolation, and combined desktop/backend/container traffic capture remain required at internal acceptance after review, under the requester's existing approval. These checks are not marked passed. The installed Review Gate 1.1.0 optional after-implement hook is left for the reviewer, and review-cycle history is preserved.
