// The browser asks a route of this app and the route asks the flagpole
// server. The server's address stays a setting of this app, and the browser
// only ever talks to the origin that served the page.
export async function forward(path: string): Promise<Response> {
  const server = process.env.FLAGPOLE_SERVER ?? "http://127.0.0.1:8080";
  try {
    const res = await fetch(server + path, { cache: "no-store" });
    return new Response(await res.text(), {
      status: res.status,
      headers: { "Content-Type": "application/json" },
    });
  } catch {
    return Response.json({ error: "cannot reach the flagpole server" }, { status: 502 });
  }
}
