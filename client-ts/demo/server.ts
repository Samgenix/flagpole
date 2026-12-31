// A small Node service that shows configs in use, the twin of the Go demo in
// cmd/demo: it answers / with a greeting, /flag with a flag's state for one
// user and /variant with the user's variant of an experiment, all read
// through the flagpole client. /healthz says whether it can work with the
// configs it has.
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { parseArgs } from "node:util";

import { Client } from "../src/client.ts";

// What this service reads, all from the tenant "demo".
const TENANT = "demo";

export function handler(c: Client) {
  return (req: IncomingMessage, res: ServerResponse) => {
    const url = new URL(req.url ?? "/", "http://localhost");
    const user = url.searchParams.get("user") ?? "";
    res.setHeader("Content-Type", "text/plain; charset=utf-8");

    if (req.method !== "GET") {
      res.writeHead(405).end("GET only\n");
    } else if (url.pathname === "/") {
      // Read on every request: a change shows up without a restart.
      res.end(c.string(TENANT, "greeting", "hello") + "\n");
    } else if (url.pathname === "/healthz") {
      // Can this service do its job with the configs it has? The pod's agent
      // asks before each poll and tells the server. As in the Go demo,
      // "broken" is an empty greeting.
      if (c.string(TENANT, "greeting", "hello") === "") {
        res.writeHead(503).end("the greeting is empty: nothing to answer with\n");
      } else {
        res.end("ok\n");
      }
    } else if (url.pathname === "/flag") {
      // GET /flag?user=ada&country=NG answers on or off, as the Go demo does.
      const attributes = { country: url.searchParams.get("country") ?? "" };
      res.end(c.flag(TENANT, "new_checkout", user, attributes, false) ? "on\n" : "off\n");
    } else if (url.pathname === "/variant") {
      // GET /variant?user=ada answers with the user's variant of the
      // experiment, or "none" when there is no experiment.
      res.end(c.variant(TENANT, "button_color", user, "none") + "\n");
    } else {
      res.writeHead(404).end("not found\n");
    }
  };
}

// One JSON object per log line, like the Go programs.
function log(msg: string): void {
  console.error(JSON.stringify({ time: new Date().toISOString(), level: "INFO", msg }));
}

// Only when run as a program, not when the test imports handler.
if (import.meta.main) {
  const { values } = parseArgs({
    options: {
      db: { type: "string", default: "flagpole.db" }, // path of the SQLite file the agent writes
      addr: { type: "string", default: "127.0.0.1:8001" }, // address to listen on
      // Base URL of the agent in the same pod, e.g. http://127.0.0.1:8081, to
      // report experiment exposures to; empty reports none.
      agent: { type: "string", default: "" },
    },
  });
  const [host, port] = values.addr.split(":");

  const c = new Client(values.db, 1000, values.agent);
  createServer(handler(c)).listen(Number(port), host, () => {
    log(`reading ${values.db}; listening on ${values.addr}`);
  });
  // As process 1 in a container, Node ignores SIGTERM unless told what to do
  // with it, and Kubernetes would wait 30 seconds before killing the pod.
  process.on("SIGTERM", () => process.exit(0));
}
