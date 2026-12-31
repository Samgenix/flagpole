"use client";

import { REFRESH_MS, usePolled } from "./use-polled";
import { useWrite, type Write } from "./use-write";

// One row of GET /v1/rollouts on the flagpole server: a config version that
// goes, or went, to the pods in stages.
type Rollout = {
  seq: number; // the version being rolled out
  prev_seq: number; // the version it replaces
  tenant: string;
  key: string;
  percent: number; // the stage: 1, 10, 50 or 100
  state: "active" | "paused" | "done" | "rolled_back";
  detail: string; // the last thing that happened to it, in the server's words
  updated_at: string;
  pods: number; // live pods that subscribe to the tenant
  holding: number; // how many of them have reported holding this version
};

export default function RolloutsTable() {
  const { data, failed } = usePolled<{ rollouts: Rollout[] }>("/api/rollouts");
  const rows = data ? data.rollouts : null; // null until the first answer
  const { ask, ui } = useWrite();

  return (
    <section aria-labelledby="rollouts-heading">
      <h2 id="rollouts-heading">Rollouts</h2>

      {failed && (
        <p role="alert" className="problem">
          Cannot reach the flagpole server.
          {rows ? " The table shows the last list received." : ""} Trying again
          every {REFRESH_MS / 1000} seconds.
        </p>
      )}

      {/* Read out by screen readers only when the sentence changes. */}
      <p aria-live="polite">{rows ? summary(rows) : failed ? "" : "Loading…"}</p>

      {rows && rows.length > 0 && (
        // tabIndex: a keyboard user can focus the box and scroll it with the arrow keys.
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="rollouts-caption">
          <table>
            <caption id="rollouts-caption">Each staged change, its stage and its outcome, newest first</caption>
            <thead>
              <tr>
                <th scope="col">Config</th>
                <th scope="col" className="number">Version</th>
                <th scope="col">Stage</th>
                <th scope="col">Pods with it</th>
                <th scope="col">Outcome</th>
                <th scope="col">Last step</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.seq}>
                  <th scope="row">{r.tenant}/{r.key}</th>
                  <td className="number">{r.seq}</td>
                  <td>
                    {/* The bar repeats the number beside it; the label is for screen readers. */}
                    <progress value={r.percent} max={100} aria-label={`Stage of ${r.tenant}/${r.key} version ${r.seq}`} />{" "}
                    {r.percent}% of pods
                  </td>
                  <td>{r.holding} of {r.pods}</td>
                  <td className={r.state === "rolled_back" ? "problem" : undefined}>{outcome(r)}</td>
                  <td className="wrap">
                    {r.detail}
                    {", "}
                    <time dateTime={r.updated_at}>{new Date(r.updated_at).toLocaleTimeString()}</time>
                  </td>
                  <td>
                    <div className="buttons">
                      {/* Each label names its rollout, so a list of buttons read alone still makes sense. */}
                      {actions(r).map((a) => (
                        <button key={a.confirm} type="button" aria-label={`${a.confirm} ${r.tenant}/${r.key}`} onClick={() => ask(a)}>
                          {a.confirm}
                        </button>
                      ))}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {ui}

      <p className="note">
        A change to an existing config goes to 1%, 10%, 50% and then all of
        the pods. Each pod&apos;s agent asks its service whether it is healthy
        and reports the answer with every poll. While every pod in the stage
        reports healthy three times in a row, the server moves to the next
        stage by itself. When a pod in the stage fails three times in a row,
        the server gives every pod the old value back. A stage always reaches
        at least one pod, so in a small fleet the first stage is more than 1%.
        An owner of the tenant can advance, pause or roll back a rollout in
        progress from here; these are the same writes as the{" "}
        <code>flagpole</code> command makes.
        The table refreshes every {REFRESH_MS / 1000} seconds.
      </p>
    </section>
  );
}

// actions are the writes a rollout in progress accepts, each with the
// question the person confirms first. A rollout that has ended has none.
function actions(r: Rollout): Write[] {
  if (r.state !== "active" && r.state !== "paused") {
    return [];
  }
  const name = `${r.tenant}/${r.key}`;
  const path = `/api/tenants/${r.tenant}/configs/${r.key}/`;
  const advance: Write = {
    confirm: "Advance",
    path: path + "advance",
    question:
      r.percent === 100
        ? `End the rollout of ${name} version ${r.seq} as done? Every pod keeps the new value.`
        : `Advance ${name} version ${r.seq} from ${r.percent}% of pods to the next stage?${r.state === "paused" ? " This also resumes the paused rollout." : ""}`,
    done: `advanced ${name}.`,
  };
  const pause: Write = {
    confirm: "Pause",
    path: path + "pause",
    question: `Pause the rollout of ${name} version ${r.seq} at ${r.percent}% of pods? The server will no longer advance it by itself; it still rolls it back if a pod turns unhealthy.`,
    done: `paused ${name}.`,
  };
  const rollBack: Write = {
    confirm: "Roll back",
    path: path + "rollback",
    question: `Roll back ${name} version ${r.seq}? Every pod gets the value of version ${r.prev_seq} again, at once.`,
    done: `rolled back ${name}.`,
  };
  return r.state === "paused" ? [advance, rollBack] : [advance, pause, rollBack];
}

// outcome is a rollout's state in words.
function outcome(r: Rollout): string {
  switch (r.state) {
    case "active":
      return "rolling out";
    case "paused":
      return "paused: waiting for a person";
    case "done":
      return "done: every pod gets it";
    case "rolled_back":
      return `rolled back to version ${r.prev_seq}`;
  }
}

// summary is one sentence for the whole table, e.g. "1 rollout in progress."
function summary(rows: Rollout[]): string {
  if (rows.length === 0) {
    return "No change has been rolled out in stages yet.";
  }
  const running = rows.filter((r) => r.state === "active" || r.state === "paused").length;
  if (running === 0) {
    return "No rollout in progress.";
  }
  return `${running} ${running === 1 ? "rollout" : "rollouts"} in progress.`;
}
