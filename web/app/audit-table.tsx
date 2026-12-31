"use client";

import { useToken } from "./token";
import { REFRESH_MS, usePolled } from "./use-polled";

// One row of GET /v1/audit on the flagpole server.
type Entry = {
  id: number;
  at: string;
  person: string;
  tenant: string;
  path: string; // apply, override, advance, pause, rollback, or gate for the health gate
  outcome: "accepted" | "rejected";
  detail: string;
};

const SHOWN = 100;

export default function AuditTable() {
  const token = useToken();
  return (
    <section aria-labelledby="audit-heading">
      <h2 id="audit-heading">Audit log</h2>
      {token ? <Entries token={token} /> : <p>Sign in at the top of the page to read the audit log.</p>}
      <p className="note">
        Every change the server accepted or refused once it knew who asked:
        who, when, which tenant, through which path, and what happened. A
        request without a valid token names nobody and is not listed. The
        server gives the log to anyone with a valid token.
      </p>
    </section>
  );
}

function Entries({ token }: { token: string }) {
  const { data, failed } = usePolled<{ entries: Entry[] }>("/api/audit", token);
  // The server lists oldest first; the page shows the newest.
  const rows = data ? data.entries.slice(-SHOWN).reverse() : null;

  return (
    <>
      {failed && (
        <p role="alert" className="problem">
          Cannot read the audit log: the server is unreachable or no longer
          accepts this token. Trying again every {REFRESH_MS / 1000} seconds.
        </p>
      )}

      <p aria-live="polite">
        {data
          ? `${data.entries.length} ${data.entries.length === 1 ? "entry" : "entries"}${data.entries.length > SHOWN ? `; the newest ${SHOWN} are shown` : ""}.`
          : failed ? "" : "Loading…"}
      </p>

      {rows && rows.length > 0 && (
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="audit-caption">
          <table>
            <caption id="audit-caption">Accepted and refused changes, newest first</caption>
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">Who</th>
                <th scope="col">Tenant</th>
                <th scope="col">Path</th>
                <th scope="col">Outcome</th>
                <th scope="col">What happened</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((e) => (
                <tr key={e.id}>
                  <td><time dateTime={e.at}>{new Date(e.at).toLocaleString()}</time></td>
                  <td>{e.person}</td>
                  <td>{e.tenant}</td>
                  <td>{e.path === "override" ? <strong>override</strong> : e.path}</td>
                  <td className={e.outcome === "rejected" ? "problem" : undefined}>{e.outcome}</td>
                  <td className="wrap">{e.detail}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}
