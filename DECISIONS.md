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

## 17. The client keeps configs in memory and asks SQLite once a second whether the file changed

- **Status:** proposed (chosen while building T4; Samuel to confirm).
- **Options:** read the file in every getter; watch the file with a library; compare the file's modified time; or ask SQLite for its change counter on a timer. For the getters: return an error, or return a default the caller supplies.
- **Choice:** the client loads every config into a map when it opens. Once a second it reads `PRAGMA data_version`, a number SQLite changes when another connection commits, and reloads the whole table when that number has moved. Getters take a tenant, a key and a default; a config that is missing or of another type returns the default. Opening fails if the file does not exist.
- **Why:** a getter is on the request path, so it must not touch the disk. The change counter needs no new dependency and is correct in write-ahead-log mode, where writes land in the `-wal` file and the main file's modified time does not move. The table is small, so reloading all of it is simpler than working out what changed.
- **Tradeoff:** a change reaches the service up to one second after it reaches the file. A getter asked for the wrong type gives the default without saying so. The client depends on the agent having created the file first, which the sidecar start order guarantees in a pod.
- **Interview answer:** "Reading a config is a map lookup. A background loop asks SQLite one cheap question a second, and only reloads when the agent has written something."

## 18. An agent's poll is also its report, and the server keeps the last one per pod in memory

- **Status:** proposed (chosen while building T5; Samuel to confirm).
- **Options:** a separate report request after each poll, or the pod's name on the poll itself. Keep the reports in Postgres or in the server's memory. For freshness: let the server assume a pod holds what it was just sent, wait for the pod's next poll, or have the agent poll again at once after storing a change.
- **Choice:** the agent adds its pod name to the feed request; the cursor it already sends is the version it holds, and the server notes when the request arrived. Reports live in a map in the server. A pod is shown as stale after 30 seconds without a poll (three missed polls) and dropped after 10 minutes. After a sync that stored new versions, the agent polls once more straight away.
- **Why:** no extra request per poll and no database write per poll. A poll states the cursor the pod held before it, so without the immediate second poll the server would learn about a new version a whole interval late. Assuming the pod holds what it was sent would be wrong whenever its local write fails. The server judges staleness by its own clock, so a browser's clock does not matter.
- **Tradeoff:** the list is lost when the server restarts and fills again within one poll. It is only correct with one server replica. Each change costs every pod one extra request. The 30 seconds and 10 minutes are judgements, not measurements. The report does not carry the agent's last error; a pod that cannot write its file shows up only as a version that stops moving.
- **Interview answer:** "The poll already says who is asking and what they have, so I recorded that. I report what a pod confirmed, not what I sent it, because those differ exactly when something is broken."

## 19. The status page reads through its own route and shows the raw version

- **Status:** proposed (chosen while building T5; Samuel to confirm).
- **Options:** let the browser call the Go server directly, which needs cross-origin headers there; or have the page call a route in the Next.js app that calls the server. Show each pod as "up to date" or "behind", or show the version number it holds.
- **Choice:** the browser asks the page's own `/api/fleet` route every 2 seconds, and that route asks the server. The table shows each pod's version number, when it last polled, and "live" or "stale" in words.
- **Why:** the browser only ever talks to the origin that served the page, and the server's address stays a setting of the web app. A pod's cursor moves only for the tenants it subscribes to, so comparing it with the newest version overall would call a healthy pod "behind".
- **Tradeoff:** one more hop for each refresh. A reader has to compare version numbers by eye to see that a change has finished spreading; the one-line summary above the table counts pods per version to help.
- **Interview answer:** "I showed the fact the system knows, the version each pod holds, and did not derive a status I could get wrong."

## 20. On Kubernetes: one image recipe, the same user in both containers, and a startup probe that holds the service back

- **Status:** proposed (chosen while building T6; Samuel to confirm).
- **Options:** a Dockerfile per Go program, or one built with an argument. Gate the service container on the agent's readiness probe or on its startup probe. Make the server wait for the database, or let it exit and be restarted.
- **Choice:** one Dockerfile builds server, agent and demo, chosen by a build argument; the status page has its own. The final image has no shell and runs as user 65532, and the pod sets that user for both containers. The agent is an init container with `restartPolicy: Always`, with a startup probe on `/readyz`. The server exits if Postgres is not reachable and Kubernetes starts it again. Its readiness probe is a real feed request.
- **Why:** three Dockerfiles would differ in one word. SQLite in write-ahead-log mode needs the reader to create a small file beside the database, so both containers must be the same user; in a running pod the three SQLite files were all owned by 65532. For a sidecar of this kind Kubernetes waits for the startup probe before starting the other containers, so that is the probe that enforces "agent first". The smoke test proves it: a pod whose agent has no server to sync from still had its demo container waiting 10 seconds later.
- **Tradeoff:** the spec says "a Dockerfile per service" and this is one file for three. An image without a shell cannot be opened for debugging. The server restarted 3 times on the first deploy while Postgres came up. No pod has CPU or memory limits, and the cluster's Postgres loses its data with its pod.
- **Interview answer:** "The sidecar shares a file with the service, so they share a user ID, and Kubernetes will not start the service until the agent has synced once. I tested that by giving an agent nothing to sync from."

