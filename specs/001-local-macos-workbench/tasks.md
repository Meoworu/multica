# Tasks: macOS local workbench

Input: `spec.md`, `plan.md`, `research.md`, `data-model.md`, `contracts/local-workbench.md`, `quickstart.md`.
Spec Kit Codex integration: 1.5.0. Review Gate: 1.1.0; formal review belongs to the review stage.

## Phase 1: Setup

- [x] T001 Verify the approved planning commit and preserve the assigned branch; record the fixed implementation base in `development-log.md`.
- [x] T002 Resolve the installed integration, hooks and feature directory using `.specify/scripts/bash/setup-tasks.sh`; generate this `tasks.md`.
- [x] T003 Record the build environment and prerequisite results in `development-log.md`, including Docker, Compose, architecture, toolchains and distribution identity availability.

## Phase 2: Foundation

No user story implementation starts until the local runtime and isolation assumptions have been exercised.

- [x] T004 Exercise loopback publishing, container connectivity and denied external access on the target Docker engine; record the commands, exit codes and results in `development-log.md`.

  Resume checkpoint: Docker recovered after the authorized restart. Direct publishing on an internal network did not expose a port; the plan's host-proxy alternative passed the preliminary IPv4 proof in `network-proof.py`. Production HTTP/WebSocket relaying and full application acceptance remain future work.

- [x] T005 Define the versioned release manifest in `apps/desktop/resources/local/release.json` (generated, not committed), pin source, patch list, architecture and component digests; follow `data-model.md`, entity 构建清单, fields 应用版本、上游提交、补丁列表、组件镜像摘要、数据库大版本、支持架构.
- [x] T006 Add `deploy/local/compose.yml` with an isolated project, internal network, persistent database/uploads, loopback Web/API ports and no database publishing; fail on missing image digests or secrets.
- [x] T007 Implement serialized instance state and restrictive config storage in `apps/desktop/src/main/local-workbench/config.ts`; follow `data-model.md`, entity 本地安装实例, fields 实例 ID、Compose 项目名、版本、端口、网络策略、本地配置、密钥文件 and its state transitions.

## Phase 3: US1 — Install and initialize (P1, MVP)

Goal: install with explicit Docker dependency, initialize one owner and open a blank workspace.
Independent test: clean Apple silicon Mac, one stack across repeated launches, loopback-only ports, useful missing-dependency and port-conflict errors.

- [x] T008 [P] [US1] Add local Docker context validation and lifecycle regression tests in `apps/desktop/src/main/local-workbench/local-workbench.test.ts`.
- [x] T009 [US1] Implement explicit image preparation, cached startup, stop, readiness and bounded redacted diagnostics in `apps/desktop/src/main/local-workbench/manager.ts`.
- [x] T010 [US1] Add container-local short-lived authentication delivery in `server/cmd/local_workbench/main.go` and `server/internal/localworkbench/auth.go`, reusing existing verification/session logic and constraining the instance owner; follow `data-model.md`, entity 本地所有者, fields 本地身份、验证码 and initialization invariants.
- [x] T011 [US1] Test concurrent owner initialization, expired/replayed credentials and ordinary deployment compatibility in `server/internal/handler/local_auth_test.go`.
- [x] T012 [US1] Expose validated current-instance operations through native menus in `apps/desktop/src/main/local-workbench/index.ts`; the sandboxed web renderer receives no privileged IPC or preload bridge.
- [x] T013 [US1] Wire local startup, errors, service status/logs and blank-workspace initialization in native menus in `apps/desktop/src/main/local-workbench/index.ts`; document the version 1 skipped template result in `contracts/local-workbench.md`.
- [x] T014 [US1] Add independent application identity, storage, local endpoints and DMG packaging in `apps/desktop/electron-builder.local.yml` and `apps/desktop/scripts/package-local.mjs`, omitting agent/voice downloads.
- [ ] T015 [US1] Record clean installation, startup, fault handling and SC-01/SC-05 evidence in `acceptance-results.md`.

