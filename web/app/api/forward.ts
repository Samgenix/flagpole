// The browser asks a route of this app and the route asks the flagpole
// server. The server's address stays a setting of this app, and the browser
// only ever talks to the origin that served the page.
//
// from is the browser's request when its method, body and token should go
// along: every write, and the audit log. The token is passed on as it came
// and is never kept or logged here.
export async function forward(path: string, from?: Request): Promise<Response> {
  const server = process.env.FLAGPOLE_SERVER ?? "http://127.0.0.1:8080";
  const token = from?.headers.get("Authorization");
  try {
    const res = await fetch(server + path, {
      cache: "no-store",
      method: from?.method ?? "GET",
      headers: token ? { Authorization: token } : {},
      body: from && from.method !== "GET" ? await from.text() : undefined,
    });
    // A refusal is a sentence in plain text; everything else is JSON.
    return new Response(await res.text(), {
      status: res.status,
      headers: { "Content-Type": res.headers.get("Content-Type") ?? "application/json" },
    });
  } catch {
    return new Response("cannot reach the flagpole server", { status: 502 });
  }
}
