# flagpole

A dynamic config, feature flag and experiment assignment platform. A team changes how a running service behaves by merging a YAML file: turn a feature on for 5% of users, raise a timeout during an incident, or split users between two variants of a page. The change is checked, sent to a few pods first, and taken back by itself if those pods get unhealthy. No service is redeployed or restarted.

It is for product teams who want to change behaviour without a deploy, and for the platform engineer who has to make that safe. Services read configs from a file in their own pod, so they keep working when the platform's backend is down.

This is a student project: a rebuild, at laptop scale, of ideas from two Airbnb Engineering posts about Sitar, their dynamic configuration platform (see [Background](#background)). It is not affiliated with Airbnb, and every number below was measured here, on one laptop.

![The portal, signed in: the fleet, and a paused rollout with its Advance and Roll back buttons](docs/status-page.png)

## How it works

```mermaid
flowchart LR
    dev["Engineer<br/>YAML file in Git"] -->|pull request| ci["CI<br/>flagpole validate"]
    ci -->|"flagpole apply<br/>(API token)"| server

    subgraph backend["Backend"]
        server["flagpole server<br/>owners, stages, health gate, audit log<br/>change feed: cursor + 2 s cache"]
        pg[("Postgres<br/>every version, rollouts,<br/>audit log, exposures")]
        minio[("MinIO<br/>one snapshot per tenant")]
        kafka[["Kafka<br/>exposure events"]]
        server <--> pg
        server -->|"writes snapshots"| minio
        kafka -->|"consumer stores each<br/>(experiment, user) once"| server
    end

    subgraph pod["Every service pod"]
        agent["agent (sidecar)"]
        file[("SQLite file<br/>on a shared volume")]
        svc["service + client library<br/>(Go or TypeScript)"]
        agent -->|writes| file
        file -->|"read into memory,<br/>checked once a second"| svc
        svc -.->|"exposure events<br/>(localhost)"| agent
    end

    agent -->|"poll every 10 s:<br/>cursor, pod name, health"| server
    server -.->|"with -stream: a line<br/>when something changed"| agent
    minio -.->|"snapshot, when the pod starts"| agent
    agent -.->|publish| kafka
    page["Portal<br/>(reads; owners' changes<br/>with their token)"] -->|"every 2 s"| server
```

1. **A change is a file.** Configs are YAML files, one directory per tenant ([`configs/`](configs/)). `flagpole validate` checks them in CI; `flagpole apply` sends a tenant's directory to the server with the caller's API token. The server validates again, checks the caller is one of the tenant's owners, stores a new immutable version in Postgres and writes the audit log, all in one transaction.
2. **Agents pull.** Each pod runs an agent beside its service. Every 10 seconds (moved by up to 10% either way) it asks the server "what changed after cursor N?" and writes the answer to a SQLite file that the service container can read. The same request tells the server which pod is asking, which version it holds and whether its service is healthy. An agent started with `-stream` (push mode, off by default) also keeps one HTTP response from the server open; a line on it says "something changed", and the agent asks at once instead of at its next turn. It still polls, so nothing depends on the stream staying up.
3. **Services read a file, not the network.** The Go and TypeScript client libraries keep the file's contents in memory and decide flags and experiment variants locally, by hashing the flag name and the user ID into one of 10,000 buckets. The same user gets the same answer in every pod and in both languages.
4. **A change goes out in stages.** A change to an existing config reaches 1% of the pods first, then 10%, 50% and 100%. The server decides which pods by hashing the pod's name. A health gate moves the rollout on while the pods that have the change report healthy, and rolls it back when one of them reports unhealthy three times in a row.
5. **Pods start from a snapshot.** The server writes each tenant's current configs to MinIO. A new pod's agent fills its empty file from there before its first poll, so pods can start while the server is down.
6. **Exposures are counted once.** When a client first assigns a user to an experiment variant it tells its agent, which publishes the event to Kafka. A consumer stores each (experiment, user) pair once in Postgres, however often the event arrives.

Each of these choices, with the alternatives and what it costs, is in [DECISIONS.md](DECISIONS.md). The specification is [version.md](version.md).

## What is guaranteed, and what proves it

Every row names a test in this repository that fails if the guarantee is broken. "kind" tests run on a local Kubernetes cluster; the others run with `make test`.

| Guarantee | How | Proof |
|---|---|---|
| A running service keeps reading its configs while the server and the object store are down | The service reads a local file; a failed poll changes nothing in it and the agent stays ready | `make failure-tests`, check 1 ([script](scripts/failure-tests.sh)); `TestRunSurvivesServerOutageAndRecovers` |
| A service does not notice its agent crashing | The service never talks to the agent to read a config; Kubernetes restarts the agent, which carries on from the same file | `make failure-tests`, check 2 (SIGKILL, service asked several times a second); `TestARestartedAgentServesItsFileWithEverythingDown` |
| A new pod starts while the server is down | Its agent loads the tenant's snapshot from the object store | `make failure-tests`, check 3; `make kind-smoke`, step 8; `TestANewAgentStartsFromTheSnapshotWhileTheServerIsDown` |
| A service container never starts without configs | The agent is a native sidecar with a startup probe; Kubernetes starts the service only after the agent's file holds configs | `make kind-smoke`, step 1; `TestWithNoSnapshotAndNoServerTheAgentIsNotReady` |
| A change reaches every subscribed pod with no restart | Agents poll with a cursor; the client library reloads when the file changes | `make kind-smoke`, step 2; `TestGreetingFlagAndExperimentChangeWithoutARestart` |
| With `-stream`, staged rollout, the health gate, the snapshot start and readiness during an outage behave as they do without it | The stream carries no versions: it only makes the agent poll sooner, so the same feed decides what each pod gets, and the poll is still the health report | `make test` runs the agent, rollout and gate tests a second time with every agent streaming; `TestWithTheStreamEachStepReachesOnlyThePodsInItsStage`, `TestWhenTheStreamBreaksTheAgentPollsAndTriesTheStreamAgain`; `make kind-smoke-push` |
| No pod ever misses a version | Writes run one at a time, so no version number becomes visible below a cursor already handed out | `TestConcurrentWritersNothingMissedNothingRepeated` |
| An invalid config never reaches the pods | The command-line tool rejects it in CI, and the server validates every request again | `TestValidateRejects`, `TestAnInvalidConfigRejectsTheWholeRequest`; the "Validate the config files" step in [CI](.github/workflows/ci.yml) |
| Only a tenant's owners can change its configs | A token identifies a person; the server checks that person against the owners it has stored, inside the write's transaction | `TestANonOwnersChangeIsRejectedAndLogged`; `make kind-smoke`, step 2 |
| Every accepted change, and every rejected one from a known person, is in the audit log | The audit row is written in the same transaction as the change | `TestAnOwnersChangeIsAppliedAndLogged`, `TestANonOwnersChangeIsRejectedAndLogged` |
| A change from the portal needs the same token and the same ownership as one from the command line, and is in the audit log under that person's name | The page sends the pasted token with each write through its own routes to the server's write endpoints; it has no access of its own | `make kind-smoke`, step 7 (through the page's routes); `TestAnOverrideIsRefused`, `TestOnlyAnOwnerMayAdvancePauseOrRollBack` |
| An emergency override is checked like any change, and the config stays marked as overridden until Git says the same or replaces it | It goes through the same validation and the same `Apply` transaction as `flagpole apply`; the mark is one column that every later version and every apply of the config resets | `TestAnOverrideReachesEveryPodAtOnceAndIsMarkedUntilTheNextApply`, `TestAnApplyThatAgreesWithAnOverrideRemovesTheMarkWithoutANewVersion` |
| A config that makes a service unhealthy stops at the first stage and is rolled back, with nobody typing anything | Agents report their service's health with each poll; the health gate rolls back after three failed reports in a row | `make failure-tests`, check 4 ([script](scripts/kind-smoke-badconfig.sh)); `TestABadConfigStopsAtTheFirstStageAndIsRolledBack` |
| The Go and TypeScript clients give the same user the same flag answer and variant | Both hash the same bytes the same way; one file of expected results is checked by both | [`testvectors/`](testvectors/README.md), `TestSharedVectors`, `TestSharedVariantVectors`, `client-ts/test`; `make kind-smoke`, step 4 |
| Each (experiment, user) pair is stored once, however often its event is delivered | The table's primary key refuses a second row; the consumer commits its Kafka offset only after the write | `TestStoppingTheConsumerMidStreamLosesNothingAndStoresNoDuplicates` (20,000 messages, 10,000 users, consumer stopped mid-stream); `make kind-smoke`, step 5 |

`make failure-tests` was run three times in a row, each on a new cluster, on 2026-12-31. All three exited 0: [run 1](bench/results/failure-tests-run-1.log), [run 2](bench/results/failure-tests-run-2.log), [run 3](bench/results/failure-tests-run-3.log).

## Run it

You need [Docker](https://docs.docker.com/get-docker/) with about 3 GB of memory free, [Go](https://go.dev/dl/) 1.27 or newer, [kind](https://kind.sigs.k8s.io/docs/user/quick-start/#installation), [kubectl](https://kubernetes.io/docs/tasks/tools/), `make`, and for the TypeScript tests [Node.js](https://nodejs.org) 24 or newer. Nothing else: no accounts, no cloud, no secrets to set.

```bash
git clone https://github.com/Samgenix/flagpole.git
```

```bash
cd flagpole
```

Create a one-node Kubernetes cluster named `flagpole` and deploy everything to it: Postgres, MinIO, Kafka, the server, the portal, five pods of a Go demo service and two of a Node one, each with the agent as a sidecar. The first run downloads images and takes several minutes.

```bash
make kind-up
```

Open the portal at <http://127.0.0.1:13000>, keep it visible, and run the smoke test. It applies a change and checks that every pod serves it, checks that the Go and Node services agree on a flag and an experiment, stores exposures, applies a change in stages and rolls it back, makes an emergency override through the portal's routes with and without a token, and starts a new pod with the server scaled to zero. The rows on the page move as it runs.

```bash
make kind-smoke
```

The same test with every agent in push mode. It restarts the demo pods with `-stream`, checks that the server holds one stream per pod, that a change arrives in a few seconds and not within one poll, and that the streams come back after the server was gone, then puts the cluster back in pull mode.

```bash
make kind-smoke-push
```

Then watch the health gate. A healthy change walks through the stages by itself; an empty greeting, which the demo service reports as unhealthy, stops at the first stage and is rolled back. About three minutes.

```bash
make kind-smoke-badconfig
```

Delete the cluster when you are done:

```bash
make kind-down
```

The unit and integration tests need only Docker, Go and Node. They start Postgres, MinIO and Kafka with Docker Compose and run the Go and TypeScript tests against them:

```bash
make test
```

The failure tests and the benchmarks create and delete clusters of their own (`flagpole-failure` and `flagpole-bench`), so they can run while the first cluster is up. On a machine with less than about 3 GB of Docker memory free, run them with the first cluster deleted.

```bash
make failure-tests
```

```bash
make bench
```

`make failure-tests` takes about nine minutes and `make bench` about two and a half hours. To run each part by hand on your own machine without Kubernetes (the server, an agent, the clients, a staged rollout, the exposure pipeline), follow [docs/walkthrough.md](docs/walkthrough.md).

## The portal

The page at <http://127.0.0.1:13000> shows the fleet, the rollouts, the flags, the exposure counts, every config, and the audit log, and refreshes every 2 seconds. Reading needs no token, except the audit log, which the server gives only to a person with one. To change something, paste an API token under "Sign in". After the smoke test the `demo` tenant is owned by a person named `kind-smoke`; this prints a new token for that name:

```bash
kubectl --context kind-flagpole -n flagpole exec deploy/server -- /app -new-token kind-smoke
```

Signed in as an owner of the tenant you can:

- **Advance, pause or roll back** a rollout in progress, from its row in the Rollouts table. These are the same requests the `flagpole` command sends.
- **Read a config's history**: "Show" in the Configs table lists every version with its author, time, value and what it changed against the version before, and whether it went out in stages or was withdrawn. "Roll back to this" makes any earlier version current again.
- **Override a config in an emergency**: a new value and a required reason. The server checks the value against the config's schema and writes it through the same code as `flagpole apply`, to every pod at once. The audit log records it as an `override` with the reason, and the page marks the config as overridden until the next `flagpole apply` of its tenant. Git stays the source of truth: if the file in Git still has the old value, that apply puts the old value back.

![The Configs table with a flag marked as overridden, and that flag's history with what each version changed](docs/portal-configs.png)

Every change asks for confirmation first and then shows the server's answer, including its reason when it refuses: no token, not an owner, a value the schema rejects, or a rollout of that config already in progress. The token is kept in the browser tab's session storage only, never in a cookie or a URL, and is gone when the tab closes. The choices behind this are decisions 42 to 44 in [DECISIONS.md](DECISIONS.md).

## Measured results

Everything in this section was measured on 2026-12-31 on one laptop: Apple M5, 10 cores, 16 GB memory, Docker 29.7.2, 10 CPUs with 7.75 GB of memory shared by every container on the machine (other projects' containers were running too), and a one-node kind cluster inside it. The demo services are small. These are measurements of this setup, not predictions for a larger one.

Each number is in a JSON file that a script in this repository wrote, with every raw sample and the method in words. `make bench` runs them all; [`bench/results/summary.md`](bench/results/summary.md) is the full set of tables, written by the same program.

### How long a change takes to reach every pod

![Time for a change to reach every pod: median and p99 at 5, 10 and 25 pods](bench/results/propagation.svg)

| Pods in the fleet | Changes timed | Fastest | Median (p50) | p90 | p99 | Slowest |
|---:|---:|---:|---:|---:|---:|---:|
| 5 | 40 | 6.98 s | 9.43 s | 10.86 s | 11.59 s | 11.59 s |
| 10 | 40 | 7.29 s | 9.65 s | 11.18 s | 12.18 s | 12.18 s |
| 25 | 40 | 8.55 s | 10.99 s | 11.86 s | 12.82 s | 12.82 s |

Script: [`bench/propagation.go`](bench/propagation.go) (`go run ./bench propagation`). Data: [`propagation.json`](bench/results/propagation.json).

- The clock runs from the server accepting the change until the agent in every pod has written it to its file and reported the new version. A service notices the changed file up to 1 second later; that second is not in these numbers.
- Agents poll every 10 seconds and the server caches feed answers for 2 seconds, so the slowest pod sets the time and it sits near one poll interval. This is what a pull model costs.
- With 40 changes per size the 99th percentile is simply the slowest change.
- 25 pods is the largest fleet measured. The benchmark stops growing the fleet when Docker would be left with less than 1,500 MB of memory: it did not go to 50 pods: the Docker VM had 1644 MB of memory available, 25 more pods were expected to take about 625 MB, and the benchmark keeps 1500 MB free.
- This is the second run. In the first, the medians were 8.61 s, 9.34 s and 10.81 s, and one of the 40 changes at 25 pods took 39.01 s; the cause was not found. That run then went on to 50 pods and Docker stopped answering. What is left of it is in [`propagation-attempt-1.log`](bench/results/propagation-attempt-1.log).

### Push against pull

The same benchmark, run again on the same day in both modes: all three sizes with agents that only poll, then all three with every agent started with `-stream`.

![Median time for a change to reach every pod, pull and push, at 5, 10 and 25 pods](bench/results/push-vs-pull.svg)

| Pods in the fleet | Mode | Changes timed | Fastest | Median (p50) | p90 | Slowest | Median from sending | Slowest from sending |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 5 | pull | 40 | 5.84 s | 8.91 s | 10.90 s | 11.61 s | 8.92 s | 11.63 s |
| 10 | pull | 40 | 5.61 s | 9.26 s | 10.59 s | 12.12 s | 9.27 s | 12.13 s |
| 25 | pull | 40 | 6.96 s | 10.61 s | 11.54 s | 12.18 s | 10.62 s | 12.20 s |
| 5 | push | 40 | 0.01 s | 0.03 s | 0.05 s | 0.45 s | 0.04 s | 0.56 s |
| 10 | push | 40 | 0.01 s | 0.03 s | 0.05 s | 0.07 s | 0.04 s | 0.07 s |
| 25 | push | 40 | 0.03 s | 0.19 s | 2.91 s | 24.95 s | 0.24 s | 32.69 s |

What each mode costs the server:

| Pods in the fleet | Mode | Streams open | TCP connections open | SQL statements, idle minute | Feed requests, idle minute | SQL statements per change | Feed requests per change |
|---:|---|---:|---:|---:|---:|---:|---:|
| 5 | pull | 0 | 6 | 67 | 58 | 13.6 | 5 |
| 10 | pull | 0 | 11 | 75 | 90 | 13.8 | 10 |
| 25 | pull | 0 | 26 | 78 | 179 | 15.4 | 24.2 |
| 5 | push | 5 | 11 | 62 | 60 | 12.4 | 7.2 |
| 10 | push | 10 | 21 | 70 | 90 | 11 | 14.2 |
| 25 | push | 25 | 51 | 70 | 181 | 10.6 | 34.8 |

Script: [`bench/propagation.go`](bench/propagation.go) (`go run ./bench propagation -sizes 5,10,25 -modes pull,push -costs -every 10ms -out push-vs-pull.json`). Data: [`push-vs-pull.json`](bench/results/push-vs-pull.json); the run's log is [`push-vs-pull.log`](bench/results/push-vs-pull.log).

- **Push is faster at the median, by a lot: 0.03 s against 8.91 s and 9.26 s at 5 and 10 pods, and 0.19 s against 10.61 s at 25.** What it costs is one more open connection per pod (the stream, beside the connection the polls reuse) and about 40% more feed requests per change. It saves no idle work: a streaming agent still polls every 10 seconds, because that poll is its health report, so the idle minute is the same in both modes. SQL statements per change are a little lower with push, because the pods woken together share one query.
- **At 25 pods push was not reliably fast.** 14 of the 40 changes took longer than 0.3 s, 4 longer than 3 s, and the slowest 24.95 s, which is worse than the slowest pull change (12.18 s). In those changes the server itself was slow: it took up to 7.7 s just to store the change, and the agents' logs show feed requests giving up after their 5-second limit. A pod whose request fails waits a whole poll interval before it asks again, and in push mode every pod asks in the same instant, so one slow moment on the server delays the whole fleet where polling would have delayed a pod or two.
- A second run of push at 25 pods ([`push-25-repeat.json`](bench/results/push-25-repeat.json)) had the same median, 0.20 s, with a p90 of 1.49 s and a slowest change of 4.72 s. During it the kind node's one-minute load average was between 18 and 127 on 10 CPUs ([`push-25-repeat-node-load.log`](bench/results/push-25-repeat-node-load.log)). The machine was at its limit at this size, as it was in V1. With the cluster taken away, the same stream code wakes 100 agents in one process and each change reaches all of them within the 5 seconds the test allows (`TestAHundredAgentsWokenAtOnceAllGetTheChange`). So the long tail is most likely the overloaded node, but that was not proven: there is no pull run with the load recorded to compare, and no larger machine to repeat it on.
- The clock starts when the server's answer to the change arrives, as in V1. In push mode a pod can have the change before that, so "from sending" starts the clock just before the change is sent; the truth is between the two. The fleet list is read every 10 ms here (100 ms in V1), so 0.01 s is the smallest time this can show.
- Costs are read from the server's `/metrics` over one minute without a change and one minute with five. The SQL counts include the health gate and the snapshot writer, and the feed requests include Kubernetes' own readiness probe of the server (one every 2 seconds); these are the same in both modes. One of the TCP connections is the benchmark's.
- The portal was scaled to zero for this run to leave its memory to the fleet, and the pull medians are 0.4 to 0.5 s lower than in the V1 table above; the fleet list being read ten times as often accounts for at most 0.1 s of that.
- Pull is still the default. `make bench` now runs this as a fourth step; here it was run by hand, alone, on a cluster made by the same `make kind-up`.

### SQLite against a second local store

The agent's storage code now has a second store behind it: [Pebble](https://github.com/cockroachdb/pebble), a key-value store written in Go of the same kind as RocksDB, started with `-store pebble`. It was added to be measured, not deployed. Each cell is the median, with the fastest and the slowest in brackets; the store holds 10,000 configs.

| Store | Apply 1 version | Apply 100 versions | Load 10,000 versions into a new store | Batches timed |
|---|---:|---:|---:|---|
| sqlite | 0.07 ms (0.06 to 0.11) | 1.66 ms (1.58 to 5.56) | 102.67 ms (101.22 to 108.08) | 200, 50, 10 |
| sqlite, full fsync | 3.26 ms (2.58 to 6.15) | 4.99 ms (3.51 to 11.04) | 107.68 ms (104.75 to 112.94) | 200, 50, 10 |
| pebble | 3.96 ms (1.91 to 6.21) | 3.97 ms (2.85 to 11.92) | 17.10 ms (15.53 to 26.37) | 200, 50, 10 |

| Store | Read one config, store open | Open the store and read one config | Size after the load | Size after all writes | A second process can read while the agent writes |
|---|---:|---:|---:|---:|---|
| sqlite | 8.0 µs (7.3 to 47.2) | 0.43 ms (0.39 to 0.68) | 1,716 KB | 1,716 KB | yes; it sees a write 11 µs (7 to 78) later |
| sqlite, full fsync | 14.6 µs (8.5 to 155.2) | 0.45 ms (0.39 to 0.66) | 1,716 KB | 1,716 KB | yes; it sees a write 12 µs (0 to 240) later |
| pebble | 3.4 µs (0.8 to 82.0) | 20.52 ms (18.95 to 43.30) | 1,552 KB | 918 KB | no: opening it failed with "resource temporarily unavailable" |

Script: [`bench/stores.go`](bench/stores.go) (`go run ./bench stores`, about 15 seconds, needs nothing running). Data: [`stores.json`](bench/results/stores.json). `make bench` runs it as a fifth step; here it was run by itself.

- **Pebble cannot be the store here, whatever its speed.** flagpole's services read the store from their own process while the agent writes it. SQLite allows that: a second process saw each write a median of 11 µs after it was made. Pebble locks its directory for one process, and the reader was refused even when it asked for read-only access. `TestASecondProcessCannotOpenPebbleWhileTheAgentHasIt` checks the same thing on every test run. To use Pebble, services would have to ask the agent for their configs over the network inside the pod, and then a service that starts while its agent is down has nothing to read; today it has the file.
- **Where Pebble is faster, it does not matter here.** It read one config in 3.4 µs against 8.0 µs, and loaded 10,000 configs into a new store in 17 ms against 103 ms. But a service never reads the store on a request (the client library keeps the configs in memory), and an agent writes a handful of versions per poll and one large batch in its life, when the pod starts.
- **Where Pebble is slower:** opening the store and reading one config took 20.5 ms against 0.43 ms.
- **Single writes are a tie once both stores sync the same way.** The row "sqlite" is the store as the agent opens it: 0.07 ms per version. Pebble took 3.96 ms. Most of that gap is this laptop, not the stores: on macOS Pebble's sync asks the disk to flush and SQLite's default sync does not. With SQLite told to do the same (`PRAGMA fullfsync`, the row "sqlite, full fsync") it took 3.26 ms. On Linux, where the pods run, this difference between the two is not expected, and was not measured.
- Cold reads here are cold for the process only: the operating system still had the files in memory. Pebble's size after the load is mostly its write-ahead log, which it had not yet turned into a table file; SQLite's size did not change because the later writes changed existing configs.
- There is no chart: the times span three orders of magnitude and the bar charts in this repository have a linear axis.

SQLite stays the default and the only store the clients and the Kubernetes manifests use. The choice and the options are decisions 48 and 49 in [DECISIONS.md](DECISIONS.md).

### Database queries per poll

![Database queries per poll with and without the feed cache, for 10, 50 and 200 simulated agents](bench/results/queries-steady.svg)

No config changes during the run, agents keeping their cursor:

| Simulated agents | Feed cache | Polls in 60 s | SQL statements | Statements per poll |
|---:|---|---:|---:|---:|
| 10 | off | 61 | 61 | 1 |
| 10 | 2 s | 60 | 22 | 0.367 |
| 50 | off | 297 | 297 | 1 |
| 50 | 2 s | 300 | 28 | 0.093 |
| 200 | off | 1,197 | 1,197 | 1 |
| 200 | 2 s | 1,205 | 30 | 0.025 |

Script: [`bench/queries.go`](bench/queries.go) (`go run ./bench queries`). Data: [`queries.json`](bench/results/queries.json), 24 runs. The same chart with a config change every 10 seconds is [`queries-changing.svg`](bench/results/queries-changing.svg).

- These agents are simulated: loops in one process that call the agent's real `Fetch` function with the agent's real timing, against the real feed handler and a real Postgres. They are not pods. They measure how many statements the server sends, nothing else.
- Without the cache every poll costs one statement. With it, the server sends about one statement per 2-second window however many agents ask, so the cost per poll falls as the fleet grows.
- The cursor does not change this count. Agents that asked from the beginning on every poll cost 29 statements for 1,191 polls at 200 agents, against 30 for 1,205 with the cursor. What the cursor changes is the size of the answer: 0 versions per poll with it, 101 (the whole history) without it.
- With a config change every 10 seconds, 200 agents cost 0.031 statements per poll with the cursor and 0.024 without.

### How long a new pod takes to start

![Time for a new pod to become Ready with and without the snapshot, server up and server down](bench/results/startup.svg)

| Server | Snapshot | Pods started | Pod Ready: fastest | median | slowest | Agent has configs: median | Configs came from |
|---|---|---:|---:|---:|---:|---:|---|
| up | yes | 20 | 1.89 s | 2.94 s | 4.80 s | 14.7 ms | snapshot |
| up | no | 20 | 1.76 s | 2.86 s | 3.13 s | 16.2 ms | server |
| down | yes | 5 | 1.99 s | 2.95 s | 3.32 s | 21.1 ms | snapshot |
| down | no | 1 | not Ready after 60 s | | | | nowhere |

Script: [`bench/startup.go`](bench/startup.go) (`go run ./bench startup`). Data: [`startup.json`](bench/results/startup.json).

- Pods were started one at a time. "Pod Ready" is timed from outside, from `kubectl scale` until the Deployment is available, so it includes scheduling, starting two containers and Kubernetes' probe intervals (1 second and 2 seconds). "Agent has configs" is the agent's own log line.
- The snapshot does not make a pod start faster here. The feed sent a new agent 100 versions and the snapshot held 1; either way the agent had its configs within milliseconds, and the probes are most of the three seconds.
- What the snapshot buys is the last two rows: with the server down, pods with the snapshot started, and the pod without it was not Ready after 60 seconds.

## Known limitations

**Scale.** One laptop, one Kubernetes node, Docker with 7.75 GB shared with other containers. The largest real fleet measured is 25 pods; an attempt at 50 made Docker stop answering. The query benchmark goes to 200 agents, but those are loops in one process. Nothing here shows how flagpole behaves with hundreds or thousands of pods, several server replicas, or a real network.

**Where a measurement disagreed with the design notes, the measurement stands:**

- *The cursor does not save database queries.* [Decision 26](DECISIONS.md) credited the cursor for making the feed cache work. The benchmark shows the cache saves just as many queries when every agent asks from the beginning. The cursor's measured effect is a smaller answer.
- *The snapshot does not speed up a pod's start.* It exists so that a pod can start while the server is down, and that is all the measurement supports.
- *A killed agent does not recover from the snapshot.* The specification says it does. The failure test shows it recovers from its own file, which survives in the pod; the snapshot is only used by a pod that has no file yet. [Decision 39](DECISIONS.md) has the details.
- *"Within seconds" means about ten, unless push is turned on.* With the default, pull, a change reaches the last pod after roughly one poll interval: medians of 9.4 to 11.0 seconds, slowest 12.8 seconds in the run reported above, and one unexplained 39-second change in the run before it. With `-stream` the median was 0.03 to 0.19 seconds.
- *Push is not faster in every case.* At 25 pods, on a node that was overloaded, the slowest push change took 24.95 seconds against 12.18 for pull. Push makes every pod ask the server in the same instant, so a slow moment on the server reaches the whole fleet.
- *A RocksDB-style store is not simply "faster".* [Decision 5](DECISIONS.md) said RocksDB would read faster and be harder to run. Pebble, the pure-Go store of that kind, did read one key faster (3.4 µs against 8.0 µs), was about as fast for a single synced write, and took 20.5 ms to open against 0.43 ms. What rules it out is not speed: a second process cannot open it, and that is how every service reads its configs.
- *Push does not make the server do less.* [Decision 4](DECISIONS.md) expected idle polls to be the waste that push removes. A streaming agent here keeps polling, so push adds a connection per pod and requests per change, and removes nothing.

**What the failure tests do not cover.**

- Postgres is never stopped in them. Agents and services do not talk to it, and in the demo cluster its data lives in the pod, so stopping it would delete every config. A real deployment needs a persistent volume and a tested restore.
- A new pod needs the server or the object store. With both down it does not start; pods that are already running are not affected.
- The server is one replica. The fleet list and the feed cache live in its memory, so running two would need a shared store first. The stream is the same: it only hears of writes made through its own server process.
- Push was measured for changes that go to every pod at once. A staged rollout in push mode is covered by tests and the smoke test, not by a benchmark, and the health gate is no faster with it: a stage still waits for three reports ten seconds apart.
- On a new cluster every agent is restarted once: the server takes longer to come up than the 60 seconds the agent's startup probe allows.

**What is simplified.**

- Merging a pull request does not apply the change by itself. CI validates the files; a person runs `flagpole apply`, because the server here runs on a laptop that GitHub cannot reach.
- Security is at demo level: the read endpoints and the snapshots need no credentials, the passwords in `k8s/` and `docker-compose.yml` are development defaults, and a token is a name plus a random secret with no expiry.
- The health gate looks at one health endpoint per pod and acts on three reports in a row. A bad config that does not make the service report unhealthy passes. With a small fleet the first stage is one pod, not 1%.
- Exposure events are dropped, and counted, when a buffer is full or Kafka is down. Each (experiment, user) pair is stored at most once; a pair whose event was dropped is not stored at all.
- Deleting a config file does not delete the config. The portal cannot create or delete a config, change its schema or change a tenant's owners; those go through Git.
- An emergency override skips the stages and the health gate, so a wrong value reaches every pod within one poll. Nothing but the "overridden" mark reminds anyone to make the same change in Git.
- The portal has no accounts of its own: signing in is pasting a token, and anyone with a valid token can read the whole audit log. The page was checked by hand with a keyboard and through its HTTP routes; there is no automated browser test.
- There is no screen recording of the portal yet, only the two still images.
- `-store pebble` exists for the store benchmark. No client library can read a Pebble store, the manifests in `k8s/` do not use it, and it has only been run by the tests and the benchmark.

The specification lists what is left for a second version: [version.md](version.md#out-of-scope--v2).

## Background

flagpole follows the design described in two Airbnb Engineering posts about Sitar, Airbnb's dynamic configuration platform:

- [Safeguarding dynamic configuration changes at scale](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68) (February 2026) sets out what a config platform has to offer and describes Sitar in four layers: a developer-facing layer, a control plane, a data plane and client libraries. Its main design choices are configs treated as code in a Git workflow, staged rollouts with fast rollbacks, separate control and data planes, and clients that keep a local copy.
- [Sitar-agent: Building a reliable dynamic configuration sidecar at scale](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068) (June 2026) follows a config from creation to the periodic updates in each pod, and explains three decisions: a sidecar instead of code inside the service, a pull model with caching on the server side, and SQLite as the local store, for services written in several languages.

From those posts this project takes the sidecar with a local store, the pull-based change feed, the snapshot at start, the Git-based workflow and the staged rollout. Flag evaluation, experiment assignment and the exposure pipeline are not covered by the posts; that part is this project's own design. The posts' figures describe Airbnb's production system and are not repeated here; nothing in this README is a claim about Sitar.

## More

- [version.md](version.md): the specification and what "done" means for version 1.
- [DECISIONS.md](DECISIONS.md): every design choice, the options, the tradeoff, and what was measured.
- [docs/walkthrough.md](docs/walkthrough.md): every part run by hand.
- [tasks/todo.md](tasks/todo.md): the task list the project was built from.