## Phase 4: US2 — Offline use and reauthentication (P1)

Goal: cold start and log in offline, persist all core workbench operations.
Independent test: stop services, sign out, clear caches, disconnect external network, then log in and verify tasks/comments/attachments/settings after restart.

- [x] T016 [US2] Integrate the private local credential flow into desktop sign-in via `apps/desktop/src/main/local-workbench/manager.ts` and `index.ts`, without exposing codes in public HTTP or logs.
- [x] T017 [P] [US2] Audit and bundle core frontend assets and local URLs in `apps/web/next.config.ts` and `Dockerfile.web`; follow `data-model.md`, entity 附件与本地资源, fields 运行期配置、核心静态资源.
- [x] T018 [US2] Add offline cold-start and persistence scenarios in `e2e/local-workbench.runtime.mjs` (explicit Docker opt-in), scoping database fixtures to their workspace and never executing installed agent CLIs.
- [ ] T019 [US2] Record SC-02 and restart persistence evidence, including attachment checksums and existing run fixtures, in `acceptance-results.md`.

## Phase 5: US3 — Maintenance and recovery (P1)

Goal: consistent backups and staged restore/upgrade with failure recovery and explicit uninstall choices.
Independent test: compare fixture IDs/fields and attachment hashes after restore and upgrade; interrupt maintenance and verify original data; test both uninstall paths.

- [x] T020 [P] [US3] Add corruption, traversal, compatibility and interrupted-maintenance tests in `apps/desktop/src/main/local-workbench/local-workbench.test.ts` and `e2e/local-workbench.runtime.mjs`.
- [x] T021 [US3] Implement stopped-writer database/uploads/config archives in `apps/desktop/src/main/local-workbench/backup.ts`; follow `data-model.md`, entity 备份归档, fields 版本清单、逻辑库备份、附件、恢复必需的配置和密钥 and archive validation/exclusion constraints; 附件与本地资源 fields 相对路径、长度、摘要.
- [x] T022 [US3] Implement isolated restore preflight, validation and recoverable switching in `apps/desktop/src/main/local-workbench/restore.ts`, requiring reauthentication and explicit replacement confirmation.
- [x] T023 [US3] Implement staged same-PostgreSQL-major upgrades and rollback in `apps/desktop/src/main/local-workbench/upgrade.ts`, `restore.ts` and `index.ts`, preserving the original instance and holding its write pause until successful activation.
- [x] T024 [US3] Wire file selection, maintenance progress and keep/delete uninstall choices in native menus in `apps/desktop/src/main/local-workbench/index.ts`, limiting deletion to instance-owned data and requiring explicit confirmation.
- [x] T025 [US3] Record SC-03 fixtures, upgrade versions, failure recovery and both uninstall results in `acceptance-results.md`.

## Phase 6: US4 — Outbound traffic controls (P1)

Goal: zero official business/telemetry traffic and independent default-off update/download controls.
Independent test: capture desktop, frontend, backend and container traffic for installation, initialization, core work, errors and idle timers with each control disabled.

- [x] T026 [P] [US4] Inventory outbound entry points and allowed installation-only requests in `outbound-audit.md`, citing source locations and separating initial image preparation.
- [x] T027 [US4] Enforce local telemetry/analytics/error-reporting settings in `deploy/local/compose.yml`, `apps/desktop/src/main/local-workbench/index.ts`, `request.ts` and `online.ts` and relevant web/backend initialization.
- [x] T028 [US4] Add independent default-off update/resource controls and constrained request destinations in `apps/desktop/src/main/local-workbench/index.ts`, `request.ts` and `online.ts`; do not use the official updater feed.
- [ ] T029 [US4] Verify prohibited requests are blocked across desktop sessions and container routes; record SC-04 capture results and redacted evidence in `acceptance-results.md`.

