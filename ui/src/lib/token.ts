// The bearer token is a value from the server's auth.api_tokens or auth.read_tokens. v1 has no
// user login — the token IS the credential — so it lives in localStorage and
// rides every API request as a bearer header.
const TOKEN_KEY = "wtc.token";

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY);
}

export function setToken(token: string): void {
  localStorage.setItem(TOKEN_KEY, token);
}

export function clearToken(): void {
  localStorage.removeItem(TOKEN_KEY);
}

const listeners = new Set<() => void>();

/** Calls `listener` when the server stops accepting the stored token. */
export function onTokenRejected(listener: () => void): () => void {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

/** The server answered 401 to a request sent with `sent`. */
export function rejectToken(sent: string | null): void {
  if (sent === null || sent !== getToken()) return; // already replaced or gone
  clearToken();
  listeners.forEach((listener) => listener());
}

/** Reads the answer to a token check. Anything but yes or no is the server's trouble. */
export function tokenAccepted(status: number): boolean {
  if (status >= 200 && status < 300) return true;
  if (status === 401) return false;
  throw new Error(`token check failed: ${status}`);
}
