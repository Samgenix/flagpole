# flagpole: a dynamic config, feature flag and experiment assignment platform — V1

Inspired by two Airbnb Engineering posts on Sitar, their dynamic configuration platform: ["Safeguarding dynamic configuration changes at scale"](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68) (Feb 2026) and ["Sitar-agent: Building a reliable dynamic configuration sidecar at scale"](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068) (Jun 2026). This is a student rebuild of the ideas in those posts. It is not affiliated with Airbnb and uses none of its code, data or numbers. Flag evaluation and experiment assignment are not covered by the posts; that part is this project's own design.

## Objective

Build a platform that lets product teams change how a running service behaves without redeploying it: turn a feature on for 5% of users, raise a timeout during an incident, or split users between two variants of a checkout page. A team writes the change as a file in Git, the platform checks it, rolls it out to a few pods first, and rolls it back if the service gets unhealthy.

The platform must keep serving the last known values when its own backend is down, deliver a change to every subscribed pod within seconds, and work the same way for services written in different languages. V1 proves each of those three claims with a test or a measurement on a local Kubernetes cluster.

## Core Requirements

### 1. Config and Flag Model
- Support typed configs (boolean, number, string, JSON) with a schema per config.
- Support feature flags: a config with targeting rules and a percentage rollout.
- Support experiments: a flag with named variants and weights.
- Group configs into tenants, each with named owners.
- Keep every version of every config, immutable, with author and timestamp.

### 2. Developer Workflow
- Configs live as YAML files in a Git repository, one directory per tenant.
- A CLI validates files against their schemas; it runs locally and in GitHub Actions on every pull request.
- On merge to the main branch, the CLI submits the change to the control plane.
- A read-only live status page (Next.js) shows what the system is doing. It exists from the first milestone and gains a panel with each one: pods and the config version each holds, flag states, rollout progress, and exposure counts per experiment variant.

### 3. Control Plane
- Validate every change against its schema and reject invalid ones with a clear error.
- Enforce ownership: only a tenant's owners can change its configs.
- Roll changes out in stages by percentage of subscribed pods (for example 1%, 10%, 50%, 100%).
- Check a health signal from the affected pods between stages, and roll back automatically when it fails.
- Support manual rollback to any earlier version.
- Record who changed what, when, and through which path, in an audit log.

### 4. Data Plane
- Store configs and versions in PostgreSQL as the source of truth.
- Expose a change-feed endpoint: an agent sends its subscriptions and a cursor, and receives only what changed since.
- Cache change-feed responses for a few seconds so most polls do not reach the database.
- Write a full snapshot per tenant to S3-compatible object storage (MinIO) on a schedule.

### 5. Sidecar Agent
- A Go container that runs next to each service container in the same pod.
- On start: load the latest snapshot from object storage, then catch up from the change feed, then signal readiness so the service container can start.
- Afterwards: poll the change feed every 10 seconds, with jitter.
- Write configs to a SQLite database (write-ahead-log mode) on a volume shared with the service container.
- Keep serving the local copy when the backend or object storage is unreachable.

### 6. Client Libraries
- Libraries in Go and TypeScript that read the shared SQLite file and keep an in-memory cache.
- Typed getters with a caller-supplied default for missing configs.
- Evaluate flags and experiments locally, with no network call: the same user always gets the same variant, in both languages.
- Record an exposure event each time a user is assigned to an experiment variant.

### 7. Exposure Pipeline
- Clients hand exposure events to the agent, which publishes them to Kafka.
- A consumer writes them to PostgreSQL, storing each (experiment, user) pair once even when events are delivered more than once.
- The stored shape (experiment, variant, unit ID, time) can be queried by an analysis tool such as statloom.

### 8. Infrastructure
- A Dockerfile per service.
- Docker Compose for local development.
- Kubernetes manifests for a local kind cluster: control plane, data plane, status page, and a demo fleet of Go and TypeScript services with the agent injected as a sidecar.
- Health and readiness probes, and structured JSON logs.

### 9. Benchmarks and Failure Tests
- Measure propagation time (change accepted to last pod updated, p50 and p99) as the fleet grows.
- Measure database queries per poll with and without the response cache and the cursor.
- Measure pod start time with and without the snapshot preload.
- Test: stop the backend and confirm every service keeps reading its configs.
- Test: kill an agent and confirm it recovers from the snapshot without the service failing.
- Test: ship a config that makes a service unhealthy and confirm the staged rollout stops and rolls back.

## V1 Acceptance Criteria

- A config change merged in Git reaches every subscribed pod without any service restarting.
- An invalid config is rejected in CI and never reaches the control plane.
- A change by someone who is not a tenant owner is rejected.
- With the backend stopped, running services keep reading configs and new pods still start from the snapshot.
- A staged rollout that fails its health check stops and returns the affected pods to the previous version.
- The Go and TypeScript clients assign the same variant to the same user for the same experiment.
- Duplicate exposure events result in one stored exposure per experiment and user.
- The status page shows a config change spreading across the fleet, and a failed rollout returning to the previous version, without a page reload.
- Every number in the README comes from a script in this repository.

## Build Order

Each step ends with something that runs and can be seen on the status page. If time runs out, the later steps are the ones that slip.

1. Data plane and sidecar agent, with the first status page panel.
2. Client libraries with flag evaluation and experiment assignment.
3. Staged rollout with automatic rollback.
4. Exposure pipeline through Kafka.
5. Failure tests and benchmarks.

## Out of Scope — V2

- A full web portal: editing configs, version history and the audit log in the browser, and an emergency override that skips the Git flow. First V2 item, built in V1 only if the steps above finish early.
- Push-based delivery (streaming updates to agents), measured against the pull model.
- A second local store (RocksDB), measured against SQLite.
- Statistical analysis of experiment results (statloom's job).
- Mutually exclusive experiments and holdout groups.
- Single sign-on and fine-grained roles in the portal.
- Client libraries beyond Go and TypeScript.
- Multi-cluster and multi-region delivery.
- Cloud deployment (Terraform, AWS).
- Canary environments and per-developer config sandboxes.
- Regression detection from service metrics (Prometheus) instead of a simple health signal.