## Phase 7: Verification and internal delivery

- [x] T030 Update every affected locale in `apps/docs/content/docs/` after searching feature/old terms; follow the default-off feature flag exception where applicable.
- [x] T031 Run frontend, Go, script and UI token checks required by `AGENTS.md`; record exact exit codes and report locations in `development-log.md`.
- [ ] T032 Build local arm64 images/DMG, verify embedded endpoints and license/NOTICE/EE/third-party attribution materials, then verify signing, notarization and clean-machine acceptance in `acceptance-results.md`.
- [x] T033 Update `tasks.md`, commit all review inputs, export the development reference, save/read back `review_handoff` and transition to review after automated checks pass, with the requester's explicitly deferred acceptance checks disclosed.

## Review repair 1

- [x] R001 Keep old writers stopped from the upgrade snapshot until durable activation; resume original services after snapshot, preflight or staged-restore failure. Preserve normal independent-backup behavior.
- [x] R002 Exercise the real backup/restore orchestration with concurrent synthetic write attempts, acknowledged-record preservation, three failure boundaries and standalone backup in `upgrade.test.ts` (5 passing cases).
- [x] R003 Recheck actual frontend/API health on Start / Retry even when cached state is ready; restart unhealthy services and cover the retry regression.
- [x] R004 Exercise both optional-source controls independently using synthetic pinned metadata and mocked fetch; no organizational network source is invented or enabled in the installer. Actual enabled-source traffic acceptance remains deferred.
- [x] R005 Run the updated real Docker upgrade/write-pause fixture, package a replacement smoke DMG, record checks and update the version handoff for another review. The previous smoke package does not contain these fixes. See `review-repair-1.md`; replacement version is `0.15.1-local.14`.

## Review repair 2

- [x] R006 Durably rewrite and read back the original selection before recovery resumes writers; keep recovery pending on persistence failure and retry it before Start can open services. Confirm directory-entry durability when loading after restart.
- [x] R007 Add real-filesystem fault injection before replacement and after actual rename, rollback/write/restart checks, and persistent sync failure with blocked retry/restart. Local regressions: 23 passed, including fail-closed directory ENOENT handling.
- [x] R008 Recheck frontend/build and real Docker post-rollback writes across configuration reload, replace the internal smoke artifact, and export/save the latest review inputs. Preserve the fixed base, both review rounds and existing acceptance deferrals. See `review-repair-2.md`; replacement version is `0.15.1-local.17`.

## Dependencies and parallel execution

Setup → foundation → US1 → US2. US3 depends on US1 state/lifecycle and the release manifest. US4 inventory can run alongside US1; enforcement integrates after US1, before final offline/traffic acceptance. Final verification depends on all four stories.

- US1: T008 tests can be prepared separately from T010 container command; T012 waits for manager/auth contracts.
- US2: T017 asset audit can run beside T016; T018/T019 wait for both.
- US3: T020 tests can be prepared while backup format is specified; restore/upgrade are sequential after backup.
- US4: T026 inventory can run separately from maintenance; T029 waits for T027/T028.

## Implementation strategy

First establish the runtime/isolation proof, then deliver US1 as the first executable increment. Add offline operation, maintenance and outbound controls, preserving all acceptance criteria. A checkbox represents verified completion only. External prerequisites or failed foundational checks remain unchecked and are recorded as blockers; they do not count as a review-ready implementation. Optional after_implement Review Gate is reserved for the review agent.

## Delivery checkpoint

Implementation paths above now refer to the actual files. Native menu actions call the manager directly; the remote web renderer has no privileged bridge. The release manifest is generated from a clean committed source tree and bundled with fixed image IDs. Backups are private directory bundles, selected with the native folder picker. Upgrade reuses the staged restore pipeline.

