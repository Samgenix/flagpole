# flagpole V2

V1 is in [version.md](version.md). V2 takes the first three items from its "Out of Scope" list. It was written on 2026-12-31 after Samuel asked for V2 to be built; every choice here is proposed until he confirms it.

## Objective

Three additions, each of which ends in something a reader can run or a number they can trace:

1. A portal that people can act from, not only read.
2. Push delivery, measured against the pull model on the same benchmark.
3. A second local store, measured against SQLite.

The V1 rules still hold: every number in the README comes from a file in `bench/results/`, and a measurement that disagrees with the design is reported, not hidden.

## Requirements

### 1. Portal

The status page becomes a portal. Git stays the source of truth for configs.

- **History:** every version of a config, with author, time and value, and what changed against the version before.
- **Audit log:** the existing `GET /v1/audit` in the browser.
- **Rollout actions:** advance, pause and roll back from the page. These are the same writes as the CLI.
- **Emergency override:** change one config's value from the page, with a required reason. It goes through the same validation and the same write path as `flagpole apply`, is marked as an override in the audit log, and the page shows the config as "overridden" until the next `flagpole apply` replaces it.
- **Sign-in:** the person pastes their API token. The page keeps it for the browser tab only and sends it with each write. Reading needs no token, as in V1.
- Keyboard use, visible focus, labels on every control, and a confirmation before any write.

### 2. Push delivery

- The server offers a stream of changes beside the existing feed. An agent started with a flag uses the stream and falls back to polling when the stream breaks.
- Staged rollout, the health gate and the snapshot behave the same in both modes.
- The propagation benchmark runs in both modes at the same fleet sizes, on the same machine, on the same day. The database queries per change and the open connections are measured too.
- Pull stays the default until the numbers are in. The README then says which is faster, by how much, and what push costs.

### 3. Second local store

- A second store behind the agent's storage code, chosen so the build needs no C compiler if one exists that fits.
- A benchmark of both stores: write time for a batch of changes, read time for one key, and whether a second process (the client library) can read while the agent writes.
- SQLite stays the default. If the second store cannot be read from another process the way the clients need, that is the finding, and it is written down.

## Acceptance criteria

- A person can sign in with a token, see a config's history, roll a rollout back and make an override from the browser; each write appears in the audit log with their name.
- A write from the page without a valid token is refused, and the page says so.
- `make test` and CI stay green; `make kind-smoke` passes in pull mode and in push mode.
- `bench/results/` holds the push-against-pull and the store comparison results, and the README tables are copied from them.
- Each new choice is an entry in `DECISIONS.md`, marked proposed.

## Build order

Portal, then push delivery, then the second store. One at a time, because they share files.

## Not in V2

Left for Samuel, because they need an account, spending or a product choice:

- Cloud deployment (Terraform, AWS) and multi-region delivery.
- Single sign-on and fine-grained roles.

Left for later, buildable on a laptop:

- Mutually exclusive experiments and holdout groups.
- Client libraries beyond Go and TypeScript.
- Canary environments and per-developer sandboxes.
- Regression detection from Prometheus metrics.
- Statistical analysis stays statloom's job.