## 21. Config files: one YAML file per config, checked by the same code as the server

- **Status:** proposed (chosen while building T7; Samuel to confirm).
- **Options:** one file per tenant holding every config, or one file per config. Validate in the command with its own rules, or with the server's validator. Stop at the first problem, or report all of them. Parse YAML with a library, or accept JSON files and need none.
- **Choice:** a tenant is a directory. `owners.yaml` lists its owners; every other file is one config named `<key>.yaml`, holding `schema` and `value`. The command converts the YAML to JSON and runs the validator that used to live in the server, now in `internal/schema` and used by both. Tenant, key and owner names are lower-case letters, digits, `-` and `_`, at most 63 characters. A key in a file that the format does not have, a file that is not `.yaml`, and a missing or empty owners list are all errors. Every problem is printed, one per line, starting with the file's path. YAML is read with `go.yaml.in/yaml/v3`, the project's third direct dependency, after the Postgres and SQLite drivers.
- **Why:** one file per config keeps a pull request's diff to the config that changed, and two people changing two configs do not conflict. One validator means a file that passes in CI cannot fail at the server for a schema reason. A name rule keeps names safe in a URL, a file name and the feed's comma-separated tenant list. Printing every problem saves a round trip through CI for each one. The Go standard library has no YAML parser.
- **Tradeoff:** a tenant with hundreds of configs is hundreds of small files. YAML turns some unquoted text into other types (`value: 250` is a number, `value: "250"` a string), which the schema check catches only when the types differ. A config whose value is `null` cannot be written. Removing a file does not remove the config: versions are never deleted.
- **Interview answer:** "CI and the server run the same validation function, so 'passed review' and 'accepted by the server' cannot drift apart."

## 22. One write path: a whole tenant per request, with the owners kept by the server

- **Status:** proposed (chosen while building T8; Samuel to confirm).
- **Options:** keep the single-config `PUT` and add a token to it, or replace it with one request that carries a tenant's whole directory. Trust the owners file sent with a change, or check against owners the server already holds. Decide "nothing changed" in the command or in the server. Log every request, or only changes.
- **Choice:** `flagpole apply` sends each tenant directory as one `PUT /v1/tenants/{tenant}` holding its owners and all its configs. The old unauthenticated `PUT /v1/configs/...` is removed, so this is the only way to write. The server validates everything again, then in one transaction: checks that the caller is among the owners it has stored, stores the submitted owners list, and writes a new version only for configs whose schema or value differs from the latest version (compared as `jsonb`, so key order and spacing do not count). A tenant with no stored owners belongs to the people its first owners list names, and the caller must be one of them. The audit log gets one row per accepted change, committed in the same transaction, and one per rejected request from a known person. An apply that changes nothing is not logged. A request with no valid token goes to the server's log, not the audit table.
- **Why:** checking against the submitted owners file would let anyone add their own name and apply in the same request; the test does exactly that. One request per tenant means a directory is applied completely or not at all, and the idempotency rule lives in one place, behind the same lock that orders versions. Logging no-op applies would add a row for every merge that touched another tenant. An audit row needs a person, and a table that anyone without a token can fill is a way to flood the database.
- **Tradeoff:** anyone with a token can claim a tenant name that nobody owns yet. An owner can remove every other owner. Deleting a config file does not delete the config. The audit detail is text, not structured columns. The workflow does not run `apply` on merge, because no server is reachable from GitHub; applying is a local command until there is a deployed server.
- **Interview answer:** "The server decides ownership from what it stored before the request, never from what the request claims. The audit row commits in the same transaction as the change, so there is no change without a record."

## 23. A token is a name plus a random secret, stored as a SHA-256 hash

- **Status:** proposed (chosen while building T8; Samuel to confirm).
- **Options:** store tokens as they are, hashed with a slow password hash (bcrypt), or hashed with SHA-256. Find the person by scanning every token, or put the person's name in the token. Pass the token to the command as a flag or through the environment.
- **Choice:** a token is `<person>.<64 hex characters>`: the name, then 32 bytes from the operating system's random source. `server -new-token <person>` prints it once and stores only the SHA-256 hash, replacing the person's earlier token. To check a request the server looks up the hash by the name in the token and compares it with the hash of what was sent, using a constant-time comparison. The author of a change is the person the token belongs to; the request body has no author field. The command reads the token from `FLAGPOLE_TOKEN`. Neither side logs it.
- **Why:** a copy of the database must not hand out working tokens, so only a hash is kept. A slow hash exists to protect short human passwords from guessing; 32 random bytes cannot be guessed, so a fast hash is enough and a check stays cheap. The name in the token makes the lookup one indexed read. A constant-time comparison does not reveal, through how long it takes, how much of a guess was right. A flag would leave the token in shell history and the process list.
- **Tradeoff:** creating a token needs access to the database, and there is no expiry and no way to list or revoke tokens except by issuing a new one. One token per person. Tokens travel over plain HTTP on this machine and in the local cluster; anything beyond that needs TLS in front of the server. Nothing limits how often a client may try. Reads of the feed and the fleet list still need no token.
- **Interview answer:** "The server stores a hash, so a leaked database is not a leaked credential. I used SHA-256 and not bcrypt because the secret is 256 random bits, not a password a person chose."

