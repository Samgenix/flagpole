"use client";

import { useEffect, useState } from "react";

// One row of GET /v1/fleet on the flagpole server.
type Pod = {
  pod: string;
  tenants: string[];
  cursor: number; // the last config version the pod has stored
  last_seen: string; // when its latest poll reached the server
  stale: boolean; // the server has not heard from it for several polls
};

const REFRESH_MS = 2000;

export default function FleetTable() {
  const [pods, setPods] = useState<Pod[] | null>(null); // null until the first answer
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let stopped = false;

    async function load() {
      try {
        const res = await fetch("/api/fleet", { cache: "no-store" });
        if (!res.ok) throw new Error(`status ${res.status}`);
        const body: { pods: Pod[] } = await res.json();
        if (stopped) return;
        setPods(body.pods);
        setFailed(false);
      } catch {
        // Keep showing the last list; the next tick tries again.
        if (!stopped) setFailed(true);
      }
    }

    load();
    const timer = setInterval(load, REFRESH_MS);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, []);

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
                  <td>{p.stale ? "stale: stopped polling" : "live"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="note">
        Version is the sequence number of the newest config version the pod has
        stored. A pod is stale after 30 seconds without a poll and leaves the
        list after 10 minutes. The table refreshes every {REFRESH_MS / 1000}{" "}
        seconds.
      </p>
    </section>
  );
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
