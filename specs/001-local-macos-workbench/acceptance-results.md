# Local workbench development acceptance

Date: 2026-12-14. This is development evidence, not a formal review or distribution approval.

## Current repair 3 artifact

The current internal package is `0.15.1-local.19`, source `ec893d67245f994e78c0d83e1db7cf428db37ec5`, superseding local.17. Size: 451063788 bytes. SHA-256: `03654aeadb8b9705daf77d12232a7a9ce5ac481f988093f5c0919fb95d5546b9`. Private original/candidate activation decisions now survive process restart. Targeted real-file and actual Docker double-fault/cold-start checks preserve records acknowledged after an older backup and after recovery. Resource/image build, signed application folder, direct HFS+ compressed DMG, mounted signature/version and part hashes all pass. See `review-repair-3.md`. Existing signing and internal real-machine acceptance deferrals remain unchanged.

## Previous repair 2 artifact (superseded)

The current internal package is `0.15.1-local.17`, source `417dfb2123defe253b573994a13685d6d5710286`, superseding local.14. Size: 457469679 bytes. SHA-256: `8da62c70941b55d30a9b6896f7f056bd1a6f5266ae89957df98cc6cbb083d439`. It confirms durable instance selection before recovery resumes writers. Filesystem fault/restart regressions and real Docker post-rollback writes across reload pass. The normal DMG helper ran out of disk space; direct compressed image creation from the signed app, mounted signature/release verification and part hashes pass. See `review-repair-2.md` for exact exits, including the failed helper. Existing internal acceptance and signing deferrals remain unchanged.

## Previous repair 1 artifact (superseded)

The current internal test package is `0.15.1-local.14`, built from `de1d973b7477957fcdcb9d3a76ef28c369553e5d`, and supersedes `0.15.1-local.11`. Size: 438260145 bytes. SHA-256: `53502916a63a89c7c646bb1c3e94b6591b155796a35e444f50d2f79f8ff9428b`. It fixes the snapshot-to-activation write window and retries unhealthy services. Actual Docker upgrade from local.11, core persistence, historical execution preservation, failure recovery and the browser capture pass again. See `review-repair-1.md` for current checks and limits. It remains ad-hoc signed and unnotarized; the approved acceptance deferrals remain in force.

## Initial artifact identity (superseded)

- Product source: `1651eee2029d9eda9e69d3ab1749ffd0f0222644`.
- Upstream: `02ca98ad7d42814f01e632afb1bc457109caf689` (0.15.1).
- Test package: `multica-local-0.15.1-local.11-mac-arm64.dmg`, 438250324 bytes.
- SHA-256: `6341712362927a3310325f0579a8376067916f507f743740eaecf49af587a586`.
- Platform: Apple silicon, macOS 13 minimum; tested on macOS 26.7.3 with Docker Desktop, Engine 29.8.0, local ARM64 Linux engine and Compose 5.5.1.
- The package contains local backend/frontend/PostgreSQL images, release source/patch/image inventory, root LICENSE/NOTICE, both EE licenses and a workspace dependency license/notice inventory. Docker Desktop is an explicit separately installed dependency; this is not a zero-dependency installer.
- Build command: `pnpm --filter @multica/desktop package:local --smoke`, exit 0. The official checksum-verified dmgbuild 1.2.0 helper was supplied through its supported `CUSTOM_DMGBUILD_PATH` setting after the automatic downloader timed out. No remote publishing occurred.
- `codesign --verify --deep --strict` and `hdiutil verify`: exit 0. Signature is **ad hoc**, with no TeamIdentifier. Notarization was explicitly disabled for this smoke build.
- Production `package:local` without `--smoke`: exit 1 at the required Developer ID preflight. There are zero valid signing identities on this host. No signed distribution, notarization, stapling or default Gatekeeper acceptance is claimed.

## Reproducible integration evidence

Run the explicit opt-in fixture with cached images described by `release.json`:

```sh
MULTICA_RUN_LOCAL_WORKBENCH_TEST=1 MULTICA_LOCAL_CAPTURE=1 node e2e/local-workbench.runtime.mjs
```

