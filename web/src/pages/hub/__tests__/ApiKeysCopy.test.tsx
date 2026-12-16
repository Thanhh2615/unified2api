import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { HubApiKeysPage } from "../ApiKeysPage";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { PromptModal } from "../../../components/ConfirmModal";
import type { APIKeyView } from "../../../types/hub";

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => hookState(initial),
    useMemo: (compute: () => unknown) => compute(),
    useCallback: (callback: unknown) => callback,
    useEffect: (effect: () => void) => pendingEffects.push(effect),
  };
});
vi.mock("../../../i18n", () => ({ useI18n: () => ({ locale: "en", t: (key: string) => key }) }));
vi.mock("../../../components/Toast", () => ({ useToast: () => ({ pushToast }) }));
vi.mock("../../../lib/securityPolicy", async (importOriginal) => {
  const original = await importOriginal<typeof import("../../../lib/securityPolicy")>();
  return {
    ...original,
    useSecurityPolicy: () => ({ requireReauthForReveal: true, setRequireReauthForReveal: () => {} }),
  };
});

const stateSlots: unknown[] = [];
const pendingEffects: Array<() => void> = [];
const pushToast = vi.fn();
let cursor = 0;

function hookState(initial: unknown) {
  const slot = cursor++;
  if (!(slot in stateSlots)) stateSlots[slot] = typeof initial === "function" ? initial() : initial;
  return [stateSlots[slot], (next: unknown) => {
    stateSlots[slot] = typeof next === "function" ? next(stateSlots[slot]) : next;
  }];
}

function collectElements(node: React.ReactNode): React.ReactElement<Record<string, unknown>>[] {
  if (Array.isArray(node)) return node.flatMap(collectElements);
  if (!React.isValidElement<Record<string, unknown>>(node)) return [];
  return [node, ...Object.values(node.props).flatMap((value) =>
    React.isValidElement(value) || Array.isArray(value) ? collectElements(value) : [],
  )];
}

function renderPage() {
  cursor = 0;
  pendingEffects.length = 0;
  return HubApiKeysPage();
}

const row: APIKeyView = {
  id: "key-1", name: "Personal", masked_key: "sk-***", scopes: ["*"], enabled: true,
  usage: { requests: 0, by_provider: {} },
};

function findPasswordPrompt(tree: React.ReactNode) {
  return collectElements(tree).find((element) => element.type === PromptModal && element.props.inputType === "password");
}

function openCopyPrompt() {
  const table = collectElements(renderPage()).find((element) => element.type === DataTable);
  const columns = table?.props.columns as ColumnDef<APIKeyView>[];
  const actions = columns.find((column) => column.key === "actions")?.render(row, 0);
  const button = collectElements(actions).find((element) => element.props.title === "hub.keys.copyRowTitle");
  if (typeof button?.props.onClick !== "function") throw new Error("Copy action not found");
  button.props.onClick();
  const prompt = findPasswordPrompt(renderPage());
  if (
    typeof prompt?.props.onSubmit !== "function" ||
    typeof prompt?.props.onCancel !== "function"
  ) {
    throw new Error("Password prompt not found");
  }
  return {
    onSubmit: prompt.props.onSubmit as (password: string) => void | Promise<void>,
    onCancel: prompt.props.onCancel as () => void,
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  stateSlots.length = 0;
  pendingEffects.length = 0;
  pushToast.mockClear();
});

describe("API key copy", () => {
  it("keeps a revealed key available for manual copying when clipboard access fails", async () => {
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("navigator", { clipboard: { writeText: async () => { throw new Error("clipboard denied"); } } });
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ id: "key-1", raw_key: "sk-revealed-test" }), {
      status: 200, headers: { "Content-Type": "application/json" },
    }));
    const { onSubmit } = openCopyPrompt();
    onSubmit("test-password");
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("common.copyFailed", "bad"));
    const elements = collectElements(renderPage());
    expect(elements.some((element) => element.props.children === "sk-revealed-test")).toBe(true);
  });

  it("copies the revealed key to clipboard cleanly on valid password", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ id: "key-1", raw_key: "sk-revealed-ok" }), {
      status: 200, headers: { "Content-Type": "application/json" },
    }));
    const { onSubmit } = openCopyPrompt();
    onSubmit("correct-password");
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("hub.keys.copiedKey", "ok"));
    expect(writeText).toHaveBeenCalledWith("sk-revealed-ok");
    const tree = renderPage();
    expect(findPasswordPrompt(tree)?.props.open).toBe(false);
    expect(collectElements(tree).some((element) => element.props.children === "sk-revealed-ok")).toBe(false);
  });

  it("surfaces error toast and refuses copy on wrong admin password", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "invalid_credentials", message: "Admin password is incorrect." } }), {
      status: 403, headers: { "Content-Type": "application/json" },
    }));
    const { onSubmit } = openCopyPrompt();
    onSubmit("wrong-password");
    await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("Admin password is incorrect.", "bad"));
    expect(writeText).not.toHaveBeenCalled();
    const prompt = findPasswordPrompt(renderPage());
    expect(prompt?.props.open).toBe(true);
    expect(prompt?.props.busy).toBe(false);
  });

  it("closes the password prompt on cancel without calling fetch", () => {
    const fetchSpy = vi.fn();
    vi.stubGlobal("window", { location: { origin: "http://localhost" } });
    vi.stubGlobal("fetch", fetchSpy);
    const { onCancel } = openCopyPrompt();
    expect(findPasswordPrompt(renderPage())?.props.open).toBe(true);
    onCancel();
    expect(findPasswordPrompt(renderPage())?.props.open).toBe(false);
    expect(fetchSpy).not.toHaveBeenCalled();
  });
});