## 24. Snapshots: one gzip file per tenant with the cursor inside, read by agents without credentials

- **Status:** proposed (chosen while building T9; Samuel to confirm).
- **Options:** a separate snapshot job, or a loop inside the server. Which cursor a snapshot carries: the newest version of that tenant, or of all tenants. How agents read: with S3 credentials and an S3 library, or a plain HTTP GET from a bucket that allows anonymous downloads. When an agent is ready: only after a sync with the server, or as soon as its file holds configs.
- **Choice:** the server runs a loop that, every minute (`-snapshot-every`; 10 seconds in the kind cluster), reads the latest version of every config and the newest sequence number in one SQL statement, and writes `<tenant>.json.gz` to the bucket `flagpole`, replacing the previous file. The server creates the bucket and sets a policy that allows downloads without credentials; only the server holds the key that can write. The agent takes `-snapshots=<URL of the bucket>`. At start: a file left by an earlier run is used as it is; a new, empty file is filled from the snapshots of all its tenants, or from none if any one is missing. Either way the agent is then ready before it has reached the server, and its first poll asks for what came after the snapshot's cursor (the oldest one, when the tenants' files differ). With no file and no snapshot it waits for the server, as before. This extends decision 16: ready now means "the file holds configs to serve", not "one sync has succeeded".
- **Why:** rows and cursor from one statement describe the same instant, so the feed can continue from that cursor without a gap; decision 12 already guarantees versions commit in order. The newest number of all tenants is the right cursor because the feed's cursor is global. A loop in the server is one fewer thing to deploy, and a failed round is logged and retried, so the object store being down never stops the server. The feed is already readable without credentials inside the cluster, so giving every pod an S3 key to read the same data would add a secret to distribute and protect nothing. It also keeps the S3 library out of the agent, whose size is paid once per pod. Loading all tenants or none means a service never starts with part of its configs.
- **Tradeoff:** a pod that starts during an outage serves values up to one snapshot interval old, and says so only in `/status`. Anyone who can reach the object store can read every tenant's configs. Every round rewrites every tenant's file whether or not it changed. A pod whose tenant has no snapshot yet cannot start during an outage. An agent restarted with an existing file and a longer tenant list would miss the new tenant's older versions; in a pod this cannot happen, because a new tenant list means a new pod with a new file. Only one server replica should run the loop.
- **Interview answer:** "A snapshot is the state at one cursor, so the agent loads it and then asks the feed for everything after that cursor. That is what lets a pod start with the control plane down and still converge when it returns."

## 25. The object store is Chainguard's build of MinIO, pinned by digest

- **Status:** proposed (chosen while building T9; Samuel to confirm).
- **Options:** MinIO's own image, as the spec assumes; another publisher's build of MinIO; or a different S3-compatible server (SeaweedFS, Garage, RustFS).
- **Choice:** `cgr.dev/chainguard/minio`, pinned by its digest in `docker-compose.yml` and `k8s/minio.yaml`. It reports itself as MinIO `RELEASE.2026-12-21`. The server talks to it through the S3 API with the `minio-go` client; agents use plain HTTP.
- **Why:** on 2026-12-31, `docker pull minio/minio` answered that the repository does not exist and `quay.io/minio/minio` had no such image, so the image the spec names can no longer be downloaded. Chainguard is a known publisher that builds from source, the image can be pulled without an account, and it is still MinIO, so the spec's wording holds. Pinning the digest means every machine and CI run the same bytes.
- **Tradeoff:** the project depends on one company continuing to serve that digest without an account; if it disappears, `make up` fails on a machine that has not pulled it before. The image has no shell, so Compose cannot run a health check inside it. Nothing in the code is specific to MinIO except the bucket policy call, so moving to another S3-compatible store is one image line and a check that it honours that policy.
- **Interview answer:** "The store sits behind the S3 API on purpose. When the upstream image was withdrawn I changed one line, not the design."

## 26. Feed answers are cached for 2 seconds, and the driver counts every query