T015, T019 and T029 remain open: development-host integration evidence does not establish clean-machine installation, complete external-network disconnection, second-machine isolation or all-process traffic capture. T032 remains open: the ad-hoc signed smoke DMG passes local integrity checks, but no Developer ID identity is available and notarization/Gatekeeper acceptance did not run. On 2026-12-14 the requester explicitly accepted code review first, followed by internal test-package acceptance. Signing/notarization are deferred until formal distribution; the remaining real-machine checks are deferred to acceptance after review, not waived. T033 records the version handoff under that authorization. See `acceptance-results.md` and `outbound-audit.md`.

## Review repair 3

- [x] R009 Persist original/candidate configurations and an unresolved activation decision before replacing the selector. Retain the settled decision as authoritative; cold load resolves pending decisions before startup.
- [x] R010 Add old-backup/newer-original data with selector-sync plus pre-rename rollback faults, failed cold recovery, fresh-manager restart, committed-decision recovery and malformed-journal regressions. Local suite: 26 passed.
- [x] R011 Run the extended real Docker double-fault/cold-start fixture, rebuild the internal smoke artifact, record check exits and export/read back the next review handoff without changing review-cycle history. See `review-repair-3.md`; replacement version is `0.15.1-local.19`.

## Approved v0.4 follow-up

Historical checkboxes describe their recorded versions, not validation of this revision. The user authorized continued v0.4 repair and returned the issue to development. Preserve the original four review rounds and fixed base `962d55abc1839aae60b056430c996c8160651009`.

- [x] V001 Integrate planning `eeff7fd0f` with implementation `36efadd53` on the assigned branch; retain both histories and reconcile `contracts/local-workbench.md`.
- [x] V002 [US3] Stop and verify the unselected owned project before cold activation settlement in `config.ts`, `manager.ts` and `index.ts`; Stop Services checks both journal instances. Follow `data-model.md`, entity 实例切换记录, fields 原实例、候选实例、切换决定 and retryable state. Add pending, committed, failed-stop and still-running-container regressions in `local-workbench.test.ts` (29 local tests passed).
- [x] V003 [US1] Validate the local-only recovery injection in `packages/core/auth/store.ts`, `packages/core/platform/`, `apps/web/components/web-providers.tsx` and `apps/desktop/src/main/local-workbench/index.ts` against the final packaged app. Follow `data-model.md`, entity 本地所有者, fields 本地身份、会话存储 and single-owner initialization. Source implementation and 14 auth-store tests pass. Final local.26 packaged entry, in-session cookie expiry triggered by a UI read, and reopen preserve the same owner/workspace; clean-machine and full-disconnection acceptance remain deferred.
- [x] V004 [US3] Run `e2e/local-workbench.runtime.mjs` and `e2e/local-workbench.crash-child.mjs` through real pending/committed process exits for restore and upgrade, stop failure/retry, data preservation and both-project stop. Final real Docker fixture exits 0 from local.19 to local.26, including all four process-exit boundaries and both-project stop. Earlier disk-exhaustion failure is retained as history.
- [x] V005 [P] Update all seven `apps/docs/content/docs/desktop-app*.mdx` locales for automatic local session entry and both-project service recovery.
- [x] V006 Complete required checks, build a replacement smoke DMG from committed source using `apps/desktop/scripts/package-local.mjs`, record final artifact and SC-01–SC-06 evidence with the authorized acceptance deferrals, then export/save the review handoff. Required frontend/static/script checks, packaged native session verification, real Docker regression, signature/DMG integrity and split reconstruction pass. See `v0.4-verification.md`; external acceptance tasks above remain open.

V001 precedes V002/V003; V004 verifies V002, and V006 depends on both implementation paths and V004. V005 can run alongside tests. Existing manual-acceptance tasks remain open. The optional after_implement Review Gate is reserved for the reviewer.

