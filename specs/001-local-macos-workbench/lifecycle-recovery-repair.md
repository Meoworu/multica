# Local recovery lifecycle follow-up

Automatic session recovery now refreshes only an already-ready instance. Service startup remains owned by explicit lifecycle actions: application launch, Start / Retry and confirmed restore/upgrade. Explicit Stop, confirmed removal and quit invalidate pending recovery immediately; recovery checks lifecycle intent again under the maintenance lock. Stop and shutdown serialize with ongoing maintenance and sign-in, and stopped sessions do not navigate back into the workbench.

Recovery also passes the active workspace slug to initialization. It selects that workspace only when the authenticated workspace list still contains it; otherwise the existing safe fallback applies. All seven desktop-app documentation locales and the local contract describe these behaviors.

## Versions and scope

- Reviewed starting HEAD: `6179c53b45e6492868e4673e27d9643c32d5787b`.
- Product source HEAD: `4792c06ca42fc901c7eac7eb6d31b13a64e10eb2`.
- Fixed review base: `962d55abc1839aae60b056430c996c8160651009`.
- Development branch: `agent/agent/quna-14`.
- Feature directory: `specs/001-local-macos-workbench`; the approved spec and plan are retained.
- This responds to the second review's blocking Stop/recovery interleaving and its accessible-workspace selection finding. Review history and counters are unchanged.

## Regression evidence

The four expiry/Stop cases fail against the reviewed entry point (exit 1), then pass with this repair. Coverage includes expiry before Stop while backup holds the lock, expiry during Stop, expiry after Stop, and Stop failure. Each confirms no automatic startup or sign-in until explicit Start; subsequent session recovery works again after that start.

Further shell tests cover quit behind backup, Stop during an in-flight sign-in, switching between two workspaces, and confirmed restore/upgrade reopening the workbench after Stop. The original cancel/complete/fail backup recovery cases remain. Workspace initialization is also tested against a real parsed two-workspace response, including loss of access and no duplicate creation.

The shell regressions use the actual maintenance lock, auth expiry callback and navigation/menu handlers, with controlled Electron dialogs and service adapters. They establish scheduling behavior, not native-window or live-Docker acceptance.

## Checks

| Command | Exit | Result |
| --- | ---: | --- |
| Spec Kit 1.5.0 prerequisite check with explicit feature directory | 0 | Existing tasks resolved; requirements checklist 6/6 complete |
| pnpm 10.28.2 install --frozen-lockfile --offline | 0 | Frozen workspace install |
| Local-workbench Vitest suites | 0 | 42 passed |
| pnpm typecheck | 0 | 14/14 tasks, 13 cached |
| pnpm lint | 0 | 8/8 tasks, 7 cached; existing warnings remain |
| pnpm test --concurrency=2 | 0 | 9/9 tasks, 7 cached; desktop 1,244 passed |
| pnpm check:ui-tokens | 0 | 1,536 source files checked |
| git diff --check against the fixed review base | 0 | No whitespace errors |

An initial root test invocation appended --maxWorkers=2 to every task. The node --test entry point rejected that Vitest-only flag (exit 9). The standard root command above subsequently passed. No dependency manifest, lockfile or test configuration was changed to obtain that result.

The initial platform reads failed with a TLS handshake timeout (exit 2). The CLI's documented GODEBUG=tlsmlkem=0 retry succeeded; no persistent CLI or daemon configuration was changed.

No backend, SQL, mobile or script source was changed in this repair, so their additional checks were not repeated. The optional after_implement Review Gate remains reserved for the review agent.

## Acceptance limits

Previously deferred acceptance remains open: clean Mac installation, complete external-network disconnection, second-machine isolation, independent native-menu maintenance and all-process outbound capture. Developer ID signing and notarization remain deferred until distribution. No new native app launch or real-Docker lifecycle run was performed for this repair. Earlier package and runtime results remain historical evidence.

## Replacement smoke artifact

- Version: `0.15.1-local.33`; Apple silicon, requires local Docker Desktop/Compose.
- Product source HEAD: `4792c06ca42fc901c7eac7eb6d31b13a64e10eb2`. Subsequent review-input changes are documentation only.
- DMG: `multica-local-0.15.1-local.33-mac-arm64.dmg`, 438,248,652 bytes.
- SHA-256: `1fce4e64f35567ea109ca4b84cbe725b29c0319d50aa93acbcb7b69c07b348fc`.
- The standard package:local smoke command exited 0; its local Electron production bundle contains 206 modules and includes the lifecycle guard and workspace-selection logic.
- Ad-hoc signature verification, DMG integrity verification, mounted app archive/manifest/license comparisons and six-part reconstruction/checksum verification all exited 0. The image was detached after inspection.
- The package supersedes the earlier internal smoke artifact for subsequent acceptance. It is not proof of native-dialog or release acceptance. Developer ID signing and notarization were not performed.

Download the six numbered parts, SHA256SUMS.txt and reassemble.command to the same folder and run `bash reassemble.command`. The script reconstructs and verifies the DMG without launching or installing it. No remote branch was pushed and no PR was created under the local handoff scope.