- **Status:** proposed (chosen while building T10; Samuel to confirm).
- **Options:** for the cache: none, a cache in the server's memory, or a shared cache such as Redis. For requests that arrive together and all miss: let each query the database, or make them wait for the first. For counting queries: a counter added by hand next to each query, or one hook in the database driver.
- **Choice:** the server keeps the encoded answer to a feed request in a map for 2 seconds (`-feed-cache`; 0 turns it off). The key is the sorted tenant list and the cursor. One lock is held while a miss asks the database, so requests that arrive together wait and then reuse the first one's answer. Errors are not cached, and expired entries are dropped on each miss. A cache hit still records the pod's report for the fleet list. The store registers itself as the driver's tracer and counts every SQL statement sent; `GET /metrics` prints that count, the number of feed requests and the number of cache hits, in the Prometheus text format.
- **Why:** the pods of a deployment subscribe to the same tenants and, between changes, hold the same cursor, so they ask the same question. With the cache, one tenant set at one cursor costs at most one query per window however many pods poll; the test sends 50 polls at once and counts 1 query with the cache and 50 without. The cursor is what makes this work: it turns "what do I need?" into a question that is identical across pods. Holding the lock during the query is the simplest way to stop 50 simultaneous misses becoming 50 queries. Counting in the driver cannot miss a query added later. A process-local map needs no new service; the server is a single replica anyway (decision 18).
- **Tradeoff:** a new version can reach a pod up to one window later than before: at most one cache window plus one poll. Agents spread their polls with jitter, so in a running fleet only the polls that land inside the same 2 seconds share a query; the saving grows with fleet size and is not "one query per fleet". The single lock means a slow query for one tenant set delays polls for the others. With several server replicas each would keep its own cache. The 2 seconds is a judgement, not a measurement; T19 measures it. The query counter includes the statements of writes and snapshots, so "queries per poll" from `/metrics` is exact only while nothing else is using the database.
- **Interview answer:** "Every agent with the same tenants and cursor asks the same question, so I answer it once per two seconds. I traded two seconds of delivery delay for a database load that stops growing with the fleet."

## 27. A unit's bucket is the first four bytes of SHA-256 of the flag's name and the unit ID, modulo 10,000

- **Status:** proposed (chosen while building T11; Samuel to confirm).
- **Options:** a short non-cryptographic hash written by hand in both languages (FNV-1a, 32 bits); MurmurHash3, which neither standard library has; SHA-256, which both have. What to hash: the flag key and unit, or the tenant as well.
- **Choice:** `bucket = uint32(first 4 bytes of SHA-256("<tenant>/<key>:<unit>"), high byte first) % 10000`. The text is hashed as UTF-8. The function is `bucket` in `client/flag.go`. `testvectors/vectors.json` fixes the bucket for known inputs, including non-ASCII unit IDs, and each one can be checked with `shasum`.
- **Why:** FNV-1a was tried first, because it is five lines in any language. It spread one flag's users evenly, but it tied flags to each other: of the users on at 10% in `checkout/exp_39`, 0.4% were also on in `checkout/exp_40`, where 10% is expected. Two flags with similar names would then test on related groups of users. `TestTwoFlagsPickDifferentUsers` fails with FNV-1a and passes with SHA-256. SHA-256 is in Go's and Node's standard libraries, so neither side carries hand-written bit arithmetic that could differ, and JavaScript's lack of 64-bit integers never comes up. The tenant is in the text so that two tenants with a flag of the same name do not pick the same users. A name cannot contain `:` (`schema.CheckName`), so two different pairs never make the same text. This is not a use of SHA-256 for security: nothing is secret and nothing is signed. It is used only because its output is evenly spread and its definition is the same everywhere. A user who knows the flag's name can work out their own bucket, and a service that lets users choose their own ID lets them choose their bucket; a flag is not access control, and anything that must be enforced needs a real permission check.
- **Tradeoff:** a check costs one SHA-256 of a short text: 56 ns in Go on the laptop this was built on (`go test -bench Bucket ./client/`), slower than FNV-1a. 2^32 is not a multiple of 10,000, so buckets 0 to 7,295 are each 1 part in 429,496 more likely than the rest. The hash, the text layout and the byte order can never change once a flag is live, because every user's bucket would move. Units with an empty ID all share one bucket.
- **Interview answer:** "The bucket is a pure function of the flag name and the user ID, so every pod and both languages agree without storing anything. I started with FNV-1a, measured that it correlated flags with similar names, and moved to SHA-256, which both standard libraries have."

## 28. A flag is a config of type `flag`: a rollout percentage, and ordered rules that match one attribute against a list

