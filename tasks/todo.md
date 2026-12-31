# flagpole V1 task list

Plan and dependency graph: [`plan.md`](plan.md). Sizes: S is 1–2 files, M is 3–5.

A task is done when its acceptance criteria hold, `make test` passes, and any choice it made is written in `DECISIONS.md`.

## Phase 0: Setup

- [x] **T1: Repository skeleton** (S)
  - Install Go and kind. `git init`, Go module, `Makefile`, Docker Compose with Postgres. Create the public GitHub repository and push.
  - Accept: `make test` runs and passes with zero tests. `docker compose up -d` gives a healthy Postgres. The repository is public with the spec and decisions doc in it.
  - Verify: `make test`; `docker compose ps`.
  - Depends on: none.

## Phase 1: Delivery

- [x] **T2: Config store and change feed** (M)
  - Postgres tables for tenants, configs and immutable versions. Every version takes the next value of one global sequence. `PUT /v1/configs/{tenant}/{key}` writes a version. `GET /v1/changes?tenants=&after=` returns versions after a cursor.
  - Accept: writing a config twice yields two versions. The feed returns only versions after the cursor. A value that fails its schema is rejected with an error naming the field.
  - Verify: `go test ./internal/store/... ./internal/api/...` against a real Postgres.
  - Depends on: T1.

- [x] **T3: Sidecar agent, poll to SQLite** (M) — **STUDY: the poll loop**
  - Agent polls the feed every 10 seconds with jitter, writes configs and its cursor to SQLite in write-ahead-log mode, and serves `/readyz` after the first successful sync.
  - Accept: a change in the store is in the SQLite file within one poll. With the server stopped, the agent keeps running and the file stays readable. A second process can read the file while the agent writes.
  - Verify: `go test ./internal/agent/...`, including a test that stops the server mid-run.
  - Depends on: T2.

- [x] **T4: Go client and demo service** (S)
  - Client library reads the SQLite file, keeps an in-memory cache and refreshes when the file changes. Typed getters take a default. A demo HTTP service returns a greeting taken from a config.
  - Accept: a missing config returns the caller's default. Changing the config changes the demo's response without a restart.
  - Verify: `go test ./client/...`; in Compose, `curl` the demo before and after a change.
  - Depends on: T3.

- [x] **T5: Fleet report and first status panel** (M)
  - Each poll carries the agent's pod ID and cursor; the server keeps the last report per pod. `GET /v1/fleet` lists them. A Next.js page shows every pod and the version it holds, refreshing by itself.
  - Accept: the page lists every running agent. After a change, each pod's row updates within one poll, with no page reload. A pod that stops reporting is shown as stale.
  - Verify: `go test ./internal/api/...`; open the page in the browser during a change.
  - Depends on: T3.

- [x] **T6: Run on kind with the agent as a sidecar** (M)
  - Dockerfiles for server, agent and demo. Manifests for a kind cluster: Postgres, server, status page, and a demo Deployment with the agent as a native sidecar sharing a volume.
  - Accept: `make kind-up` brings everything to Ready. The demo container starts only after its agent is ready. A change reaches every demo pod and shows on the status page.
  - Verify: `make kind-up && make kind-smoke`.
  - Depends on: T4, T5.

### Checkpoint A: a change spreads across a real fleet
- [ ] `make test` passes; `make kind-smoke` passes.
- [ ] Samuel explains the poll loop and the cursor without notes.
- [ ] Review with Samuel before continuing.

- [x] **T7: Config files and `flagpole validate`** (S)
  - YAML layout: one directory per tenant, an `owners` file, one file per config with its schema. The CLI validates a directory. A GitHub Actions workflow runs it on pull requests.
  - Accept: a valid directory exits 0. A wrong type, an unknown field or a missing owners file exits non-zero and names the file and field.
  - Verify: `go test ./cmd/flagpole/...` with good and bad fixture directories.
  - Depends on: T2.

- [x] **T8: `flagpole apply`, ownership and audit log** (M)
  - The CLI submits a validated directory to the server with the caller's API token. The server rejects changes from anyone not in the tenant's owners file, and records every accepted or rejected change.
  - Accept: an owner's change is applied and logged. A non-owner's change is rejected and logged. Applying the same directory twice creates no new versions.
  - Verify: `go test ./internal/control/...`.
  - Depends on: T7.

