# flagpole

A dynamic config, feature flag and experiment assignment platform: change how a running service behaves through a Git change, delivered to every Kubernetes pod by a sidecar agent.

**Status: in progress.** The server stores config versions in Postgres and serves the change feed. The sidecar agent polls the feed and writes it to a SQLite file. A Go client library reads that file, and a demo service uses it. A command-line tool validates config files in CI and applies them to the server, which checks the caller's token against the tenant's owners and keeps an audit log. The server writes a snapshot per tenant to MinIO, and a new pod starts from it when the server is down. Feed answers are cached for 2 seconds. A read-only status page lists every pod and the version it holds. All of it runs on a local Kubernetes cluster with the agent as a sidecar in each demo pod. Client libraries in Go and TypeScript evaluate feature flags (targeting rules and a percentage rollout) and assign users to experiment variants inside the service, with no network call, and give the same user the same answer; one shared file of test cases is checked by both. The status page also lists every flag and experiment with its current state. Staged rollout and exposure events are not built yet. The README will carry measured results once they exist.

- What is being built and what "done" means: [version.md](version.md)
- Every design choice, with its tradeoff: [DECISIONS.md](DECISIONS.md)
- The task list: [tasks/todo.md](tasks/todo.md)

This is a student rebuild of ideas from two Airbnb Engineering posts on Sitar, their dynamic configuration platform ([Feb 2026](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68), [Jun 2026](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068)). It is not affiliated with Airbnb.

## Run what exists

```bash
make up     # local Postgres on 127.0.0.1:5433 and MinIO on 127.0.0.1:9000
make test   # starts both if needed, then runs the Go tests against them and the TypeScript tests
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
go run ./cmd/flagpole apply configs
curl 127.0.0.1:8000    # repeat for about 10 seconds
```

A feature flag is a config of type `flag`: a rollout percentage, and rules that decide the flag for users with certain attributes. [`configs/demo/new_checkout.yaml`](configs/demo/new_checkout.yaml) is at 10%, with a rule that turns it on for two countries. The client decides inside the service: it hashes the flag's name and the user ID into one of 10,000 buckets, and the flag is on when the bucket is below the rollout. Nothing is stored per user and nothing is asked over the network, so the same user gets the same answer in every pod. The demo answers `/flag` for a user:

```bash
curl '127.0.0.1:8000/flag?user=ada'                  # on: ada is in bucket 433, and 10% is buckets 0 to 999
curl '127.0.0.1:8000/flag?user=user-1'               # off: bucket 6742
curl '127.0.0.1:8000/flag?user=user-1&country=NG'    # on: the rule decides before the rollout
```

Change `rollout` to 70, apply, and `user-1` turns on. Raising a rollout only adds users; nobody who had the flag loses it. The expected bucket for known inputs is fixed in [`testvectors/`](testvectors/README.md), which also shows how to check one with `shasum`.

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

`user-10` is in bucket 5812 of this experiment, so it gets `green`. Change the weights to 60 and 40, apply, and it moves to `blue`: the users in buckets 5,000 to 5,999 change variant and nobody else does. [Decision 30](DECISIONS.md) says what that means for an experiment that is already running.

The status page has a second table, "Flags and experiments", with the rollout, rules and weights of each and the version that set them. It refreshes by itself, so the apply above shows there within 2 seconds. The same list is on the server:

```bash
curl 127.0.0.1:8080/v1/flags
```

### On a local Kubernetes cluster

This needs Docker, [kind](https://kind.sigs.k8s.io) and kubectl. It creates a one-node cluster named `flagpole` with Postgres, MinIO, the server, the status page, five pods of the Go demo and two of the Node demo. In each demo pod the agent runs as a sidecar and shares a volume with the demo container.

```bash
make kind-up      # create the cluster, build the images, deploy; a few minutes the first time
make kind-smoke   # apply a change, check every demo pod serves it, check Go and Node agree on a flag and an experiment, then start a new pod with the server scaled to zero
make kind-down    # delete the cluster
```

While the cluster is up, the server is on `127.0.0.1:18080` and the status page on `http://127.0.0.1:13000`. Run `make kind-smoke` again and watch the rows move to the new version, and the flag `demo/new_checkout` change its rollout. The smoke test creates its own token inside the cluster and owns the `demo` tenant there.

The manifests are in [`k8s/`](k8s/demo.yaml); `demo.yaml` and `demo-node.yaml` are the ones with the sidecar.
