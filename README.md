# flagpole

A dynamic config, feature flag and experiment assignment platform: change how a running service behaves through a Git change, delivered to every Kubernetes pod by a sidecar agent.

**Status: in progress.** The server stores config versions in Postgres and serves the change feed. The sidecar agent polls the feed and writes it to a SQLite file. A Go client library reads that file, and a demo service uses it. A command-line tool validates config files in CI and applies them to the server, which checks the caller's token against the tenant's owners and keeps an audit log. The server writes a snapshot per tenant to MinIO, and a new pod starts from it when the server is down. Feed answers are cached for 2 seconds. A read-only status page lists every pod and the version it holds. All of it runs on a local Kubernetes cluster with the agent as a sidecar in each demo pod. Client libraries in Go and TypeScript evaluate feature flags (targeting rules and a percentage rollout) and assign users to experiment variants inside the service, with no network call, and give the same user the same answer; one shared file of test cases is checked by both. The status page also lists every flag and experiment with its current state. A change to a config that already has a version goes out in stages: the server hashes each pod's name into a bucket and answers each poll with the version that pod should hold, so 1%, then 10%, 50% and 100% of the pods get it, and an owner can advance, pause or roll back the rollout with one command. Rolling back, to the version before or to any earlier one, writes a new version that copies it. Each agent probes its service's health endpoint and reports the answer with its poll. A health gate in the server advances a rollout while the pods in its stage report healthy and rolls it back by itself when they do not, and the status page shows each rollout's stage and outcome. When a client assigns a user to an experiment variant for the first time, it reports an exposure event to the agent in its pod, in the background, and the agent publishes it to Kafka; a stopped Kafka slows nothing, and the agent drops and counts what its buffer cannot hold. A consumer in the server reads the topic and stores each (experiment, user) pair once in Postgres, committing its Kafka offset only after the write, so a message delivered twice or a restart in the middle changes no count; the status page shows the users counted per variant. The README will carry measured results once they exist.

- What is being built and what "done" means: [version.md](version.md)
- Every design choice, with its tradeoff: [DECISIONS.md](DECISIONS.md)
- The task list: [tasks/todo.md](tasks/todo.md)

This is a student rebuild of ideas from two Airbnb Engineering posts on Sitar, their dynamic configuration platform ([Feb 2026](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68), [Jun 2026](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068)). It is not affiliated with Airbnb.

## Run what exists

```bash
make up     # local Postgres on 127.0.0.1:5433, MinIO on 127.0.0.1:9000 and Kafka on 127.0.0.1:9092
make test   # starts them if needed, then runs the Go tests against them and the TypeScript tests
make run    # the server on 127.0.0.1:8080
make down
```

Configs are YAML files, one directory per tenant, with an `owners.yaml` beside them. [`configs/`](configs/) is a small example with two tenants, `checkout` and `demo`. The `flagpole` command checks every file against its schema and names the file and field of each problem. [GitHub Actions](.github/workflows/ci.yml) runs it, and the tests, on every pull request:

```bash
make validate    # go run ./cmd/flagpole validate configs
```

A change reaches the server through `flagpole apply`, which sends the directory with the caller's API token. Each person has one token. The server keeps only its hash, takes the author of a change from the token, and refuses a change to a tenant by anyone who is not one of its owners. With the server running, create a token for `alice`, who owns both example tenants, and apply the directory:

```bash
export FLAGPOLE_TOKEN=$(go run ./cmd/server -new-token alice)    # printed once; the server stores a hash
go run ./cmd/flagpole apply configs
go run ./cmd/flagpole apply configs    # the same content again: 0 applied
curl '127.0.0.1:8080/v1/changes?tenants=checkout&after=0'
```

The feed answers with the versions after `after` and a `cursor` to pass as `after` next time. Every accepted and rejected change is in the audit log:

```bash
curl -H "Authorization: Bearer $FLAGPOLE_TOKEN" '127.0.0.1:8080/v1/audit?tenant=checkout'
```

In a second terminal, run the agent for that tenant. It copies the config into `flagpole.db` and picks up later changes within about 10 seconds:

```bash
go run ./cmd/agent -tenants checkout
```

Then, from a third terminal in the same folder:

```bash
curl -i 127.0.0.1:8081/readyz    # 200 once the first sync has succeeded
curl 127.0.0.1:8081/status       # cursor, time of the last successful sync, last error
sqlite3 flagpole.db 'SELECT tenant, key, value FROM configs'
```

