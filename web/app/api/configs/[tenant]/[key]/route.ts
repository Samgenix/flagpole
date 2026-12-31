import { forward } from "../../../forward";

// One config's history.
export async function GET(_: Request, { params }: { params: Promise<{ tenant: string; key: string }> }) {
  const { tenant, key } = await params;
  return forward(`/v1/configs/${encodeURIComponent(tenant)}/${encodeURIComponent(key)}`);
}
