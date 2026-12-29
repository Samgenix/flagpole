# flagpole

A dynamic config, feature flag and experiment assignment platform: change how a running service behaves through a Git change, delivered to every Kubernetes pod by a sidecar agent.

**Status: in progress.** The server stores config versions in Postgres and serves the change feed. The sidecar agent can fetch the feed and write it to SQLite, but its poll loop is not written yet, so it does not run; clients and rollout are not built yet. The README will carry measured results once they exist.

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

With the server running, write a config version and read the change feed:

```bash
curl -X PUT 127.0.0.1:8080/v1/configs/checkout/timeout_ms -d '{"schema":{"type":"number"},"value":250,"author":"me"}'
curl '127.0.0.1:8080/v1/changes?tenants=checkout&after=0'
```

The feed answers with the versions after `after` and a `cursor` to pass as `after` next time.
