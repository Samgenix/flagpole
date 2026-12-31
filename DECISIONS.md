# Engineering decisions

One entry per design choice: the options, the choice, why, the tradeoff, and how to defend it in an interview. Newest at the bottom.

- **Status "decided"** means Samuel confirmed it.
- **Status "proposed"** means he has not confirmed it yet.
- **"Follows Airbnb"** means the Sitar posts describe making the same choice. Anything else is this project's own call.

## 1. What to build: the flag and assignment half of experimentation

- **Status:** decided by Samuel, 2026-12-17.
- **Options:** (a) an experimentation analysis platform like statloom; (b) a config, flag and experiment-assignment platform; (c) the dispatch build only.
- **Choice:** (b), with dispatch as a second project.
- **Why:** every product engineer uses feature flags, so interviewers recognise it from their own work. Statloom lists flag management and assignment as out of scope, so this complements it instead of copying it.
- **Tradeoff:** no statistics in this project. Results analysis is left to a tool like statloom.
- **Interview answer:** "An experiment has two halves: deciding who sees what, and analysing what happened. I built the first half and made its output a table the second half can read."

## 2. Language: Go for the backend and agent, TypeScript for the status page and second client

- **Status:** decided by Samuel, 2026-12-28.
- **Options:** Go, Java (Airbnb's agent is Java), Python.
- **Choice:** Go services and agent; Next.js status page; client libraries in Go and TypeScript.
- **Why:** a sidecar runs in every pod, so its memory cost is multiplied by the fleet. A Go binary is small and starts fast. Two client languages are what make the sidecar design worth defending.
- **Tradeoff:** differs from the source, where the agent was rewritten in Java to match the company's main language.
- **Interview answer:** "Airbnb chose Java because their engineers know it. I had no such constraint, and a sidecar's footprint is paid once per pod, so I chose the smaller runtime."

## 3. Sidecar agent, not a library inside the service

- **Status:** decided by Samuel, 2026-12-29. Follows Airbnb.
- **Options:** (a) sync logic inside each client library; (b) a separate sidecar container per pod.
- **Choice:** (b).
- **Why:** the syncing, retry and storage logic is written once, and each language only needs a thin reader. Agent logs and resource use stay separate from the service's.
- **Tradeoff:** one more container per pod, which costs memory and CPU across the fleet.
- **Interview answer:** "With two languages, a library means writing the hard part twice. The sidecar costs memory per pod; I measured that cost and put it in the README."

## 4. Delivery: agents pull every 10 seconds

- **Status:** decided by Samuel, 2026-12-29. Follows Airbnb.
- **Options:** (a) pull on a timer; (b) the server pushes over a long-lived stream.
- **Choice:** (a), with jitter, a short server-side response cache and a cursor so each poll is cheap.
- **Why:** the server stays stateless and holds no connection per pod. Config changes are made by people, so a few seconds of delay is fine.
- **Tradeoff:** changes take up to one poll interval to arrive, and idle polls are wasted work. Push is a V2 item so the two can be measured.
- **Interview answer:** "Push is faster but the server must track every connection. For changes made by hand, ten seconds is acceptable, so I kept the server stateless and made each poll cheap."

## 5. Local store: SQLite in write-ahead-log mode on a shared volume

- **Status:** decided by Samuel, 2026-12-29. Follows Airbnb.
- **Options:** SQLite, RocksDB, a plain JSON file.
- **Choice:** SQLite.
- **Why:** it has maintained bindings in both client languages, and write-ahead-log mode lets the service read while the agent writes. It is one file with nothing to tune.
- **Tradeoff:** slower reads than RocksDB. The in-memory cache in the client hides most of that.
- **Interview answer:** "I needed two languages to read one file safely while a third process writes it. SQLite does that out of the box; RocksDB would be faster and harder to run."

## 6. Startup: snapshot from object storage first, then catch up

- **Status:** decided by Samuel, 2026-12-29. Follows Airbnb.
- **Options:** (a) fetch everything from the backend at start; (b) load a snapshot, then fetch only the changes since.
- **Choice:** (b). The service container starts only after the agent reports ready.
- **Why:** pods can start while the backend is down, and a large deploy does not hit the backend with thousands of full fetches at once.
- **Tradeoff:** a snapshot service and an object store to run, and a pod that starts during an outage runs on values up to one snapshot interval old.
- **Interview answer:** "A config system that blocks deploys when it is down makes every outage worse. Snapshots separate starting a pod from the backend being healthy."

## 7. Staged rollout decided on the server, by hashing the pod ID

- **Status:** decided by Samuel, 2026-12-29. The Airbnb posts describe staged rollouts by pod percentage; this mechanism is flagpole's own design.
- **Options:** (a) the agent decides whether it is in the first 1%; (b) the server decides which version each pod gets.
- **Choice:** (b). The agent sends its pod ID; the server hashes it and returns the new version to pods under the current percentage.
- **Why:** rollout state lives in one place, so pausing or rolling back is one write. The same pods stay in the early group as the percentage grows.
- **Tradeoff:** the response cache must be keyed by rollout bucket, not shared by all pods.
- **Interview answer:** "If agents decided, a rollback would need every agent to hear about it. With the server deciding, the next poll fixes every pod."

## 8. Flags are evaluated in the client, with a deterministic hash

- **Status:** decided by Samuel, 2026-12-29. Not covered by the Airbnb posts; flagpole's own design.
- **Options:** (a) ask a central service which variant a user gets; (b) evaluate locally from the synced rules.
- **Choice:** (b). The variant is chosen by hashing the experiment key and user ID into a bucket.
- **Why:** a flag check happens on the request path, often many times per request, so it cannot be a network call. Hashing needs no stored assignment and gives the same answer in every pod.
- **Tradeoff:** the Go and TypeScript libraries must implement the hash identically, which needs a shared test-vector file. Changing an experiment's weights moves some users between variants.
- **Interview answer:** "A flag check must be as cheap as reading a variable. Hashing gives a stable answer with no lookup, and a shared test file keeps both languages in agreement."

## 9. Kafka for exposure events only

- **Status:** decided by Samuel, 2026-12-29. Flagpole's own design.
- **Options:** write exposures straight to PostgreSQL, or publish them to Kafka and consume into PostgreSQL.
- **Choice:** Kafka, with a consumer that stores each (experiment, user) pair once.
- **Why:** exposures are high-volume and can be lost briefly without harm, while configs are low-volume and must be correct. A database slowdown must not slow a product request, so the two paths are kept apart.
- **Tradeoff:** another system to run. Delivery is at least once, so the consumer has to remove duplicates.
- **Interview answer:** "Config delivery and exposure logging have opposite needs, so they get different transports. The unique key in the table makes duplicate delivery harmless."

## 10. Git is the only way to change a config in V1; the browser is read-only

- **Status:** decided by Samuel, 2026-12-28. Airbnb has both a Git flow and a portal with an emergency override; V1 builds the Git flow only.
- **Options:** a portal-only system, a Git-only system, or both.
- **Choice:** changes go through pull requests, CI and the CLI. A read-only status page shows the live state. The editing portal and its emergency override are V2.
- **Why:** pull requests already give review, history and required approvers. A portal is ordinary web work that Samuel has already done elsewhere, so it teaches the least and is the safest part to defer.
- **Tradeoff:** no fast path during an incident: an urgent change still waits for CI. The README will say so.
- **Interview answer:** "I reused the review process engineers already trust. The missing piece is an emergency path that skips CI and is always logged; Airbnb has one, and it is my first V2 item."

## 11. Build order: delivery first, a live status page from the first milestone

- **Status:** decided by Samuel, 2026-12-28.
- **Options:** (a) build every backend piece, then a UI at the end; (b) build the full portal early; (c) a small read-only status page from the start that grows with each milestone.
- **Choice:** (c). Order: data plane and agent, clients with assignment, staged rollout, exposure pipeline, then failure tests and benchmarks.
- **Why:** every other piece depends on delivery, so it goes first. Samuel wants to watch the system work while it is built, and a page that shows pods picking up a change makes each milestone checkable by eye. It also becomes the demo recording.
- **Tradeoff:** a few hours of UI work at each step that a logs-only build would skip. The benchmarks come last, so the resume numbers arrive late.
- **Interview answer:** "I ordered the work by dependency and made each step visible, so at any point I had something running that I could show."

## 12. Config writes run one at a time, so the cursor never skips a version

- **Status:** decided by Samuel, 2026-12-29. Found while building T2.
- **Options:** (a) let writers run in parallel and accept that the feed can miss a version; (b) take a table lock in every write, so versions commit in sequence order; (c) have readers ignore versions newer than the oldest transaction still open.
- **Choice:** (b). Each write takes `LOCK TABLE versions IN EXCLUSIVE MODE` before it draws its version number. Reads are not blocked.
- **Why:** a Postgres sequence hands out numbers in order, but transactions can commit out of order. A writer holding number 5 can be overtaken by one that commits 6; an agent whose cursor is then 6 never sees 5. The concurrency test failed 8 of 8 runs without the lock and passes with it.
- **Tradeoff:** config writes are serial. That is acceptable because writes are made by people and are rare, while reads happen on every poll. Option (c) keeps writes parallel but is harder to explain and test.
- **Interview answer:** "A sequence orders the numbers, not the commits. I serialised writes, which are rare, so that the cursor readers depend on is always safe."

## 13. A small built-in schema format, not JSON Schema

- **Status:** decided by Samuel, 2026-12-29. Found while building T2.
- **Options:** real JSON Schema through a library, or a small format checked with the standard library.
- **Choice:** a schema is a type (`boolean`, `number`, `string` or `json`) and, for `json`, an optional flat list of field names and types. A value with a missing, unknown or wrong-typed field is rejected with an error that names the field.
- **Why:** the spec asks for typed configs and a clear error. That takes under 100 lines and no dependency.
- **Tradeoff:** no nesting, ranges or allowed-value lists. A config that needs those cannot be fully checked in V1.
- **Interview answer:** "I built the validation the spec needed and stopped. JSON Schema is the upgrade path if configs become nested."

## 14. A failed poll is retried at the normal rate, with no backoff

- **Status:** decided by Samuel, 2026-12-31, while writing the poll loop.
- **Options:** wait longer after each failure (backoff), or keep polling at the usual interval.
- **Choice:** keep the usual interval. A failed sync is logged and tried again at the next tick.
- **Why:** the retry rate is already the normal poll rate, so an outage adds no load. Longer waits would only delay recovery after the server returns.
- **Tradeoff:** if the server is failing because it is overloaded, the fleet does not ease off. Jitter spreads the load but does not reduce it.
- **Interview answer:** "Backoff protects a server from retry storms. My retries are no more frequent than normal traffic, so backoff would cost recovery time and buy nothing."

## 15. Each wait is the interval moved by up to 10% either way

- **Status:** proposed (chosen while building T3; Samuel to confirm).
- **Options:** no jitter, a small symmetric jitter, or a fully random wait between zero and the interval.
- **Choice:** a wait is 90% to 110% of the interval.
- **Why:** the pods of a deployment start together. Without jitter every agent would hit the server in the same instant on every tick. A small spread breaks that up and keeps the delay close to 10 seconds.
- **Tradeoff:** 10% is a judgement, not a measured value. Agents that start together drift apart over several ticks, not at once.
- **Interview answer:** "Jitter stops a fleet from polling in step. I kept it small so the delivery delay stays predictable."

## 16. The local file holds only the latest value of each config, and the agent stays ready during an outage

- **Status:** proposed (chosen while building T3; Samuel to confirm).
- **Options:** keep history locally or only the latest value; report not-ready when the server is unreachable or stay ready.
- **Choice:** one row per config with its latest value, plus one row for the cursor. Once the first sync succeeds the agent reports ready for good.
- **Why:** a service only ever asks "what is the value now"; history lives in PostgreSQL. If readiness dropped during a server outage, Kubernetes would take healthy pods out of service for a problem they can ride out on their last known values.
- **Tradeoff:** a pod can serve stale values for as long as the server is down, and nothing local shows how a value changed over time.
- **Interview answer:** "The data plane must not depend on the control plane being up. Stale config is better than no service."
