<!-- Written by `go run ./bench plot` from the JSON files beside it. Do not edit. -->

### Propagation ([propagation.json](propagation.json), 2026-12-31)

| Pods in the fleet | Changes timed | Fastest | Median (p50) | p90 | p99 | Slowest |
|---:|---:|---:|---:|---:|---:|---:|
| 5 | 40 | 6.98 s | 9.43 s | 10.86 s | 11.59 s | 11.59 s |
| 10 | 40 | 7.29 s | 9.65 s | 11.18 s | 12.18 s | 12.18 s |
| 25 | 40 | 8.55 s | 10.99 s | 11.86 s | 12.82 s | 12.82 s |

Largest fleet: did not go to 50 pods: the Docker VM had 1644 MB of memory available, 25 more pods were expected to take about 625 MB, and the benchmark keeps 1500 MB free.

### Push against pull ([push-vs-pull.json](push-vs-pull.json), 2026-12-31)

Time for a change to reach every pod. "From sending" starts the clock just before the change is sent instead of when the server has answered.

| Pods in the fleet | Mode | Changes timed | Fastest | Median (p50) | p90 | Slowest | Median from sending | Slowest from sending |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 5 | pull | 40 | 5.84 s | 8.91 s | 10.90 s | 11.61 s | 8.92 s | 11.63 s |
| 10 | pull | 40 | 5.61 s | 9.26 s | 10.59 s | 12.12 s | 9.27 s | 12.13 s |
| 25 | pull | 40 | 6.96 s | 10.61 s | 11.54 s | 12.18 s | 10.62 s | 12.20 s |
| 5 | push | 40 | 0.01 s | 0.03 s | 0.05 s | 0.45 s | 0.04 s | 0.56 s |
| 10 | push | 40 | 0.01 s | 0.03 s | 0.05 s | 0.07 s | 0.04 s | 0.07 s |
| 25 | push | 40 | 0.03 s | 0.19 s | 2.91 s | 24.95 s | 0.24 s | 32.69 s |

What each mode costs the server. An idle minute has no change. Per change is a minute with changes less the idle minute, divided by the changes.

| Pods in the fleet | Mode | Streams open | TCP connections open | SQL statements, idle minute | Feed requests, idle minute | SQL statements per change | Feed requests per change |
|---:|---|---:|---:|---:|---:|---:|---:|
| 5 | pull | 0 | 6 | 67 | 58 | 13.6 | 5 |
| 10 | pull | 0 | 11 | 75 | 90 | 13.8 | 10 |
| 25 | pull | 0 | 26 | 78 | 179 | 15.4 | 24.2 |
| 5 | push | 5 | 11 | 62 | 60 | 12.4 | 7.2 |
| 10 | push | 10 | 21 | 70 | 90 | 11 | 14.2 |
| 25 | push | 25 | 51 | 70 | 181 | 10.6 | 34.8 |

Largest fleet: every requested size was measured; a one-node kind cluster runs at most 110 pods, and about 15 of them are the cluster's own and the platform's.

### Database queries per poll ([queries.json](queries.json), 2026-12-31)

| Workload | Simulated agents | Feed cache | Cursor | Polls | SQL statements | Statements per poll | Versions returned per poll |
|---|---:|---|---|---:|---:|---:|---:|
| no changes | 10 | no | yes | 61 | 61 | 1 | 0 |
| no changes | 10 | no | no | 59 | 59 | 1 | 101 |
| no changes | 10 | yes | yes | 60 | 22 | 0.367 | 0 |
| no changes | 10 | yes | no | 60 | 19 | 0.317 | 101 |
| no changes | 50 | no | yes | 297 | 297 | 1 | 0 |
| no changes | 50 | no | no | 301 | 301 | 1 | 101 |
| no changes | 50 | yes | yes | 300 | 28 | 0.093 | 0 |
| no changes | 50 | yes | no | 297 | 27 | 0.091 | 101 |
| no changes | 200 | no | yes | 1197 | 1197 | 1 | 0 |
| no changes | 200 | no | no | 1189 | 1189 | 1 | 101 |
| no changes | 200 | yes | yes | 1205 | 30 | 0.025 | 0 |
| no changes | 200 | yes | no | 1191 | 29 | 0.024 | 101 |
| a change every 10 s | 10 | no | yes | 60 | 60 | 1 | 0.83 |
| a change every 10 s | 10 | no | no | 60 | 60 | 1 | 108.45 |
| a change every 10 s | 10 | yes | yes | 60 | 19 | 0.317 | 0.83 |
| a change every 10 s | 10 | yes | no | 60 | 21 | 0.35 | 118.52 |
| a change every 10 s | 50 | no | yes | 301 | 301 | 1 | 0.83 |
| a change every 10 s | 50 | no | no | 300 | 300 | 1 | 128.51 |
| a change every 10 s | 50 | yes | yes | 299 | 29 | 0.097 | 0.82 |
| a change every 10 s | 50 | yes | no | 299 | 27 | 0.09 | 138.41 |
| a change every 10 s | 200 | no | yes | 1213 | 1213 | 1 | 0.82 |
| a change every 10 s | 200 | no | no | 1199 | 1199 | 1 | 148.5 |
| a change every 10 s | 200 | yes | yes | 1204 | 37 | 0.031 | 0.83 |
| a change every 10 s | 200 | yes | no | 1210 | 29 | 0.024 | 158.46 |

### Pod start time ([startup.json](startup.json), 2026-12-31)

A new agent without a snapshot is sent 100 versions by the feed; the snapshot holds 1.

| Server | Snapshot | Pods started | Pod Ready: fastest | median | slowest | Agent has configs: fastest | median | slowest | Configs came from |
|---|---|---:|---:|---:|---:|---:|---:|---:|---|
| up | yes | 20 | 1.89 s | 2.94 s | 4.80 s | 7.9 ms | 14.7 ms | 72.6 ms | snapshot |
| up | no | 20 | 1.76 s | 2.86 s | 3.13 s | 7.4 ms | 16.2 ms | 26.7 ms | server |
| down | yes | 5 | 1.99 s | 2.95 s | 3.32 s | 8.0 ms | 21.1 ms | 96.6 ms | snapshot |
| down | no | 1 | not Ready after 60 s | | | | | | nowhere |

### Local stores ([stores.json](stores.json), 2026-12-31)

Each cell is the median, with the fastest and the slowest in brackets. The store holds 10,000 configs.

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

- **sqlite**: the default: write-ahead log, SQLite's default sync.
- **sqlite, full fsync**: SQLite with PRAGMA fullfsync=1, to match what Pebble's sync does on macOS.
- **pebble**: Pebble v2, default options, every batch committed with Sync.

Machine: Apple M5, 10 cores, 16 GB memory, darwin/arm64. Docker 29.7.2, 10 CPUs, 7.75 GB of memory for all containers. kind v0.33.0 go1.27.0 darwin/arm64.
