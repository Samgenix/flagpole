"use client";

import { REFRESH_MS, usePolled } from "./use-polled";

// One row of GET /v1/fleet on the flagpole server.
type Pod = {
  pod: string;
  tenants: string[];
  cursor: number; // the last change the pod has stored: a config version or a rollout step
  last_seen: string; // when its latest poll reached the server
  stale: boolean; // the server has not heard from it for several polls
  failed: number; // polls in a row in which its agent reported the service unhealthy
};

export default function FleetTable() {
  const { data, failed } = usePolled<{ pods: Pod[] }>("/api/fleet");
  const pods = data ? data.pods : null; // null until the first answer

  return (
    <section aria-labelledby="fleet-heading">
      <h2 id="fleet-heading">Fleet</h2>

      {failed && (
        <p role="alert" className="problem">
          Cannot reach the flagpole server.
          {pods ? " The table shows the last list received." : ""} Trying again
          every {REFRESH_MS / 1000} seconds.
        </p>
      )}

      {/* Read out by screen readers only when the sentence changes. */}
      <p aria-live="polite">{pods ? summary(pods) : failed ? "" : "Loading…"}</p>

      {pods && pods.length > 0 && (
        // tabIndex: a keyboard user can focus the box and scroll it with the arrow keys.
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="fleet-caption">
          <table>
            <caption id="fleet-caption">Pods and the config version each holds</caption>
            <thead>
              <tr>
                <th scope="col">Pod</th>
                <th scope="col">Tenants</th>
                <th scope="col" className="number">Version</th>
                <th scope="col">Last poll</th>
                <th scope="col">Status</th>
              </tr>
            </thead>
            <tbody>
              {pods.map((p) => (
                <tr key={p.pod} className={p.stale ? "stale" : undefined}>
                  <th scope="row">{p.pod}</th>
                  <td>{p.tenants.join(", ")}</td>
                  <td className="number">{p.cursor}</td>
                  <td>
                    <time dateTime={p.last_seen}>
                      {new Date(p.last_seen).toLocaleTimeString()}
                    </time>
                  </td>
                  <td className={!p.stale && p.failed > 0 ? "problem" : undefined}>{status(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="note">
        Version is the sequence number of the newest change the pod has stored:
        a config version, or a step of a staged rollout the pod is part of.
        While a change is rolling out, the pods outside its stage stay at the
        older number. A pod is stale after 30 seconds without a poll and leaves
        the list after 10 minutes. The table refreshes every{" "}
        {REFRESH_MS / 1000} seconds.
      </p>
    </section>
  );
}

// status is a pod's state in words. The agent's health report is what the
// health gate reads when a change is being rolled out.
function status(p: Pod): string {
  if (p.stale) {
    return "stale: stopped polling";
  }
  if (p.failed > 0) {
    return `live; service unhealthy for ${p.failed} ${p.failed === 1 ? "poll" : "polls"} in a row`;
  }
  return "live";
}

// summary is one sentence for the whole fleet, e.g.
// "5 pods: 4 live, 1 stale. 3 at version 12, 2 at version 11."
function summary(pods: Pod[]): string {
  if (pods.length === 0) {
    return "No pod has polled the server in the last 10 minutes.";
  }
  const stale = pods.filter((p) => p.stale).length;

  const perVersion = new Map<number, number>();
  for (const p of pods) {
    perVersion.set(p.cursor, (perVersion.get(p.cursor) ?? 0) + 1);
  }
  const versions = [...perVersion.entries()]
    .sort((a, b) => b[0] - a[0]) // newest version first
    .map(([version, count]) => `${count} at version ${version}`)
    .join(", ");

  const count = pods.length === 1 ? "1 pod" : `${pods.length} pods`;
  return `${count}: ${pods.length - stale} live, ${stale} stale. ${versions}.`;
}
