# flagpole

A dynamic config, feature flag and experiment assignment platform: change how a running service behaves through a Git change, delivered to every Kubernetes pod by a sidecar agent.

**Status: in progress.** Nothing runs yet beyond a local Postgres. The README will carry measured results once they exist.

- What is being built and what "done" means: [version.md](version.md)
- Every design choice, with its tradeoff: [DECISIONS.md](DECISIONS.md)
- The task list: [tasks/todo.md](tasks/todo.md)

This is a student rebuild of ideas from two Airbnb Engineering posts on Sitar, their dynamic configuration platform ([Feb 2026](https://medium.com/airbnb-engineering/safeguarding-dynamic-configuration-changes-at-scale-5aca5222ed68), [Jun 2026](https://medium.com/airbnb-engineering/sitar-agent-building-a-reliable-dynamic-configuration-sidecar-at-scale-b7e00c152068)). It is not affiliated with Airbnb.

## Run what exists

```bash
make up     # local Postgres on 127.0.0.1:5433
make test
make down
```
