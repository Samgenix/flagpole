# Implementation Plan: flagpole V1

Spec: [`../version.md`](../version.md). Decisions: [`../DECISIONS.md`](../DECISIONS.md). Tasks with acceptance criteria: [`todo.md`](todo.md).

## Overview

flagpole lets a team change a running service's behaviour through a Git change, delivered to every pod by a sidecar agent. V1 is built in five phases over about three weeks. Every phase ends with something running that is visible on a read-only status page.

## How the work is split

- Claude writes most of the code and explains each piece in `DECISIONS.md`.
- **Tasks marked HAND-WRITE** contain one function or loop that Samuel writes himself. Claude writes the test first, so the test says when it is right.
- **Tasks marked STUDY** end with Samuel explaining the piece back before the task is checked off.

## Dependency graph

```
Postgres config store + change feed            (T2)
    │
    ├── Sidecar agent: poll → SQLite           (T3)
    │       │
    │       ├── Go client + demo service       (T4)
    │       │       │
    │       │       ├── Flag evaluation        (T11) ── TypeScript client (T12) ── Experiments (T13)
    │       │       │                                                                │
    │       │       │                                        Exposure events → Kafka (T16) → Postgres (T17)
    │       │       │
    │       │       └── kind deployment, sidecar injection (T6)
    │       │
    │       ├── Snapshot preload from MinIO    (T9)
    │       └── Staged rollout (T14) ── Health gate + auto rollback (T15)
    │
    ├── Fleet report + status page             (T5)  ← gains a panel in T13, T15, T17
    ├── CLI validate (T7) ── CLI apply, owners, audit log (T8)
    └── Poll cost: response cache              (T10)

Failure tests (T18) and benchmarks (T19) need everything above. README (T20) needs their output.
```

## Phases

| Phase | Tasks | Ends with | Target |
|---|---|---|---|
| 0. Setup | T1 | Tools installed, empty repo with passing CI command | Day 1 |
| 1. Delivery | T2–T10 | A Git change reaches every pod on kind; pods start with the backend down | End of week 1 |
| 2. Flags and experiments | T11–T13 | Go and TypeScript services give the same user the same variant | Middle of week 2 |
| 3. Staged rollout | T14–T15 | A bad config stops at 1% of pods and rolls back by itself | End of week 2 |
| 4. Exposure pipeline | T16–T17 | Live count of users per variant, no duplicates | Middle of week 3 |
| 5. Proof | T18–T20 | Failure tests, measured numbers, README | End of week 3 |

The targets assume uneven days, some of them full. If a phase runs over, phases 4 and 5 shrink in this order: T17's status panel, T10, then T16–T17 entirely. T18 and T19 are never cut, because they produce the resume numbers.

## Architecture decisions that shape the tasks

- **One Go module, several binaries** (`cmd/server`, `cmd/agent`, `cmd/flagpole`, `cmd/demo`). Control plane and data plane are separate packages in one server binary for V1; the split is by package, not by deployment.
- **Global sequence number as the cursor.** Every config version gets the next value of one Postgres sequence. An agent asks for "everything after N". This is what makes a poll cheap.
- **Agent as a Kubernetes native sidecar** (an init container with `restartPolicy: Always`). Kubernetes then starts it before the service container and waits for its readiness, which is the startup order the spec requires.
- **Real dependencies in tests.** Postgres, Kafka and MinIO run in containers for tests. No database mocks.
- **TypeScript client uses Node's built-in `node:sqlite`.** No native module to compile.

## Risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Go is new to Samuel | Medium | HAND-WRITE tasks are small and have a test written first. Phase 1 has the most slack. |
| Two containers sharing one SQLite file in write-ahead-log mode | High | Tested in T3 with two processes and again in T6 in a real pod, in week 1. Both containers run as the same user ID. Fallback: the agent writes a new file and swaps it in atomically. |
| Docker has 8 GB of memory on this Mac | Medium | Kafka runs as a single node. The propagation benchmark states the fleet size it reached; it does not claim more. Raise Docker's memory if T6 struggles. |
| Automatic rollback fires on a healthy rollout | Medium | T15 requires several failed checks in a row, and has a test for a healthy rollout completing. |
| Scope: 20 tasks in three weeks | High | Cut order is fixed above. Checkpoints after each phase are where to decide. |
| Go and TypeScript hash a user differently | High | One shared test-vector file, checked by both test suites in T11 and T12. |

## Answered by Samuel, 2026-12-28

1. **Tool installs.** Go and kind are installed with Homebrew in T1.
2. **Repository.** Public on GitHub from day one, so the commit history shows the work. T1 creates it; T20 only finishes the README.
3. **Ownership check.** An API token per person in V1. Real sign-in is V2.
