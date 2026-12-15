# Local session recovery maintenance repair

The local shell now waits for maintenance to release its lock before resuming the pending session recovery. Parallel expiry requests share the existing startup promise. Ordinary maintenance requests still reject overlap. The original workspace initialization and cookie flow remain unchanged; no failed writes are replayed.

## Revision

- Reviewed starting implementation: `d513609af99709dbb38445e27ed01cef383866b8`.
- Product source: `7edd03a51f5ac8d2f412df5c422ad6a05bd7e24e`.
- Assigned development branch: `agent/agent/quna-14`.
- Fixed review base: `962d55abc1839aae60b056430c996c8160651009`.
- Feature directory: `specs/001-local-macos-workbench`; existing spec and plan retained.
- Both the assigned starting commit and the reviewed implementation remain ancestors of the development HEAD.

## Review responses

- Blocking finding: recovery waits for the maintenance lock instead of reporting a busy error and leaving renderer recovery suppressed.
- Style finding: removed the contract's extra trailing blank line.
- Three desktop-shell cases exercise the real maintenance lock, auth store expiry callback, menu callback and navigation handler. Controlled dialog/service adapters cover cancellation, completion and dialog failure; all return to the same workspace path and allow a later expiry to recover again.
- The three new cases fail without the recovery wait (exit 1) and pass with it (exit 0). This is an automated shell regression, not evidence from a running native dialog or live HTTP 401.

## Checks

| Command | Exit | Result |
| --- | ---: | --- |
| Spec Kit prerequisite check with explicit feature directory | 0 | Existing tasks and plan resolved; requirements checklist 6/6 complete |
| pnpm 10.28.2 install --frozen-lockfile --offline | 0 | Frozen workspace install |
| pnpm typecheck | 0 | 14/14 tasks; 13 cached |
| pnpm lint | 0 | 8/8 tasks; 7 cached, existing warnings outside this change |
| pnpm test --concurrency=2 | 0 | 9/9 tasks; 7 cached, desktop 1,234 passed |
| Local-workbench Vitest suites | 0 | 32 passed, including 3 new cases |
| pnpm check:ui-tokens | 0 | 1,535 source files checked |
| Local Electron production bundle | 0 | 206 modules |
| git diff --check against the fixed review base | 0 | Contract whitespace corrected |

The initial prerequisite call used the unsupported SPECIFY_FEATURE variable and failed to resolve the feature directory; the corrected SPECIFY_FEATURE_DIRECTORY call above passed. The system pnpm 11 install was stopped (exit 143) before using the repository-pinned pnpm 10.28.2. Neither changed dependency manifests or lockfiles.

The docs search found existing automatic recovery guidance in every desktop-app locale. This fix restores that documented behavior; no new setting or entry point was introduced. No backend, SQL, mobile or script source was changed in this repair, so their additional checks were not repeated. The optional after_implement Review Gate is reserved for the reviewer.

## Remaining acceptance

Previously deferred acceptance remains open: clean Mac installation, complete external-network disconnection, second-machine isolation, independent native-menu maintenance and all-process outbound capture. Developer ID signing and notarization remain deferred until distribution. The new automated regression does not replace these manual checks. Review history and counters were not changed.

## Replacement internal artifact

- Version: `0.15.1-local.30` (Apple silicon, requires local Docker Desktop/Compose).
- Artifact source HEAD: `7edd03a51f5ac8d2f412df5c422ad6a05bd7e24e`; subsequent review-input changes are documentation only.
- DMG: `multica-local-0.15.1-local.30-mac-arm64.dmg`, 438,269,818 bytes.
- SHA-256: `91b749c8a58f91ca3de41340c00bb07b40bd6e9393dcfcc9e6a5160c66f5eb45`.
- The standard smoke packaging command exited 0. `codesign --verify --deep --strict`, `hdiutil verify`, mounted-image archive/manifest/license comparisons and six-part reconstruction/checksum verification all exited 0. The main bundle contains the maintenance wait and recovery call. The mounted image was detached after inspection.
- This is an ad-hoc signed smoke package. No native app launch or real dialog interaction was performed on this revision; no new real-Docker lifecycle fixture was run. Prior runtime evidence remains historical. This artifact replaces the earlier smoke package for subsequent acceptance, not proof of release acceptance.

Download the six numbered parts, SHA256SUMS.txt and reassemble.command to the same folder and run `bash reassemble.command`. The script reconstructs and verifies the DMG; it does not install or launch it. No remote branch was pushed and no PR was created, following the local handoff scope.