- **Status:** proposed (chosen while building T11; Samuel to confirm).
- **Options:** for the shape: a separate kind of file and table for flags, or a new schema type on the existing config. For rules: a small expression language (`country == "NG" && plan != "free"`), a list of conditions with operators, or one attribute matched against a list of values. For the rollout: a fraction, a percentage, or a number of buckets.
- **Choice:** a flag is an ordinary config whose schema is `type: flag`. Its value is `rollout` (a percentage from 0 to 100) and optional `rules`, each `{attribute, in: [values], on: true|false}`. The client checks the rules in order and the first one whose attribute the caller gave, with a value in the list, decides the flag. With no match, the flag is on when `bucket < rollout × 100`. Values are compared as exact text. `client.Flag(tenant, key, unit, attributes, default)` returns the default when the config is missing or is not a flag. The validator in `internal/schema` rejects a rollout outside 0 to 100, an unknown field, and a rule with a missing part.
- **Why:** as a config, a flag gets versions, owners, the audit log, the feed, snapshots and the agent's file without any new code; only the validator and the clients know the type. One attribute against a list covers the two uses a rollout needs, an allow-list ("staff and these countries first") and a block-list ("never for this plan", `on: false`), and it is a few lines to write identically in two languages. An expression language would need a parser in each language and its own test vectors. `bucket < rollout × 100` means a rollout owns the buckets from 0 up, so raising it only adds users; a test checks that nobody on at 10% is off at 20%.
- **Tradeoff:** a rule cannot combine two attributes, compare numbers or match a prefix; attribute values must be text. Rules do not have their own percentage. A flag is on or off; a flag with other values is an experiment (T13). The smallest step is 0.01%. Lowering a rollout turns off the users in the highest buckets, always the same ones. The percentage is multiplied by 100 as a floating-point number in both languages; the vector file has cases on the boundary (4.33% and 4.34% around bucket 433). The flag's JSON is decoded on every check, as the other getters do.
- **Interview answer:** "A flag is just a config with a known shape, so delivery, ownership and audit came for free. Rules are deliberately one attribute against a list: enough for allow-lists and block-lists, and small enough to keep two languages identical."

## 29. The TypeScript client is plain Node: built-in SQLite and SHA-256, no dependencies, no build step

- **Status:** proposed (chosen while building T12; Samuel to confirm).
- **Options:** for SQLite: the `better-sqlite3` package (a native module compiled at install time), or Node's built-in `node:sqlite`, which `plan.md` already names. For TypeScript: compile to JavaScript with `tsc` and ship the output, or let Node run the `.ts` files itself by removing the types. Where the Node demo lives: its own package, or a folder inside the client's. How the tests get a SQLite file to read.
- **Choice:** `client-ts/` is one package with no runtime dependencies. `src/client.ts` opens the agent's file read-only with `node:sqlite`, keeps every value in a `Map`, and once a second asks `PRAGMA data_version` whether to load again, exactly as the Go client does (decision 17). `src/flag.ts` holds `bucket` and the rule check, written to match `client/flag.go` line for line. Node 24 or newer runs the files as they are; `tsc --noEmit` only checks the types, and `erasableSyntaxOnly` in `tsconfig.json` refuses TypeScript features that would need real compiling. `npm test` is the type check and then `node --test`; `make test` and CI run it. The demo is `client-ts/demo/server.ts`, and its image is the Node base image plus those files, with no `npm install`. Both test suites read `testvectors/vectors.json`. The TypeScript tests create their SQLite file with the table definitions read out of `internal/agent/sqlite.go`, so they cannot drift from the tables the agent creates.
- **Why:** a native module needs a compiler or a matching prebuilt binary for every platform and Node version, which is the kind of build problem a config client must never cause a service team. With nothing to install, the client cannot break on a dependency update and the image has nothing to audit. Without a build step there is no compiled copy to fall out of date with its source. SHA-256 from `node:crypto` and from Go's `crypto/sha256` are the same standard, so the two `bucket` functions agree by construction and the vector file proves it, including IDs with accents, Japanese text and an emoji, where a wrong text encoding would show.
- **Tradeoff:** the client needs Node 24 or newer and does not run in a browser, Deno or Bun as written. `node:sqlite` is synchronous: a reload reads the whole table on the main thread, once per change to the file. The package is not published to npm; a service would copy the folder or install it by path. The two clients differ in small ways: this one decodes each value once per load and `json()` returns the decoded value, while the Go client decodes on each call and `JSON()` returns raw bytes; a number beyond 2^53 loses precision here. The TypeScript unit tests write their own file; a file written by the real agent is read by the Node demo only in `make kind-smoke`.
- **Interview answer:** "Both clients are thin: read one SQLite table, keep a map, hash for flags. I used what Node ships with so the TypeScript client has zero dependencies, and one shared file of test cases keeps it identical to the Go one."

## 30. An experiment's variants share out the 10,000 buckets in listed order, so a weight change moves only the users between the old and new boundaries

