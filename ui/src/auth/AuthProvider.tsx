import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { verifyToken } from "@/lib/api";
import { clearToken, getToken, onTokenRejected, setToken } from "@/lib/token";

interface AuthState {
  isAuthenticated: boolean;
  /** The server stopped accepting the token this browser was signed in with. */
  rejected: boolean;
  /** Validates a token against the server, persisting it on success. */
  login: (token: string) => Promise<boolean>;
  logout: () => void;
}

const AuthContext = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [authed, setAuthed] = useState<boolean>(() => getToken() !== null);
  const [rejected, setRejected] = useState(false);
  const qc = useQueryClient();

  useEffect(
    () =>
      onTokenRejected(() => {
        setAuthed(false);
        setRejected(true);
        qc.clear();
      }),
    [qc],
  );

  const login = useCallback(async (token: string) => {
    const ok = await verifyToken(token);
    if (ok) {
      setToken(token);
      setAuthed(true);
      setRejected(false);
    }
    return ok;
  }, []);

  const logout = useCallback(() => {
    clearToken();
    setAuthed(false);
    qc.clear();
  }, [qc]);

  const value = useMemo<AuthState>(
    () => ({ isAuthenticated: authed, rejected, login, logout }),
    [authed, rejected, login, logout],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

// eslint-disable-next-line react-refresh/only-export-components
export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return ctx;
}
