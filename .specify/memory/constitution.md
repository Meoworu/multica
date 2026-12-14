# Multica Constitution

## Core Principles

### I. Preserve Package Boundaries

Keep the dependency direction and platform wiring defined in the repository's `AGENTS.md`.
Reuse shared core and views logic where it preserves existing behavior.

### II. Preserve State and API Contracts

Keep server state in TanStack Query, client state in Zustand, and workspace data scoped
to its workspace. Parse UI-consumed API responses with the repository's lenient schema pattern.

### III. Protect Persistent Data

Follow the repository's transaction, lock order, migration and SQL generation rules.
Scope database tests to their own fixtures.

### IV. Verify Product Behavior

Run the repository checks for the layers changed. Apply the repository's documentation,
localization and evidence requirements to user-facing changes.

## Additional Constraints

Follow the public repository writing rules. Keep changes scoped to the requested behavior.
Preserve existing behavior where the specification does not require a change.

## Development Workflow

Each feature records its scope, acceptance criteria, implementation design and verification
commands. The applicable issue workflow governs approval and handoff.

## Governance

The root and applicable nested `AGENTS.md` files carry the detailed rules. Keep this summary
aligned when they change and cite the applicable rules during planning and review.

**Version** 1.0.0 (initial summary of repository rules, recorded 2026-12-14).