- [x] **T9: Snapshot preload** (M)
  - A job writes a compressed snapshot per tenant to MinIO on a schedule. On start, the agent loads the snapshot, then catches up from the feed.
  - Accept: with the server stopped, a new pod still becomes Ready from the snapshot and serves its configs. With MinIO also stopped, a restarted agent serves its existing local file.
  - Verify: `go test ./internal/snapshot/... ./internal/agent/...`; `make kind-smoke-outage`.
  - Depends on: T6.

- [x] **T10: Cheap polls** (S)
  - Cache feed responses for a few seconds, keyed by tenant set and cursor. Count database queries per request in a metric.
  - Accept: many agents polling with the same cursor inside the cache window cause one database query. A new version is still delivered within one cache window plus one poll.
  - Verify: `go test ./internal/api/...` asserting the query count.
  - Depends on: T2.

### Checkpoint B: delivery is complete
- [ ] A merged Git change reaches every pod with no restarts.
- [ ] Pods start and serve configs with the backend down.
- [ ] Review with Samuel; decide whether the schedule still holds.

## Phase 2: Flags and experiments

- [x] **T11: Flag evaluation in the Go client** (M) — **STUDY: the bucketing function**
  - A flag has targeting rules and a rollout percentage. The client hashes the flag key and user ID into one of 10,000 buckets. A shared file of test vectors fixes the expected bucket for known inputs.
  - Accept: the same user always gets the same answer. At 10%, close to 10% of 100,000 synthetic users are on. Raising 10% to 20% never turns a user off. All test vectors pass.
  - Verify: `go test ./client/...`.
  - Depends on: T4.

- [x] **T12: TypeScript client and demo service** (M)
  - The same reader, getters and flag evaluation in TypeScript using `node:sqlite`. A second demo service in Node, deployed with the same sidecar.
  - Accept: all shared test vectors pass. On kind, the Go and Node demos report the same answer for the same flag and user.
  - Verify: `npm test` in `client-ts/`; `make kind-smoke`.
  - Depends on: T11, T6.

- [x] **T13: Experiments and the flag panel** (M)
  - An experiment has named variants with weights. Both clients return a variant for a user. The status page gains a panel listing flags and experiments with their current rollout.
  - Accept: variant shares match the weights within 1% over 100,000 users. Both languages agree on every test vector. The panel updates when a flag changes.
  - Verify: `go test ./client/...`; `npm test`; view the panel.
  - Depends on: T12, T5.

### Checkpoint C: flags work in two languages
- [ ] Samuel explains why the hash gives a stable answer with no stored assignment, and what changing the weights does to users.
- [ ] Review with Samuel.

## Phase 3: Staged rollout

- [x] **T14: Staged rollout decided by the server** (M) — **STUDY**
  - A new version starts a rollout at a percentage. The server hashes each pod ID and returns the new version only to pods under the percentage. The CLI can advance, pause and roll back.
  - Accept: at 10%, about 10% of pods hold the new version and the rest hold the old one. Advancing only ever adds pods. A rollback returns every pod to the old version within one poll.
  - Verify: `go test ./internal/control/...`; on kind with 20 demo pods.
  - Depends on: T8, T10 (the cache key gains the rollout bucket).

- [x] **T15: Health gate and automatic rollback** (M) — **STUDY**
  - The agent probes its service container's health endpoint and reports the result with each poll. The server advances a rollout stage by stage while reports stay healthy and rolls back after several failed reports in a row. The status page gains a rollout bar.
  - Accept: a config that makes the demo unhealthy stops at the first stage and rolls back with no human action. A healthy rollout reaches 100%. One failed probe alone does not trigger a rollback.
  - Verify: `go test ./internal/control/...`; `make kind-smoke-badconfig`.
  - Depends on: T14.

### Checkpoint D: a bad change cannot reach the whole fleet
- [ ] The bad-config demo runs end to end on kind, visible on the status page.
- [ ] Review with Samuel; apply the cut order from `plan.md` if behind.

## Phase 4: Exposure pipeline

- [x] **T16: Exposure events to Kafka** (M)
  - When a client assigns a user to an experiment variant for the first time in that process, it sends an event to the agent over localhost. The agent publishes to Kafka. If Kafka is down, the agent drops events after a bounded buffer and counts the drops.
  - Accept: an assignment produces one message with experiment, variant, unit ID and time. A flag check is not slowed by a stopped Kafka.
  - Verify: `go test ./internal/agent/...` against a real Kafka container.
  - Depends on: T13.

