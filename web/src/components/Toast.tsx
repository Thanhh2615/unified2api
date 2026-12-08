import { createContext, useCallback, useContext, useState, type ReactNode } from "react";
import { AlertCircle, CheckCircle2, Info, X } from "lucide-react";

export type ToastTone = "info" | "ok" | "bad";

interface ToastItem {
  id: number;
  message: string;
  tone: ToastTone;
}

interface ToastContextValue {
  pushToast: (message: string, tone?: ToastTone) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);
let nextToastId = 1;

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);

  const dismiss = useCallback((id: number) => {
    setItems((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const pushToast = useCallback(
    (message: string, tone: ToastTone = "ok") => {
      const id = nextToastId++;
      setItems((prev) => [...prev.slice(-3), { id, message, tone }]);
      window.setTimeout(() => dismiss(id), 3600);
    },
    [dismiss],
  );

  return (
    <ToastContext.Provider value={{ pushToast }}>
      {children}
      <div
        aria-live="polite"
        className="fixed bottom-4 right-4 z-[60] flex flex-col gap-2 max-w-sm pointer-events-none"
      >
        {items.map((item) => (
          <div
            key={item.id}
            role="status"
            className="panel-surface pointer-events-auto flex items-center gap-2.5 px-3.5 py-2.5 text-[13px] shadow-[var(--shadow-md)]"
          >
            {item.tone === "ok" && <CheckCircle2 className="h-4 w-4 text-[var(--ok)] shrink-0" strokeWidth={1.75} />}
            {item.tone === "bad" && <AlertCircle className="h-4 w-4 text-[var(--bad)] shrink-0" strokeWidth={1.75} />}
            {item.tone === "info" && <Info className="h-4 w-4 text-[var(--accent-text)] shrink-0" strokeWidth={1.75} />}
            <span className="flex-1 text-[var(--text-1)] break-words">{item.message}</span>
            <button
              type="button"
              onClick={() => dismiss(item.id)}
              className="text-[var(--text-3)] hover:text-[var(--text-1)]"
              aria-label="Dismiss"
            >
              <X className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error("useToast must be used within ToastProvider");
  return ctx;
}