- **Status:** proposed (chosen while building T13; Samuel to confirm).
- **Options:** for the shape: variants as a map from name to weight, or as an ordered list. For assignment: consecutive bucket ranges in listed order; a second hash per variant with the highest score winning (rendezvous hashing), which moves the fewest users on any change; or storing each user's first assignment. For weights: fractions, percentages, or bucket counts.
- **Choice:** an experiment is a config whose schema is `type: experiment`, with `variants`, a list of `{name, weight}` where the weights are percentages that add up to exactly 100. Each variant owns `round(weight × 100)` buckets, in the order listed: at 50/50 the first owns buckets 0 to 4,999 and the second 5,000 to 9,999. A unit's bucket is the same `bucket(<tenant>/<key>, unit)` as for a flag (decision 27), so two experiments split users independently. `Variant(tenant, key, unit, default)` in Go and `variant(...)` in TypeScript return the default when the config is missing or is not an experiment. The validator rejects duplicate or badly formed names, a weight outside 0 to 100, and weights that do not cover exactly 10,000 buckets.
- **Why:** a list, because the order decides who gets what and JSON objects have no order (Postgres stores them with their keys sorted). Ranges are a loop and a comparison, easy to write identically twice and easy to explain; rendezvous hashing would be better for experiments with many variants that change often, which is not what a student project needs to prove. Bucket counts are whole numbers, so both languages add integers and cannot disagree through floating-point rounding; `33.3 × 100` is 3329.9999999999995 in both, and rounding makes it 3330. Requiring exactly 100 means every bucket has an owner and nobody falls through to the default by accident. Storing assignments would need a write and a lookup on the request path, which decision 8 rules out.
- **Tradeoff:** changing weights reassigns users. From 50/50 to 60/40, the users in buckets 5,000 to 5,999 move from the second variant to the first, about 10% of all users (10,285 of 100,000 in the test), and nobody else moves. With three or more variants, changing an early weight shifts every later boundary, so more users move than the weight change itself. Reordering the list or renaming a variant reassigns users too. A user who moves has seen both variants, which muddies an experiment's results: weights should be set before an experiment starts, and a changed experiment is better given a new key. Nothing here stops an owner from changing them; that is a rule for people, or a check to add later. There is no traffic allocation (an experiment covers all users), no targeting rules on experiments, and no mutual exclusion between experiments (V2 in the spec). Exposure events are T16.
- **Interview answer:** "Each variant owns a slice of the 10,000 buckets, so assignment is one hash and a loop. Changing weights moves a boundary, and only the users between the old and new boundary change variant. That is why you fix weights before an experiment starts."

## 31. The flag panel shows what the server has stored, not what each pod has evaluated

- **Status:** proposed (chosen while building T13; Samuel to confirm).
- **Options:** have every agent report the flags in its file and show a per-pod view; have the page ask a demo service; or have the server list the latest version of each flag and experiment from Postgres.
- **Choice:** `GET /v1/flags` on the server returns the latest version of every config whose schema type is `flag` or `experiment`, read from Postgres on each request. The page polls it every 2 seconds through its own route `/api/flags`, as it does the fleet list (decision 19), and shows each one's rollout, rules or weights in words, the version that set it, when, and who applied it. Both tables use one small polling hook.
- **Why:** the fleet table already says which version each pod holds, and a flag's state is fully decided by its config version. So "pod X applies this flag state" is the same statement as "pod X's version has reached the flag's version"; the panel says so in its note, and no second reporting path is needed. Reading Postgres keeps the answer correct across server restarts, unlike the in-memory fleet list.
- **Tradeoff:** the panel does not show how many users are actually on; that needs exposure counts (T16 and T17). Each open page causes one query every 2 seconds that reads the latest version of every config (marked `shortcut:` in `internal/store/store.go`); it is not behind the feed cache. A pod's cursor only moves for its own tenants, so comparing versions by eye works for the demo's single tenant and gets harder with many. The endpoint needs no token, like the feed and the fleet list, so anyone who can reach the server can read every flag's rules.
- **Interview answer:** "A flag's state is a pure function of its config version, and the page already shows each pod's version. So the flag panel only needs the server's view, and the two tables together tell you which pods apply it."

## 32. A pod's bucket comes from its name, a rollout step takes a number from the version sequence, and the feed decides per pod after the cache

