import { forward } from "../forward";

// The server gives the audit log only to a person with a token, so the
// browser's token goes along.
export function GET(req: Request) {
  return forward("/v1/audit", req);
}