Every minute the server writes a snapshot of each tenant, its current configs and the feed cursor at that moment, to MinIO as `<tenant>.json.gz`. An agent given `-snapshots` fills a new, empty file from there before its first poll, and then asks the feed only for what came after. Stop the server, and a new agent still becomes ready:

```bash
curl -s 127.0.0.1:9000/flagpole/checkout.json.gz | gunzip    # one snapshot, readable without credentials
# stop `make run` with Ctrl-C, then:
go run ./cmd/agent -tenants checkout -snapshots http://127.0.0.1:9000/flagpole -db fresh.db -addr 127.0.0.1:8083
curl -i 127.0.0.1:8083/readyz    # 200, from the snapshot
curl 127.0.0.1:8083/status       # ready, with the failed sync as last_error
```

Start the server again before going on. The Go client library in [`client/`](client/client.go) reads the agent's file for a service. The demo service answers with the `greeting` config of the `demo` tenant, or `hello` when it is not set. Stop the agent above and start it for the demo's tenant, then start the demo:

```bash
go run ./cmd/agent -tenants demo
```

```bash
go run ./cmd/demo
```

Change `value` in [`configs/demo/greeting.yaml`](configs/demo/greeting.yaml), apply, and ask the demo again. The new greeting arrives after the agent's next poll, with no restart:

```bash
curl 127.0.0.1:8000
go run ./cmd/flagpole apply -immediate configs
curl 127.0.0.1:8000    # repeat for about 10 seconds
```