- **Status:** proposed (chosen while building T14; Samuel to confirm).
- **Options:** what to hash: the pod's name alone, or the name together with the config being rolled out. How a pod that joins a stage late learns of a version its cursor has already passed: keep such pods' cursors from moving; send every pod the full state of every rollout at each poll; or give each rollout step its own number in the sequence the cursor already follows. Where the stage is applied: in the cache key, as decision 7 expected, or after the cache. What a stage of 1% means with seven pods: zero pods, or at least one.
- **Choice:** `fleet.Bucket(pod)` is the first four bytes of SHA-256 of the pod's name, modulo 10,000, the calculation decision 27 uses for users. A rollout is one row in `rollouts` beside its version, with a state, a stage and `buckets`, the threshold: a pod is in the stage when its bucket is below it. Every change to that row (start, advance, pause, finish, roll back) sets `step_seq` to the next value of `version_seq`, under the lock of decision 12. `store.Changes` returns the versions after the cursor and the versions whose rollout has stepped after it; that answer is the same for every pod at that cursor and is what the cache keeps. `forPod` in `internal/api/api.go` then picks, for each request, what this pod gets: a version that was never staged or whose rollout is done, for everyone; a version being rolled out, only below the threshold; a rolled-back version, for nobody. A pod's cursor moves only past what it was given. A stage is widened to reach the live pod with the lowest bucket (`stageBuckets` in `internal/control/rollout.go`), and the widened threshold is stored. A snapshot leaves out a version that is still rolling out and stops its cursor just before it.
- **Why:** hashing only the name means the same pods go first for every config, so one apply that changes three configs gives its first pods all three and never a mix. The step number is what makes the cursor still enough: a pod outside the stage has often moved its cursor past the version (a later change to another config took it there), and "versions after my cursor" alone would never show it that version again; a step with a newer number does. Deciding after the cache keeps one database query for all pods at a cursor, and one pod cannot be handed another pod's answer, because no finished answer is ever stored. A key that held the pod's side of the threshold would need the thresholds before the lookup, which is the query the cache exists to avoid. Storing the threshold makes "is this pod in the stage" a function of the pod's name and one row: a pod that is in stays in, whatever joins or leaves the fleet. A stage with nobody in it would test nothing and, once T15 exists, would pass its health check with no evidence.
- **Tradeoff:** decision 7 said the cache would be keyed by rollout bucket; it is not, and each poll now encodes its own JSON where before it reused cached bytes. A step re-sends the version to the pods that already have it (they ignore it, and poll once more). The feed query can no longer use only the index on the sequence number (marked `shortcut:`). The same pods are always first, until a deploy gives them new names. With few pods the stages are coarse: in the test with five pods the first stage is one pod, which is 20% and not 1%. Among 1,000 simulated pods the stages held 5, 89, 511 and 1,000 (`go test -v -run TestEachStage ./internal/control/`); the count follows the hash and is only close to the percentage. The lowest-bucket rule looks at the pods alive when the step is taken; if that pod then dies, the stage is empty until the next step. The Version column of the fleet table is now a position in the change sequence, which a rollout step also moves.
- **Interview answer:** "The server keeps one row per rollout and hashes the pod's name against a threshold in it. Each step of the rollout takes a number from the same sequence as config versions, so the cursor an agent already sends is enough to tell it about a stage it has just joined. I cache the database's answer and decide per pod after the cache, so pods share a query but never an answer."

## 33. A change to an existing config is staged by default, a rollback is a new version that copies the old one, and one config has one rollout at a time

- **Status:** proposed (chosen while building T14; Samuel to confirm).
- **Options:** which changes are staged: all, none unless asked, or all unless the caller opts out. How to roll back: tell the pods in the stage to go back to an older version number; keep a "current version" pointer per config and move it; or write a new version with the old content. What to do with a second change to a config that is still rolling out: queue it, replace the first, or refuse it. What a paused rollout does.
- **Choice:** the stages are 1%, 10%, 50% and 100% (`control.Stages`), the spec's example. `flagpole apply` starts a rollout at the first stage for every config it changes that already has a version; `-immediate` (`"immediate": true` in the request) sends the change to every pod at once. A config's first version is never staged. `flagpole advance <tenant> <key>` moves to the next stage, and from 100% ends the rollout as done; `pause` keeps the stage; `rollback` ends it as rolled back. Each is `POST /v1/tenants/{tenant}/configs/{key}/{action}`, needs an owner's token, is one transaction, and is written to the audit log with its path. A rollback inserts a new version that copies the schema and value of the version being returned to, and that version goes to every pod at once. `rollback -to <version>` does the same for any earlier version of the config, with or without a rollout in progress: this is the spec's manual rollback. A change to a config whose rollout is in progress is refused with 409; applying the same content again is still "unchanged". Advancing a paused rollout resumes it. A step is written only if the rollout row is as the caller read it, so two advances sent together move one stage.
- **Why:** the spec's workflow is "rolls it out to a few pods first", so that is the default, and the opt-out exists because an urgent fix and the propagation benchmark (T19) both need one. A first version has nothing to protect and nothing to go back to. Copying forward keeps two rules that the rest of the system already relies on: versions are immutable and only ever added, and an agent only ever replaces a config with a higher sequence number. So the agent, the snapshot, the flag panel and the feed needed no notion of "going back", and the history shows both the change and its undoing with who did each. A pointer would have had to be respected by every query that reads "the latest version". A rollback is immediate because it restores a value the pods ran before, and it is the thing wanted in a hurry. Two rollouts of one config would need an order between them, and rolling back the first would silently undo the second; refusing is the only choice that cannot surprise.
- **Tradeoff:** after a rollback the pods hold the old value under a new version number, so "returned to the old version" means its content, not its number. The Git file still holds the rolled-back value, and the next `apply` of that directory starts the same rollout again until the file is reverted too. Anyone who owns the tenant can skip the stages with `-immediate`; that is a rule for people, with the audit log as the record. A new config (for example a new flag at 100%) reaches every pod with no stage. Each config changed by one apply has its own rollout and is advanced by itself. Sequence numbers now have gaps where steps took them: in the CLI test, the version after version 3 is version 6. Nothing advances a rollout by itself until T15, and there is no command that resumes a paused rollout without also advancing it. The owner check for these three actions is a read before the write, not inside its transaction as for `apply`.
- **Interview answer:** "Rollback is a roll-forward: a new version with the old content. That kept versions immutable and let agents keep their one rule, newer number wins, so undoing a change needed no new delivery path. It is also why manual rollback to any version and undoing a rollout are the same line of code."

