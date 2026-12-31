import { forward } from "../forward";

export const dynamic = "force-dynamic"; // never answer from a build-time cache

export function GET() {
  return forward("/v1/exposures");
}