`-immediate` sends a change to every pod at once. Without it a change to an existing config goes out in stages, which is shown [further down](#staged-rollout); until then the examples use `-immediate`.

A feature flag is a config of type `flag`: a rollout percentage, and rules that decide the flag for users with certain attributes. [`configs/demo/new_checkout.yaml`](configs/demo/new_checkout.yaml) is at 10%, with a rule that turns it on for two countries. The client decides inside the service: it hashes the flag's name and the user ID into one of 10,000 buckets, and the flag is on when the bucket is below the rollout. Nothing is stored per user and nothing is asked over the network, so the same user gets the same answer in every pod. The demo answers `/flag` for a user:

```bash
curl '127.0.0.1:8000/flag?user=ada'                  # on: ada is in bucket 433, and 10% is buckets 0 to 999
curl '127.0.0.1:8000/flag?user=user-1'               # off: bucket 6742
curl '127.0.0.1:8000/flag?user=user-1&country=NG'    # on: the rule decides before the rollout
```

Change `rollout` to 70, apply with `-immediate`, and `user-1` turns on. Raising a rollout only adds users; nobody who had the flag loses it. The expected bucket for known inputs is fixed in [`testvectors/`](testvectors/README.md), which also shows how to check one with `shasum`.

The TypeScript client in [`client-ts/`](client-ts/src/client.ts) reads the same file from a Node service and decides flags the same way. It needs Node.js 24 or newer and nothing else: SQLite and SHA-256 come with Node, and Node runs the `.ts` files as they are. Its tests read the same `testvectors/vectors.json` as the Go tests. Start the Node demo beside the Go one, on the same file, and ask both:

```bash
cd client-ts && npm install && npm test    # the install is only for the type check
node demo/server.ts --db ../flagpole.db    # 127.0.0.1:8001
```

```bash
for user in ada user-1 user-2 user-3; do
  echo "$user: go=$(curl -s "127.0.0.1:8000/flag?user=$user") node=$(curl -s "127.0.0.1:8001/flag?user=$user")"
done
```

The server reuses its answer to a feed request for 2 seconds (`-feed-cache`), so pods that ask the same question at the same time share one database query. The counters behind that are on `/metrics`:

```bash
for i in 1 2 3 4 5; do curl -s -o /dev/null '127.0.0.1:8080/v1/changes?tenants=checkout&after=0'; done
curl 127.0.0.1:8080/metrics    # feed requests, cache hits, database queries
```

Each poll also tells the server which pod is asking and which version it holds. The server keeps the last report of each pod:

```bash
curl 127.0.0.1:8080/v1/fleet
```

The status page in [`web/`](web/app/fleet-table.tsx) shows that list as a table and refreshes it every 2 seconds. It needs Node.js 20 or newer:

```bash
cd web && npm install && npm run dev    # http://127.0.0.1:3000
```

To watch a change spread, run a second agent under another name, then change the greeting as above. Each row moves to the new version at that pod's next poll. Stop an agent and its row is marked stale after 30 seconds.

```bash
go run ./cmd/agent -tenants demo -pod second-pod -db second.db -addr 127.0.0.1:8082
```

An experiment is a config of type `experiment`: named variants, each with a weight in percent. [`configs/demo/button_color.yaml`](configs/demo/button_color.yaml) splits users 50/50 between `blue` and `green`. The variants share out the same 10,000 buckets in the order they are listed, so `blue` owns buckets 0 to 4,999. Both demos answer `/variant` for a user, and agree:

```bash
for user in ada user-1 user-10; do
  echo "$user: go=$(curl -s "127.0.0.1:8000/variant?user=$user") node=$(curl -s "127.0.0.1:8001/variant?user=$user")"
done
```

`user-10` is in bucket 5812 of this experiment, so it gets `green`. Change the weights to 60 and 40, apply with `-immediate`, and it moves to `blue`: the users in buckets 5,000 to 5,999 change variant and nobody else does. [Decision 30](DECISIONS.md) says what that means for an experiment that is already running.

The status page has a second table, "Flags and experiments", with the rollout, rules and weights of each and the version that set them. It refreshes by itself, so the apply above shows there within 2 seconds. The same list is on the server:

```bash
curl 127.0.0.1:8080/v1/flags
```

### Staged rollout

Without `-immediate`, a new version of a config that already has one starts a rollout. The server gives every pod a bucket from 0 to 9,999 by hashing its name, and a stage is a threshold: at 1% the pods in buckets 0 to 99 get the new version, and the others keep the old one. The stages are 1%, 10%, 50% and 100%. With only a few pods the first 1% of the buckets is usually empty, so a stage is widened to reach the pod with the lowest bucket. A config's first version has nothing to replace and goes to every pod at once.

With the two agents from above running (the demo's own and `second-pod`), change the greeting again and apply it in stages:

```bash
go run ./cmd/flagpole apply configs            # greeting is now version N, going to 1% of pods first
curl 127.0.0.1:8080/v1/rollouts                # the stage, its threshold, and how many pods hold the version
curl 127.0.0.1:8081/status 127.0.0.1:8082/status    # only the agent in the stage has moved its cursor to N
go run ./cmd/flagpole advance demo greeting    # 10%; again for 50% and 100%; once more and the rollout is done
go run ./cmd/flagpole pause demo greeting      # stays at its stage until someone advances it
go run ./cmd/flagpole rollback demo greeting   # every pod is back on the value from before, at its next poll
```

Advancing, pausing and rolling back are each one write on the server, and a pod follows at its next poll: the server decides what each pod gets, so nothing has to be sent to the agents. While a config is rolling out, another change to it is refused. A rollback does not delete anything. It writes a new version that copies the old one, so the history shows the change and its undoing. The same command returns a config to any earlier version:

```bash
go run ./cmd/flagpole rollback -to 3 demo greeting    # a new version that copies version 3
```

Each of these is in the audit log with the person who did it. Only an owner of the tenant may do them.

### Health gate

Nobody has to type `advance`. Started with `-health <URL>`, an agent asks its service's health endpoint before each poll and sends the answer with the poll. In the server a loop, the health gate, looks at every rollout in progress every two seconds (`-gate-every`):

- when every pod in the stage has reported healthy three times in a row with the new version, it advances the rollout, and after 100% ends it as done;
- when any pod in the stage has reported unhealthy three times in a row, it rolls the change back, the same way `flagpole rollback` does;
- a paused rollout is never advanced, but is still rolled back if its pods fail.

Three in a row, so one slow answer from a health endpoint changes nothing. The counts start again when a pod is given a new version or a new stage begins, so each stage is judged on reports made with the new version. An agent started without `-health` counts as healthy, so the two local agents above move a rollout on by time alone, about 20 seconds a stage. To step through the stages by hand as in the example above, `pause` the rollout first or start the server with `-gate-every 0`.

The demo service has a health endpoint that fails when its greeting is empty, which is a valid string and a useless greeting:

```bash
go run ./cmd/agent -tenants demo -db demo.db -health http://127.0.0.1:8000/healthz    # instead of the agent started above
curl -i 127.0.0.1:8000/healthz     # 200 ok; 503 while the greeting is ""
curl 127.0.0.1:8080/v1/fleet       # per pod: "healthy" and "failed", the reports in a row
```

What the gate did is in the audit log and the version history under the name `health-gate`.

### Exposure events

An experiment is only useful if someone can later count who saw which variant. So the first time a service assigns a user to a variant, its client library also reports an exposure event: the experiment, the variant, the unit ID and the time. The event goes to the agent in the same pod over localhost, and the agent publishes it to the Kafka topic `flagpole.exposures`. Nothing on that path waits. `Variant` puts the event on a queue and returns; a background sender posts it to the agent; the agent answers at once and hands it to its Kafka client, which holds up to 10,000 events while Kafka is slow or down. What does not fit is dropped and counted.

With the server running and `configs` applied as above, start an agent with `-kafka` and the demo with `-agent` (stop the earlier agent and demo first, they use the same ports):

```bash
go run ./cmd/agent -tenants demo -db demo.db -kafka 127.0.0.1:9092
go run ./cmd/demo -db demo.db -agent http://127.0.0.1:8081
curl '127.0.0.1:8000/variant?user=user-1'
curl '127.0.0.1:8000/variant?user=user-1'    # the same user again: no second event
curl '127.0.0.1:8000/variant?user=user-2'
curl 127.0.0.1:8081/status                   # "exposures_dropped": 0
# Read the topic from its start: two events. It stops by itself after 8 seconds without a new one.
docker compose exec -e KAFKA_HEAP_OPTS=-Xmx64m kafka /opt/kafka/bin/kafka-console-consumer.sh \
  --bootstrap-server localhost:9092 --topic flagpole.exposures --from-beginning --timeout-ms 8000
```

The Node demo takes `--agent` and does the same. A client remembers which users it has reported, so a user is reported once per process; after a restart, or from a second pod, the same user is reported again, and Kafka itself may deliver a message twice. Removing those repeats is the consumer's job.

Start the server with `-kafka` and it also runs that consumer. It reads the topic in batches of up to 500 and stores each batch in the table `exposures`, whose primary key is the experiment and the unit ID: a pair that is already there is left alone. Only then does it tell Kafka how far it has read. If it stops between the two steps, it reads that batch again after a restart, and storing it again changes nothing.

```bash
go run ./cmd/server -kafka 127.0.0.1:9092    # instead of `make run`
curl 127.0.0.1:8080/v1/exposures             # users per variant: user-1 and user-2 from above, each once
curl '127.0.0.1:8000/variant?user=user-3'
curl 127.0.0.1:8080/v1/exposures             # one more, a moment later
docker compose exec postgres psql -U flagpole -c 'SELECT experiment, variant, unit_id, exposed_at FROM exposures'
```

The last command is how an analysis tool would read the result: one row per user and experiment, with the variant and the time of the first event that arrived. The status page has an Exposures table with the same counts.

### On a local Kubernetes cluster

This needs Docker, [kind](https://kind.sigs.k8s.io) and kubectl. It creates a one-node cluster named `flagpole` with Postgres, MinIO, Kafka, the server, the status page, five pods of the Go demo and two of the Node demo. In each demo pod the agent runs as a sidecar and shares a volume with the demo container.

```bash
make kind-up      # create the cluster, build the images, deploy; a few minutes the first time
make kind-smoke   # apply a change, check every demo pod serves it, check Go and Node agree on a flag and an experiment, check that ten new users assigned by several pods are stored once each, apply a change in stages and roll it back, then start a new pod with the server scaled to zero
make kind-smoke-badconfig   # the health gate: a healthy staged change finishes by itself, then an empty greeting stops at the first stage and is rolled back; about three minutes
make kind-down    # delete the cluster
```

While the cluster is up, the server is on `127.0.0.1:18080` and the status page on `http://127.0.0.1:13000`. Run `make kind-smoke` again and watch the rows move to the new version, and the flag `demo/new_checkout` change its rollout. The smoke test creates its own token inside the cluster and owns the `demo` tenant there. Run `make kind-smoke-badconfig` with the page open and the Rollouts table shows each stage, then the rollback and the pod that caused it, while the Fleet table shows that pod's service as unhealthy.

The manifests are in [`k8s/`](k8s/demo.yaml); `demo.yaml` and `demo-node.yaml` are the ones with the sidecar.