For a version transition, set `MULTICA_LOCAL_PREVIOUS_RELEASE` to an actual cached prior release descriptor. The tested transition was the development prototype `9c95e472a11acf5ac7844ff57ea52e8f1a60fcf0` to product source `1651eee2029d9eda9e69d3ab1749ffd0f0222644`. Both are local-edition builds, not previously published releases. The prototype descriptor was completed with its actual upstream and patch inventory to match the current manifest contract. PostgreSQL major is 17 and migration level is 818 in the target.

The final fixture completed with exit 0, including:

- Repeated start uses the same backend container; private local login succeeds and public HTTP code delivery returns 403.
- Blank initialization succeeds without a template or installed agent runtime.
- Create task/comment, update workspace settings, upload and download an attachment; compare the attachment bytes after a stop/start and staged restore/upgrade.
- Insert a synthetic **completed** historical execution record, without dispatching a task or resolving an agent CLI; compare the full row JSON after restart and restore/upgrade.
- Backup with writers stopped; restore into a new isolated instance; preserve IDs, comment contents, settings and attachment content.
- Inject a failing `pg_restore`; retain the prior active instance and verify the original issue remains readable.
- Reject a corrupted backup manifest before replacing the active instance.
- Keep-data uninstall followed by restart retains the issue. Delete-data uninstall removes owned instance data while preserving the separately saved backup bundle.
- Render the local workspace in Chromium, observe the fixture issue, and successfully upgrade a workspace-scoped WebSocket through the frontend relay.
- Capture 141 renderer HTTP/WebSocket requests: all are loopback, with zero observed external destinations. This is a bounded browser capture, not a full machine packet capture.

The fixture removes only its own instance projects and data. Its synthetic screenshot is safe to share. Private raw logs and fixture environment files are intentionally excluded from deliverables.

## Success criteria status

| Criterion | Development evidence | Remaining acceptance |
| --- | --- | --- |
| SC-01 | ARM64 DMG built; idempotent runtime; loopback-only relays; no database/container published ports; dependency/context/port failures covered in unit tests | Install and launch the packaged app on a clean Mac with default security policy; second-machine reachability test |
| SC-02 | Internal-network runtime cold start, local reauthentication and core persistence pass; renderer uses only local resources | Full external-network disconnection on a clean Mac, including packaged Electron launch and native dialogs |
| SC-03 | Cross-version development fixture, full historical run row, core records, attachment bytes, rollback, corruption and both uninstall paths pass | Independent clean-machine/packaged native-menu acceptance and interruption beyond injected restore failure |
| SC-04 | Source audit, Docker internal network proof, default-off download tests and 141-request browser capture pass | Desktop main process, backend, containers and idle/error scenarios captured together, both switches independently exercised in the installed app |
| SC-05 | Version 1 blank initializer returns `skipped`, is idempotent, creates no runtime and rejects unsupported templates | No remaining implementation prerequisite; future template import is outside scope |

Do not treat these partial results as approval to release. Formal Review Gate remains for the review agent. Mandatory external acceptance can only be deferred by an explicit requester decision.

## Approved review sequence

On 2026-12-14 the requester explicitly accepted proceeding with code review first, followed by installation and acceptance using the internal smoke-test package. Developer ID signing and Apple notarization are deferred until formal distribution is needed. Clean-machine packaged installation, complete external-network disconnection, second-machine isolation, packaged maintenance and the combined desktop/backend/container traffic capture remain required at acceptance after review. They are deferred from the code-review entry gate, not waived or recorded as passed. Existing integration and automated-check evidence is unchanged. Review may proceed with these disclosed limitations; successful review alone does not complete acceptance.

## Download and reconstruction

The issue delivery uses six parts because the complete DMG exceeds the per-file attachment limit. Download all `.part01` through `.part06`, `SHA256SUMS.txt` and `reassemble.command` into one directory, then run `bash reassemble.command`. The script validates every part, concatenates in order and validates the original DMG hash. It does not install software or change Gatekeeper settings. The reconstructed image is the same ad-hoc signed smoke build described above.
