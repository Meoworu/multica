# Backup session recovery repair

QUNA-14, v0.4 review cycle 2, addresses the finding on `d86d0719f21b3a00a057a2347a6a028499686e41`. The fixed review base is `962d55abc1839aae60b056430c996c8160651009`. The branch incorporates the reviewed commit and the assigned worktree's starting commit. The merge has the same tree as the reviewed commit.

The local desktop shell checks both the API and frontend after maintenance releases its lock. It tries up to three times, with one second between attempts and a timeout on each probe and credential request. It opens the current accessible workspace after obtaining a session. Workspace initialization is outside the retry loop. Concurrent expiry requests share one desktop recovery operation. If that operation fails, later expiry in the same renderer can request another recovery. Stop Services and Quit invalidate the operation before it can retry or open the workspace.

The new desktop tests use the real maintenance lock, navigation handlers and authentication store with controlled service and dialog adapters. They exercise a completed backup followed by temporary service unavailability and a failed authentication attempt, another recovery after exhaustion in the same renderer, and Stop Services and Quit during the retry delay. The original cancel, complete and error paths remain covered. The first run of the new tests exposed a fixture race in the backup case. The test now waits for the save dialog before expiring the session.

## Checks

| Check | Exit | Evidence |
| --- | ---: | --- |
| Spec Kit 1.5.0 prerequisites | 0 | Existing feature directory and tasks resolved. Requirements checklist 6/6. |
| pnpm 10.28.2 frozen offline install | 0 | Locked workspace dependencies installed. |
| Local workbench tests | 0 | 46 passed, including four added cases. |
| Auth store tests | 0 | 14 passed. |
| Typecheck and lint | 0 / 0 | 14/14 and 8/8 tasks. |
| Frontend tests | 0 | 9/9 tasks. Desktop 1,248 passed, Views 10,624 passed. |
| UI tokens and script tests | 0 / 0 | 1,535 source files scanned and 189 tests passed. |
| Local Electron main build | 0 | 206 modules built. |
| Fixed-base and reviewed-head diff checks | 0 / 0 | Both passed. |
| Apple silicon smoke package | 0 | Web and API images built. The DMG and mounted app passed integrity and ad-hoc signature checks. |
| Split DMG reconstruction | 0 | All six parts matched their checksums. The reconstructed DMG matched the original byte for byte. |
| Real Docker fixture | 0 | Upgraded from local.33 to local.37 using the published manifests. Verified backup and restore, four restore/upgrade process-exit boundaries, stop failure and retry, data retention and uninstall on synthetic data. |

## Internal package

- Version `0.15.1-local.37`, Apple silicon.
- Source `76f3b4acfc8d970f4e10d14e29f3a213a0c3f526`. Review documentation was recorded after the build.
- DMG SHA-256 `c991355832a97d832e343a50a16ff3e29fc5d763ab36798015dba01d2e875225`.
- Use all six parts, `SHA256SUMS.txt` and `reassemble.command` together.

The new recovery cases use controlled adapters. The native window interaction was not repeated for this DMG. Clean Mac, complete external-network disconnection, second-machine isolation, independent native-menu maintenance and full-process outbound capture remain deferred to acceptance. Developer ID signing and notarization remain deferred until distribution.
