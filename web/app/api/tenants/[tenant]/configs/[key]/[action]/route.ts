import { forward } from "../../../../../forward";

// The writes: advance, pause, rollback (with ?to=<version>) and override.
// The path is the server's own, and the server decides what is allowed.
export async function POST(
  req: Request,
  { params }: { params: Promise<{ tenant: string; key: string; action: string }> },
) {
  const { tenant, key, action } = await params;
  const to = new URL(req.url).searchParams.get("to");
  const path = [tenant, "configs", key, action].map(encodeURIComponent).join("/");
  return forward(`/v1/tenants/${path}${to ? `?to=${encodeURIComponent(to)}` : ""}`, req);
}