## 34. The agent probes its service and the answer rides on the poll; three reports in a row decide, and they are counted from the moment a pod's cursor changes

- **Status:** proposed (chosen while building T15; Samuel to confirm).
- **Options:** who checks health: the server calls every pod, Kubernetes readiness is read from the cluster API, or the agent in the pod asks its own service. How the answer reaches the server: a separate report request, or a field on the poll the agent already makes. What counts as enough: one report, a number in a row, or a share of reports over a time window. What an agent that probes nothing counts as.
- **Choice:** the agent takes `-health <URL>`, asks that URL before each poll (2 second limit, healthy means status 200) and adds `healthy=true` or `healthy=false` to the poll. The server keeps two counts per pod in the in-memory fleet list (`fleet.Report`): healthy reports in a row and failed reports in a row. Both start from 0 when the pod's cursor changes. `control.HealthReports = 3` is the number that decides in either direction. A poll without the field counts as healthy. The demo services answer `/healthz` with 503 when their greeting is the empty string.
- **Why:** the agent sits next to the service and already talks to the server every 10 seconds, so the probe needs no new connection, no address book of pods on the server and no access to the Kubernetes API, and it works the same outside Kubernetes. Sending it on the poll ties two facts together in one request: "I hold this cursor" and "with it my service is healthy". Counting from the cursor change is what makes the counts about the new version: a pod gets a rollout's version, its cursor moves to the rollout's step, and only reports after that are counted, for every stage again because each step moves the cursor. Three in a row means one slow answer does nothing (the task's rule), and with a 10 second poll a stage is judged on at least 20 seconds of the service running the new version.
- **Tradeoff:** the health endpoint is the only signal, so a config that breaks the service in a way its endpoint does not notice passes, and so does one that breaks it after more than a stage's 20 to 30 seconds. An agent without `-health` always counts as healthy, so its rollouts advance on time alone. The first report after a new version can be made before the client has re-read the file (it checks once a second), so one of the three healthy reports may describe the old value. Any other change to a tenant the pod subscribes to also moves its cursor and starts the counts again, which can delay a decision by up to three polls. The counts live in one server's memory: a server restart starts them again, and more than one server replica would each see part of the reports (the same limit as the fleet list, decision 18).
- **Interview answer:** "The sidecar already polls every ten seconds, so I put the health bit on that request. The server then knows, per pod, which version it holds and whether its service is healthy with it, and I count reports in a row since the pod's cursor last moved, so the count is always about the version being rolled out."

## 35. The health gate is a loop in the server that makes the same two writes a person makes, and a paused rollout is left for a person

- **Status:** proposed (chosen while building T15; Samuel to confirm).
- **Options:** where the decision runs: inside the feed handler on every poll, in a separate process, or in a loop in the server. What it writes: its own kind of state change, or the existing advance and rollback. How fast to advance: on health alone, or with a minimum time per stage as well. What to do with a paused rollout. Who the audit log names.
- **Choice:** `control.RunGate` runs in the server every 2 seconds (`-gate-every`, 0 turns it off). For each rollout in progress it reads the live pods of the tenant and decides in `judge`: any pod in the stage that holds the version and has 3 failed reports in a row means roll back; an active rollout where every pod in the stage holds the version and has 3 healthy reports in a row means advance, and from 100% end as done; anything else means wait. It calls the same `advance` and `store.Rollback` that the HTTP actions call, as the person `health-gate` with the audit path `gate`. A paused rollout is never advanced but is still rolled back. A stage with no live pod in it waits.
- **Why:** the gate keeps no state. Rollouts are rows, reports are the fleet list, and each look starts from those, so a restarted server carries on. Reusing the two writes means the automatic rollback is exactly the manual one (a new version that copies the old, for every pod at its next poll, decision 33) and the optimistic check in `Step` already settles a race between the gate and a person: one wins, the other is refused and the gate looks again. Keeping the decision out of the feed handler keeps the poll path read-only and cheap, and keeps "what does each pod get" (api) apart from "should the rollout move" (control). Pause means a person has taken over the pace, so the gate only keeps the safety half. Requiring every pod in the stage, not most, is the smallest rule and the cautious one.
- **Tradeoff:** one unhealthy pod in the stage rolls the change back even when the config is not the cause, and one pod in the stage that never proves healthy holds the rollout where it is; both err on the side of not spreading a change. A pod that stops polling goes stale after 30 seconds and is then left out, so a config that kills the agent itself is not seen as a failure; if it was the only pod in the stage the rollout waits. The stage has no minimum time beyond the three reports. In a small fleet the first stage is one pod (decision 32), so the gate's verdict rests on one service. The rolled-back value is still in the Git file, so the next `apply` of that directory starts the same rollout again until the file is fixed (decision 33).
- **Interview answer:** "The gate is a small loop with no memory of its own: read the rollouts in progress, read what the pods last reported, and make the same advance or rollback write a person would make. Because it is the same write, an automatic rollback and a manual one cannot behave differently."