Disk recovery follow-up: approximately 44 GiB free verified. Typecheck 14/14, lint 8/8, scripts 189, UI tokens and the local main-process bundle now pass. Docker Desktop restart (45 seconds) and subsequent engine query (15 seconds) both timed out. V003, V004 and V006 remain open: native packaged acceptance, retained-project cleanup, Docker regressions and a replacement DMG are still outstanding. See the follow-up in `v0.4-development-checkpoint.md` and issue-attached logs for the repeated frontend result.

Frontend follow-up completed: reduced-concurrency repeat passed, then required root `pnpm test` exited 0 with 9/9 cached tasks. Desktop 1,231, core 3,969 passed / one skipped, web 491 and views 10,624. The initial text-contrast timeout did not recur; no product or test code was changed in this follow-up.

Final Docker recovery follow-up: local.26 is built from `1fca6d5e037aa0313b8b789ec8ea0ec71efc48ba`. The local Vite configuration explicitly externalizes Electron using rolldownOptions; this fixes the native startup failure found in packaged testing. V003/V004 are verified on the development Mac. V006 records the internal smoke artifact and disclosed external acceptance deferrals, not release acceptance. Original review history is unchanged.

## Session recovery maintenance follow-up

- [x] S001 Continue the reviewed implementation without regenerating the approved spec/plan; retain the fixed review base and previous review history.
- [x] S002 Allow the local recovery navigation to wait for the maintenance lock. Keep concurrent recovery requests coalesced and ordinary maintenance attempts exclusive.
- [x] S003 Add desktop-shell regression coverage using the real manager lock, navigation handlers and auth store, with controlled native-dialog and service adapters. Cover cancellation, completion, dialog failure, repeated expiry and return to the same workspace path. All three new cases fail without the recovery wait and pass with it.
- [x] S004 Remove the extra trailing blank line in the local-workbench contract; validate the diff against the fixed review base.
- [x] S005 Record final checks, prepare the replacement internal package and commit review inputs in `session-recovery-repair.md`. Existing external acceptance deferrals remain open; the version handoff follows the issue workflow.

## Lifecycle recovery follow-up

- [x] L001 Continue from the second review's exact HEAD and retain the fixed review base, approved plan and review-cycle history.
- [x] L002 Separate automatic session refresh from explicit service startup. Cancel pending recovery on explicit Stop, confirmed removal and quit; recheck lifecycle intent under the maintenance lock. Serialize Stop and shutdown with in-flight maintenance/recovery.
- [x] L003 Cover expiry before/during/after Stop, stop failure, explicit restart, shutdown behind backup and Stop during sign-in. Retain all backup regressions. The four Stop interleaving cases fail against the reviewed entry point (exit 1).
- [x] L004 Preserve the current accessible workspace on session recovery and fall back safely when it is absent from the authorized workspace list. Cover switching between two workspaces and update all desktop-app documentation locales.
- [x] L005 Complete required checks, prepare the replacement smoke package and record final review inputs in `lifecycle-recovery-repair.md`. Local suite 42, desktop 1,244 and all required frontend/static checks pass; local.33 package integrity and split reconstruction pass. Existing external acceptance deferrals remain open.

## Backup recovery retry follow-up

- [x] B001 Continue from `d86d0719f`, the third review's exact HEAD, and preserve the fixed review base, approved plan and review-cycle history.
- [x] B002 Check local service readiness and retry credential acquisition after maintenance. Coalesce concurrent requests in the desktop shell and let later expiries on the same page request a fresh recovery. Keep workspace initialization outside the retry loop.
- [x] B003 Verify recovery after transient readiness and sign-in failures, recovery after exhausted attempts, and cancellation on Stop Services and Quit. Local workbench suite 46 passed and auth suite 14 passed.
- [x] B004 Complete required checks and prepare the local.37 smoke package from committed source. Real Docker upgrade and recovery from local.33, signature, DMG and split reconstruction checks passed. See `backup-recovery-repair.md` for evidence and pending acceptance checks.
