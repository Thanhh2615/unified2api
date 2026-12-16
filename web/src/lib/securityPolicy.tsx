import { createContext, useContext, useMemo, type ReactNode } from "react";
import { ApiError } from "./api";

export interface SecurityPolicyContextValue {
  requireReauthForReveal: boolean;
  setRequireReauthForReveal: (next: boolean) => void;
}

const DEFAULT_SECURITY_POLICY: SecurityPolicyContextValue = {
  requireReauthForReveal: true,
  setRequireReauthForReveal: () => {},
};

export const SecurityPolicyContext =
  createContext<SecurityPolicyContextValue>(DEFAULT_SECURITY_POLICY);

export function SecurityPolicyProvider({
  requireReauthForReveal,
  setRequireReauthForReveal,
  children,
}: {
  requireReauthForReveal: boolean;
  setRequireReauthForReveal: (next: boolean) => void;
  children: ReactNode;
}) {
  const value = useMemo<SecurityPolicyContextValue>(
    () => ({ requireReauthForReveal, setRequireReauthForReveal }),
    [requireReauthForReveal, setRequireReauthForReveal],
  );

  return (
    <SecurityPolicyContext.Provider value={value}>
      {children}
    </SecurityPolicyContext.Provider>
  );
}

export function useSecurityPolicy(): SecurityPolicyContextValue {
  try {
    return useContext(SecurityPolicyContext);
  } catch {
    return DEFAULT_SECURITY_POLICY;
  }
}

export function isReauthRequiredError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 400 || err.status === 403);
}
