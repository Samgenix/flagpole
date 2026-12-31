# flagpole

A dynamic config, feature flag and experiment assignment platform: change how a running service behaves through a Git change, delivered to every Kubernetes pod by a sidecar agent.

**Status: in progress.** The server stores config versions in Postgres and serves the change feed. The sidecar agent polls the feed and writes it to a SQLite file. A Go client library reads that file, and a demo service uses it. A command-line tool validates config files in CI. A read-only status page lists every pod and the version it holds. All of it runs on a local Kubernetes cluster with the agent as a sidecar in each demo pod. Flags, experiments and staged rollout are not built yet. The README will carry measured results once they exist.

- What is being built and what "done" means: [version.md](version.md)
- Every design choice, with its tradeoff: [DECISIONS.md](DECISIONS.md)
- The task list: [tasks/todo.md](tasks/todo.md)

This is a student rebuild of ideas from two Airbnb Engineering posts on Sitar, their dynamic configuration platform ([Feb 2026](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68), [Jun 2026](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068)). It is not affiliated with Airbnb.

## Run what exists

```bash
make up     # local Postgres on 127.0.0.1:5433
make test   # starts Postgres if needed, then runs every test against it
make run    # the server on 127.0.0.1:8080
make down
```

Configs are written as YAML files, one directory per tenant, with an `owners.yaml` beside them. [`configs/`](configs/) is a small example. The `flagpole` command checks every file against its schema and names the file and field of each problem. [GitHub Actions](.github/workflows/ci.yml) runs it, and the tests, on every pull request:

```bash
make validate    # go run ./cmd/flagpole validate configs
```

With the server running, write a config version and read the change feed:

```bash
curl -X PUT 127.0.0.1:8080/v1/configs/checkout/timeout_ms -d '{"schema":{"type":"number"},"value":250,"author":"me"}'
curl '127.0.0.1:8080/v1/changes?tenants=checkout&after=0'
```

The feed answers with the versions after `after` and a `cursor` to pass as `after` next time.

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

The Go client library in [`client/`](client/client.go) reads that file for a service. The demo service answers with the `greeting` config of the `demo` tenant, or `hello` when it is not set. Stop the agent above and start it for the demo's tenant, then start the demo:

```bash
go run ./cmd/agent -tenants demo
```

```bash
go run ./cmd/demo
```

Change the config and ask the demo again. The new greeting arrives after the agent's next poll, with no restart:

```bash
curl 127.0.0.1:8000
curl -X PUT 127.0.0.1:8080/v1/configs/demo/greeting -d '{"schema":{"type":"string"},"value":"good morning","author":"me"}'
curl 127.0.0.1:8000    # repeat for about 10 seconds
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

### On a local Kubernetes cluster

This needs Docker, [kind](https://kind.sigs.k8s.io) and kubectl. It creates a one-node cluster named `flagpole` with Postgres, the server, the status page and five demo pods. In each demo pod the agent runs as a sidecar and shares a volume with the demo container.

```bash
make kind-up      # create the cluster, build the images, deploy; a few minutes the first time
make kind-smoke   # change a config and check that every demo pod serves the new value
make kind-down    # delete the cluster
```

While the cluster is up, the server is on `127.0.0.1:18080` and the status page on `http://127.0.0.1:13000`. Change the greeting and watch the five rows move to the new version:

```bash
curl -X PUT 127.0.0.1:18080/v1/configs/demo/greeting -d '{"schema":{"type":"string"},"value":"good evening","author":"me"}'
```

The manifests are in [`k8s/`](k8s/demo.yaml); `demo.yaml` is the one with the sidecar.
