# Local edition outbound audit

Date: 2026-12-14. Scope: product source `1651eee2029d9eda9e69d3ab1749ffd0f0222644`.

| Channel | Control and source | Evidence / limit |
| --- | --- | --- |
| Desktop renderer | `apps/desktop/src/main/local-workbench/index.ts`: sandbox, context isolation, no privileged preload; direct session proxy; only the active loopback HTTP/WS origins plus data/blob; external navigation/windows denied | Browser runtime capture: 141 requests, zero external destinations. Packaged Electron all-process capture is still pending |
| Main-process bootstrap | `request.ts`: dedicated direct HTTP agent, only literal 127.0.0.1 HTTP; bounded response and timeout; no redirects | Regression tests cover proxy inheritance and redirect rejection |
| Runtime containers | `deploy/local/compose.yml`: internal network, no host port publication, no external Docker context; `relay.ts` uses fixed container helper destinations over Docker stdio | Foundation proof verifies denied external IPv4 and disabled IPv6; application fixture uses this topology. A second-machine test is pending |
| Loopback relay | `relay.ts`: bind 127.0.0.1 only, exact Host/Origin checks, bounded headers/concurrency; helper only accepts api/web destinations | Binary-stream regression test and real frontend WebSocket upgrade pass |
| Backend telemetry | Compose sets `DO_NOT_TRACK=1`, `ANALYTICS_DISABLED=1`; local endpoints; no mail delivery for local challenge | Public send-code denied, private challenge tested. All-process telemetry capture is pending |
| Web assets / analysis | `Dockerfile.web`: build-time Next telemetry disabled; local build and Compose omit analytics script URL; static resources included in image | Real workspace renders using local requests only |
| Electron background services | `index.ts` disables background networking, DNS prefetch and component updates; standalone entry does not import normal desktop updater, voice or CLI managers | Source audit only for main-process background behavior; packet capture still needed |
| Optional updates/resources | `online.ts`: two independently persisted default-off switches; explicit native menu request only; HTTPS publisher URL and SHA pinned, no query/credentials/redirects/browser state | Initial installer ships **no** optional source/feed. Unit tests cover disabled behavior and constrained requests. No automatic update installation is implemented |
| Installation preparation | Developer build downloads locked dependencies, Electron/tooling and pinned PostgreSQL image; other images are built from source. Installer bundles all three images | Build-time network access is distinct from installed workbench business traffic. Docker Desktop preparation can require network access |
| User integrations | No agent/model runtime, cloud authentication, team template or external application is installed by local initialization | Local fixture verifies blank initialization; adding external integrations is outside this acceptance |

Diagnostic messages retain bounded lifecycle/status information, not response bodies, login codes or database passwords. Backup bundles contain private business data and required local configuration, exclude transient verification/lockout/token rows, and must be kept private. The shared evidence contains only synthetic fixture data and no machine-specific absolute paths.

Observed zero renderer requests to external hosts must not be generalized to an unperformed whole-machine capture. SC-04 remains open until the installed desktop, frontend, backend, containers, idle/error states and both independent switches have the specified capture evidence.

Repair evidence at product source `de1d973b7477957fcdcb9d3a76ef28c369553e5d`: both optional-source controls were exercised independently with synthetic pinned source metadata and mocked fetch. The real Docker/browser fixture again captured 141 renderer requests with zero outside destinations. No actual optional publisher feed was added to the installer, and these checks do not replace the deferred installed-app/all-process capture. See `review-repair-1.md`.