- [x] **T17: Consumer to Postgres and the counts panel** (M)
  - A consumer writes exposures to Postgres with a unique key on experiment and unit ID, and commits its Kafka offset only after the write. The status page gains live counts per variant.
  - Accept: delivering the same message twice stores one row. Killing the consumer mid-batch loses no exposures and stores no duplicates. The stored columns match what the spec promises an analysis tool.
  - Verify: `go test ./internal/exposure/...`.
  - Depends on: T16.

### Checkpoint E: all features are in
- [ ] Every V1 acceptance criterion in the spec holds on kind.
- [ ] Review with Samuel.

## Phase 5: Proof

- [x] **T18: Failure tests as one script** (M)
  - A script that, on a fresh kind cluster: stops the backend and checks every service still reads config; kills an agent and checks it recovers; ships a bad config and checks the rollback.
  - Accept: the script exits 0 three times in a row on fresh clusters and prints what it checked.
  - Verify: `make failure-tests`.
  - Depends on: T15, T9.

- [x] **T19: Benchmarks** (M)
  - Scripts that measure: propagation time (p50 and p99) at several fleet sizes; database queries per poll with and without the cache and cursor; pod start time with and without the snapshot. Raw results are saved as JSON and plotted.
  - Accept: each script runs from one command and writes its JSON and chart. Each states the machine and fleet size it ran on.
  - Verify: `make bench`.
  - Depends on: T18.

- [x] **T20: README and publishing** (M)
  - Architecture diagram, a guarantees table, how to run, the measured numbers with links to their scripts, a known-limitations section, a screen recording of the status page, and links to the two Airbnb posts. Publishing the repository needs Samuel's go-ahead.
  - Accept: a stranger can run the project from the README alone. Every number links to the script that produced it. Nothing is claimed that T18 or T19 did not show.
  - Verify: follow the README on a clean clone.
  - Depends on: T19.

### Checkpoint F: complete
- [ ] All V1 acceptance criteria in the spec are met.
- [ ] Samuel can defend each entry in `DECISIONS.md` without notes.
- [ ] Three resume bullets drafted from measured numbers, for the hub session to add.

## Phase 6: V2 (spec in `version-2.md`)

- [x] **T21: Portal reads** (M)
  - Config history with a diff against the version before, and the audit log, in the browser.
  - Accept: both pages show real data from the local stack and refresh without a reload.
  - Verify: `make test`; open the page against `make run`.
  - Depends on: T20.

- [x] **T22: Portal writes** (M)
  - Token sign-in kept for the tab only; advance, pause and roll back; emergency override with a required reason, marked in the audit log and on the page.
  - Accept: each write shows in the audit log under the token's name; a write without a valid token is refused and the page says so; every write asks for confirmation.
  - Verify: `make test`, plus a browser run of each action.
  - Depends on: T21.

### Checkpoint G: portal
- [x] Tests and CI green; the four V1 tables still work.

- [x] **T23: Push delivery** (M)
  - A change stream on the server; an agent flag to use it, with fallback to polling.
  - Accept: staged rollout, health gate and snapshot tests pass in both modes; `make kind-smoke` passes in both.
  - Verify: `make test`, `make kind-smoke`.
  - Depends on: T22.

- [x] **T24: Push against pull, measured** (S)
  - The propagation benchmark in both modes at the same fleet sizes; queries per change and open connections.
  - Accept: JSON and chart in `bench/results/`; README table copied from it.
  - Verify: `make bench`.
  - Depends on: T23.

- [x] **T25: Second local store, measured** (M)
  - A second store behind the agent's storage code; a benchmark of writes, reads and reading from a second process.
  - Accept: JSON in `bench/results/`; README states the result, including a negative one.
  - Verify: `make test`, the benchmark command.
  - Depends on: T24.

### Checkpoint H: V2 complete
- [ ] All V2 acceptance criteria in `version-2.md` are met.
  - Open after T25: `make kind-smoke` and `make kind-smoke-push` last passed before T25 changed the agent's storage code, and could not be run again on 2026-12-31 because Docker could not reach Docker Hub to build the images. Everything else was checked.
- [ ] Samuel has read decisions 15 onward and confirmed or changed each.
