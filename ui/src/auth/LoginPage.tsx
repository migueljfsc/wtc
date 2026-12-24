import { useState } from "react";
import { useAuth } from "@/auth/AuthProvider";
import { Logo } from "@/components/Logo";
import { Notice } from "@/components/Page";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { config } from "@/lib/config";

export function LoginPage() {
  const { login, rejected } = useAuth();
  const [token, setToken] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const ok = await login(token.trim());
      if (!ok) setError("The server didn’t accept this token. Check that you copied all of it.");
    } catch {
      setError(
        `Can’t reach the wtc server at ${config.apiBaseUrl || "this address"}. Check that it’s running and allows this page in its CORS settings.`,
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="mx-auto flex min-h-screen w-full max-w-xs flex-col justify-center gap-8 p-4">
      <Logo />
      <div>
        <h1 className="text-[22px] leading-tight font-semibold tracking-tight">See what changed, and where</h1>
        <p className="mt-2 text-muted-foreground">
          Sign in with an API token. Whoever runs this wtc server sets them in its config, under{" "}
          <span className="font-medium text-foreground">auth.api_tokens</span>.
        </p>
      </div>
      <form onSubmit={onSubmit} className="flex flex-col gap-3">
        <Input
          type="password"
          autoFocus
          autoComplete="current-password"
          placeholder="API token"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          aria-label="API token"
        />
        {rejected && !error && <Notice tone="failed">The server no longer accepts the token you were using.</Notice>}
        {error && <Notice tone="failed">{error}</Notice>}
        <Button type="submit" disabled={!token.trim() || busy}>
          {busy ? "Signing in…" : "Sign in"}
        </Button>
      </form>
    </main>
  );
}
