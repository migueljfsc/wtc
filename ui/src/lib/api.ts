import createClient from "openapi-fetch";
import type { paths } from "@/api/schema";
import { getToken, rejectToken, tokenAccepted } from "@/lib/token";

// One typed client for the whole app, talking to the server that the page came
// from. The bearer token is injected per-request from localStorage via middleware.
export const api = createClient<paths>();

api.use({
  onRequest({ request }) {
    const token = getToken();
    if (token) {
      request.headers.set("Authorization", `Bearer ${token}`);
    }
    return request;
  },
  onResponse({ request, response }) {
    if (response.status === 401) rejectToken(request.headers.get("Authorization")?.replace("Bearer ", "") ?? null);
  },
});

/**
 * verifyToken calls the auth-check endpoint with a candidate token (not the
 * stored one) and resolves true when the server accepts it. Rejects when the
 * server can't tell. Used by the login screen before persisting the token.
 */
export async function verifyToken(token: string): Promise<boolean> {
  const res = await fetch("/api/v1/auth/verify", {
    headers: { Authorization: `Bearer ${token}` },
  });
  return tokenAccepted(res.status);
}
