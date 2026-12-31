"use client";

import { useState } from "react";
import { REFRESH_MS, usePolled } from "./use-polled";

// One row of GET /v1/configs on the flagpole server: a config at its latest version.
type Config = {
  seq: number;
  tenant: string;
  key: string;
  schema: { type: string };
  value: unknown;
  author: string;
  created_at: string;
};

// One row of GET /v1/configs/{tenant}/{key}: a version and what it changed.
type Version = Config & {
  rollout: "" | "active" | "paused" | "done" | "rolled_back";
  changed: string[]; // against the version before; empty for the first
};

export default function ConfigsTable() {
  const { data, failed } = usePolled<{ configs: Config[] }>("/api/configs");
  const rows = data ? data.configs : null; // null until the first answer
  const [open, setOpen] = useState(""); // "<tenant>/<key>" of the config whose history is shown
  const shown = rows?.find((c) => name(c) === open);

  return (
    <section aria-labelledby="configs-heading">
      <h2 id="configs-heading">Configs</h2>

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
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="configs-caption">
          <table>
            <caption id="configs-caption">Every config and its current value</caption>
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Type</th>
                <th scope="col">Value</th>
                <th scope="col" className="number">Version</th>
                <th scope="col">Changed</th>
                <th scope="col">History</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr key={name(c)}>
                  <th scope="row">{name(c)}</th>
                  <td>{c.schema.type}</td>
                  <td className="wrap">
                    <code>{JSON.stringify(c.value)}</code>
                  </td>
                  <td className="number">{c.seq}</td>
                  <td>
                    <time dateTime={c.created_at}>{new Date(c.created_at).toLocaleString()}</time>
                    {" by "}
                    {c.author}
                  </td>
                  <td>
                    <button
                      type="button"
                      aria-expanded={open === name(c)}
                      aria-controls="config-detail"
                      aria-label={`History of ${name(c)}`}
                      onClick={() => setOpen(open === name(c) ? "" : name(c))}
                    >
                      {open === name(c) ? "Hide" : "Show"}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div id="config-detail">
        {shown && <Detail key={open} config={shown} />}
      </div>

      <p className="note">
        The files in Git are the source of truth: <code>flagpole apply</code>{" "}
        is how a config changes. The table refreshes every{" "}
        {REFRESH_MS / 1000} seconds.
      </p>
    </section>
  );
}

// Detail is one config's history.
function Detail({ config }: { config: Config }) {
  const id = name(config);
  const { data, failed } = usePolled<{ versions: Version[] }>(`/api/configs/${config.tenant}/${config.key}`);

  return (
    <>
      <h3 id="history-heading" tabIndex={-1}>History of {id}</h3>
      {failed && <p role="alert" className="problem">Cannot read the history. Trying again every {REFRESH_MS / 1000} seconds.</p>}
      {data && (
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="history-caption">
          <table>
            <caption id="history-caption">Every version of {id}, newest first</caption>
            <thead>
              <tr>
                <th scope="col" className="number">Version</th>
                <th scope="col">Value</th>
                <th scope="col">Changed against the version before</th>
                <th scope="col">When and who</th>
                <th scope="col">Delivery</th>
              </tr>
            </thead>
            <tbody>
              {data.versions.map((v, i) => (
                <tr key={v.seq}>
                  <th scope="row" className="number">{v.seq}</th>
                  <td className="wrap"><code>{JSON.stringify(v.value)}</code></td>
                  <td className="wrap">
                    {v.changed.length === 0
                      ? i === data.versions.length - 1 ? "first version" : "nothing: same schema and value"
                      : v.changed.map((line) => <div key={line}><code>{line}</code></div>)}
                  </td>
                  <td>
                    <time dateTime={v.created_at}>{new Date(v.created_at).toLocaleString()}</time>
                    {" by "}
                    {v.author}
                  </td>
                  <td className={v.rollout === "rolled_back" ? "problem" : undefined}>{delivery(v)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

const name = (c: Config) => `${c.tenant}/${c.key}`;

// delivery says how a version went to the pods.
function delivery(v: Version): string {
  switch (v.rollout) {
    case "":
      return "every pod at once";
    case "active":
      return "rolling out in stages";
    case "paused":
      return "rollout paused";
    case "done":
      return "in stages, to every pod";
    case "rolled_back":
      return "withdrawn: rolled back";
  }
}

// summary is one sentence for the whole table, e.g. "7 configs."
function summary(rows: Config[]): string {
  if (rows.length === 0) {
    return "No config has been applied.";
  }
  return `${rows.length} ${rows.length === 1 ? "config" : "configs"}.`;
}
