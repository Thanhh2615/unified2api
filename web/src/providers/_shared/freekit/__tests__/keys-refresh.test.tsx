import { afterEach, expect, it, vi } from "vitest";
import * as React from "react";
import { App } from "../../../../App";
import * as hubApi from "../../../../lib/api";
import { AppSidebar } from "../../../../components/TopNav";
import { UnifiedKeysPage } from "../UnifiedKeysPage";
import { UnifiedModelsPage } from "../UnifiedModelsPage";
import { claudeApi } from "../../../claude/api";
import * as geminiApi from "../../../gemini/api";
import { codebuddyApi } from "../../../codebuddy/api";
import { chatgptApi } from "../../../chatgpt/api";
import * as api from "../api";
import { ProviderTabBar } from "../ProviderTabBar";
import { BulkActionBar } from "../BulkActionBar";
import { HubOverviewPage } from "../../../../pages/hub/OverviewPage";
import type { FreeKitKeyView } from "../types";

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => hookState(initial),
    useMemo: (compute: () => unknown) => compute(),
    useCallback: (callback: unknown) => callback,
    useRef: (value: unknown) => hookRef(value),
    useEffect: (effect: () => void) => pendingEffects.push(effect),
  };
});
vi.mock("../i18n", async (importOriginal) => ({
  ...await importOriginal<typeof import("../i18n")>(),
  useFreeKitI18n: () => ({ locale: "en", t: (key: string) => key }),
}));
vi.mock("../../../../i18n", () => ({
  useI18n: () => ({ locale: "en", t: (key: string) => key }),
  I18nProvider: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock("../../../../components/Toast", () => ({
  useToast: () => ({ pushToast }),
  ToastProvider: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock("../../../../lib/securityPolicy", async (importOriginal) => {
  const original = await importOriginal<typeof import("../../../../lib/securityPolicy")>();
  return {
    ...original,
    useSecurityPolicy: () => ({ requireReauthForReveal: true, setRequireReauthForReveal: () => {} }),
  };
});

const stateSlots: unknown[] = [];
const refSlots = new Map<number, { current: unknown }>();
const pendingEffects: Array<() => void> = [];
const pushToast = vi.fn();
let cursor = 0;
function hookRef(value: unknown) {
  const slot = cursor++;
  if (!refSlots.has(slot)) refSlots.set(slot, { current: value });
  return refSlots.get(slot);
}
function hookState(initial: unknown) {
  const slot = cursor++;
  if (!(slot in stateSlots)) stateSlots[slot] = typeof initial === "function" ? initial() : initial;
  return [stateSlots[slot], (value: unknown) => {
    stateSlots[slot] = typeof value === "function" ? value(stateSlots[slot]) : value;
  }];
}

function renderPage(initialProvider?: string) {
  cursor = 0;
  pendingEffects.length = 0;
  return UnifiedKeysPage({ initialProvider });
}

function collectElements(node: React.ReactNode): React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] {
  if (Array.isArray(node)) return node.flatMap(collectElements);
  if (!React.isValidElement<{ children?: React.ReactNode; [key: string]: unknown }>(node)) return [];
  const elements: React.ReactElement<{ children?: React.ReactNode; [key: string]: unknown }>[] = [node];
  for (const value of Object.values(node.props)) {
    if (React.isValidElement(value) || Array.isArray(value)) elements.push(...collectElements(value));
  }
  return elements;
}

const key = (id: string): FreeKitKeyView => ({
  id, name: id, masked_key: "***", weight: 1, enabled: true, status: "ok",
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  stateSlots.length = 0;
  refSlots.clear();
  pendingEffects.length = 0;
  pushToast.mockClear();
});

it("keeps an existing provider's keys and reports its error when a refresh partially fails", async () => {
  vi.stubGlobal("window", {
    location: { hash: "" }, localStorage: { getItem: () => null, setItem: () => {} },
    addEventListener: () => {}, removeEventListener: () => {}, setInterval: () => 1, clearInterval: () => {},
  });
  vi.stubGlobal("document", { hidden: false });
  vi.spyOn(claudeApi, "listAccounts").mockResolvedValue({ accounts: [{
    email: "claude@example.com", org_uuid: "org", status: "active", subscription_plan: "free",
    created_at: "", updated_at: "", usage: null, models: [],
  }] });
  vi.spyOn(geminiApi, "listGeminiCookies").mockResolvedValue({ items: [], total: 0, enabled: 0 });
  vi.spyOn(geminiApi, "listGeminiProxies").mockResolvedValue({ items: [] });
  vi.spyOn(codebuddyApi, "listAccounts").mockResolvedValue({ accounts: [] });
  vi.spyOn(chatgptApi, "listAccounts").mockResolvedValue({
    accounts: [], stats: { total: 0, enabled: 0, active: 0, rate_limited: 0, error_count: 0, by_plan: {} },
  });
  vi.spyOn(api.hubPoolApi, "getProxies").mockResolvedValue([]);
  vi.spyOn(api.hubBridgeApi, "getStatus").mockResolvedValue({
    paired: false, paired_count: 0, bridge_url: "", extension_path: "", recent_events: [],
  });
  let refresh = false;
  const createApi = api.createFreeKitApi;
  vi.spyOn(api, "createFreeKitApi").mockImplementation((pid) => ({
    ...createApi(pid),
    listKeys: async () => {
      if (pid === "openrouter" && refresh) throw new Error("upstream unavailable");
      return [key(pid === "cloudflare" && refresh ? "cf-new" : `${pid}-old`)];
    },
  }));

  renderPage();
  for (const effect of [...pendingEffects]) effect();
  await vi.waitFor(() => expect(collectElements(renderPage()).some((element) => element.props.children === "openrouter-old")).toBe(true));
  refresh = true;
  const refreshButton = collectElements(renderPage()).find((element) => element.props["aria-label"] === "common.refresh");
  expect(refreshButton).toBeDefined();
  if (typeof refreshButton?.props.onClick !== "function") throw new Error("Refresh button not found");

  const beforeSwitch = collectElements(renderPage());
  const firstCheckbox = beforeSwitch.find((element) => element.props["aria-label"] === "claude@example.com");
  if (typeof firstCheckbox?.props.onChange !== "function") throw new Error("Claude checkbox not found");
  firstCheckbox.props.onChange();
  const firstTabs = collectElements(renderPage()).find((element) => element.type === ProviderTabBar);
  if (typeof firstTabs?.props.onChange !== "function") throw new Error("Provider tabs not found");
  firstTabs.props.onChange("claude");
  const secondCheckbox = collectElements(renderPage()).find((element) => element.props["aria-label"] === "claude@example.com");
  if (typeof secondCheckbox?.props.onChange !== "function") throw new Error("Claude checkbox not found");
  secondCheckbox.props.onChange();
  const sameTabs = collectElements(renderPage()).find((element) => element.type === ProviderTabBar);
  if (typeof sameTabs?.props.onChange !== "function") throw new Error("Provider tabs not found");
  sameTabs.props.onChange("claude");
  expect(collectElements(renderPage()).find((element) => element.type === BulkActionBar)?.props.selectedCount).toBe(1);
  const allTabs = collectElements(renderPage()).find((element) => element.type === ProviderTabBar);
  if (typeof allTabs?.props.onChange !== "function") throw new Error("Provider tabs not found");
  allTabs.props.onChange("all");

  refreshButton.props.onClick();
  await vi.waitFor(() => expect(collectElements(renderPage()).some((element) => element.props.children === "cf-new")).toBe(true));
  const elements = collectElements(renderPage());
  expect(elements.some((element) => element.props.children === "openrouter-old")).toBe(true);
  const alert = elements.find((element) => element.props.role === "alert");
  expect(alert).toBeDefined();
  expect(JSON.stringify(alert)).toContain("upstream unavailable");

  const checkbox = elements.find((element) => element.props["aria-label"] === "claude@example.com");
  if (typeof checkbox?.props.onChange !== "function") throw new Error("Claude checkbox not found");
  checkbox.props.onChange();
  const selectedBar = collectElements(renderPage()).find((element) => element.type === BulkActionBar);
  expect(selectedBar?.props.selectedCount).toBe(1);
  const tabs = collectElements(renderPage()).find((element) => element.type === ProviderTabBar);
  if (typeof tabs?.props.onChange !== "function") throw new Error("Provider tabs not found");
  tabs.props.onChange("cloudflare");
  const changedBar = collectElements(renderPage()).find((element) => element.type === BulkActionBar);
  expect(changedBar?.props.selectedCount).toBe(0);

  const restoredTabs = collectElements(renderPage()).find((element) => element.type === ProviderTabBar);
  if (typeof restoredTabs?.props.onChange !== "function") throw new Error("Provider tabs not found");
  restoredTabs.props.onChange("all");
  const propCheckbox = collectElements(renderPage()).find((element) => element.props["aria-label"] === "claude@example.com");
  if (typeof propCheckbox?.props.onChange !== "function") throw new Error("Claude checkbox not found");
  propCheckbox.props.onChange();
  renderPage("cloudflare");
  const routeEffect = pendingEffects[0];
  if (!routeEffect) throw new Error("Provider route effect not found");
  routeEffect();
  const routeBar = collectElements(renderPage("cloudflare")).find((element) => element.type === BulkActionBar);
  expect(routeBar?.props.selectedCount).toBe(0);
});

function renderModels(initialProvider?: string) {
  cursor = 0;
  pendingEffects.length = 0;
  return UnifiedModelsPage({ initialProvider });
}

it("reports failed provider model refreshes instead of a success toast", async () => {
  vi.stubGlobal("window", { localStorage: { getItem: () => null, setItem: () => {} } });
  vi.spyOn(claudeApi, "listAccounts").mockResolvedValue({ accounts: [] });
  vi.spyOn(geminiApi, "listGeminiModels").mockResolvedValue({ object: "list", data: [], total: 0 });
  const modelResponse = { models: [], new_models_default: "expose" as const, exclude_models: [], expose_models: [] };
  vi.spyOn(codebuddyApi, "listModels").mockResolvedValue(modelResponse);
  vi.spyOn(chatgptApi, "getModels").mockResolvedValue(modelResponse);
  vi.spyOn(codebuddyApi, "refreshModelsCatalog").mockImplementation(async () => {
    if (failAll) throw new Error("CodeBuddy unavailable");
    return modelResponse;
  });
  vi.spyOn(chatgptApi, "refreshModels").mockImplementation(async () => {
    if (failAll) throw new Error("ChatGPT unavailable");
    return { ok: true, count: 0, models: [] };
  });
  const createApi = api.createFreeKitApi;
  let failRefresh = true;
  let failLoad = false;
  let failAll = false;
  vi.spyOn(api, "createFreeKitApi").mockImplementation((pid) => ({
    ...createApi(pid),
    listModels: async () => {
      if (pid === "openrouter" && failLoad) throw new Error("readback unavailable");
      return [];
    },
    refreshModels: async () => {
      if (failAll || (pid === "openrouter" && failRefresh)) throw new Error("catalog unavailable");
      return [];
    },
  }));
  renderModels();
  for (const effect of [...pendingEffects]) effect();
  await vi.waitFor(() => {
    const sync = collectElements(renderModels()).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
    expect(sync?.props.disabled).toBe(false);
  });

  const allSuccess = collectElements(renderModels()).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  if (typeof allSuccess?.props.onClick !== "function") throw new Error("Sync button not found");
  // First prove the success path before simulating upstream failure.
  failRefresh = false;
  allSuccess.props.onClick();
  await vi.waitFor(() => expect(pushToast).toHaveBeenCalledWith("freekit.models.synced", "ok"));
  pushToast.mockClear();
  failRefresh = true;
  const sync = collectElements(renderModels()).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  if (typeof sync?.props.onClick !== "function") throw new Error("Sync button not found");
  sync.props.onClick();
  await vi.waitFor(() => expect(pushToast).toHaveBeenCalled());
  expect(pushToast).toHaveBeenCalledWith(expect.stringContaining("openrouter"), "bad");
  expect(pushToast).not.toHaveBeenCalledWith("freekit.models.synced", "ok");

  pushToast.mockClear();
  failAll = true;
  const allFailed = collectElements(renderModels()).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  if (typeof allFailed?.props.onClick !== "function") throw new Error("Sync button not found");
  allFailed.props.onClick();
  await vi.waitFor(() => expect(pushToast).toHaveBeenCalled());
  expect(pushToast).toHaveBeenCalledWith(expect.stringContaining("CodeBuddy unavailable"), "bad");
  expect(pushToast).not.toHaveBeenCalledWith("freekit.models.synced", "ok");
  failAll = false;

  pushToast.mockClear();
  failRefresh = false;
  failLoad = true;
  const secondSync = collectElements(renderModels()).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  if (typeof secondSync?.props.onClick !== "function") throw new Error("Sync button not found");
  secondSync.props.onClick();
  await vi.waitFor(() => expect(pushToast).toHaveBeenCalled());
  expect(pushToast).toHaveBeenCalledWith(expect.stringContaining("readback unavailable"), "bad");
  expect(pushToast).not.toHaveBeenCalledWith("freekit.models.synced", "ok");
});

it("surfaces CodeBuddy catalog_error on load and sync instead of showing ok toast", async () => {
  vi.stubGlobal("window", { localStorage: { getItem: () => null, setItem: () => {} } });
  vi.spyOn(claudeApi, "listAccounts").mockResolvedValue({ accounts: [] } as never);
  vi.spyOn(geminiApi, "listGeminiModels").mockResolvedValue({ object: "list", data: [] } as never);
  vi.spyOn(chatgptApi, "getModels").mockResolvedValue({
    models: [],
    new_models_default: "expose",
    exclude_models: [],
    expose_models: [],
  } as never);
  vi.spyOn(chatgptApi, "refreshModels").mockResolvedValue({ ok: true, count: 0, models: [] } as never);
  vi.spyOn(codebuddyApi, "listModels").mockResolvedValue({
    models: [],
    new_models_default: "expose",
    exclude_models: [],
    expose_models: [],
    catalog_error: "model discovery returned HTTP 401",
  } as never);
  vi.spyOn(codebuddyApi, "refreshModelsCatalog").mockResolvedValue({
    models: [],
    new_models_default: "expose",
    exclude_models: [],
    expose_models: [],
    catalog_error: "model discovery returned HTTP 401",
  } as never);
  const createApi = api.createFreeKitApi;
  vi.spyOn(api, "createFreeKitApi").mockImplementation((pid) => ({
    ...createApi(pid),
    listModels: async () => [],
    refreshModels: async () => [],
  }));

  renderModels("codebuddy");
  for (const effect of [...pendingEffects]) effect();
  await vi.waitFor(() => {
    const elements = collectElements(renderModels("codebuddy"));
    const alert = elements.find((el) => el.props.role === "alert");
    expect(alert).toBeTruthy();
  });

  const sync = collectElements(renderModels("codebuddy")).find(
    (element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"),
  );
  if (typeof sync?.props.onClick !== "function") throw new Error("Sync button not found");
  sync.props.onClick();
  await vi.waitFor(() => expect(pushToast).toHaveBeenCalled());
  expect(pushToast).toHaveBeenCalledWith(expect.stringContaining("model discovery returned HTTP 401"), "bad");
  expect(pushToast).not.toHaveBeenCalledWith("freekit.models.synced", "ok");
});

it("disables catalog refresh for providers without a refresh operation", () => {
  vi.stubGlobal("window", { localStorage: { getItem: () => null, setItem: () => {} } });
  renderModels("claude");
  // Mark the initial load complete without running external requests.
  stateSlots[6] = false;
  const sync = collectElements(renderModels("claude")).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  expect(sync?.props.disabled).toBe(true);
  stateSlots.length = 0;
  refSlots.clear();
  renderModels("gemini");
  stateSlots[6] = false;
  const geminiSync = collectElements(renderModels("gemini")).find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "freekit.models.sync"));
  expect(geminiSync?.props.disabled).toBe(true);
});

it("renders a new shared overview snapshot without starting a second poller", () => {
  const setIntervalSpy = vi.fn();
  vi.stubGlobal("window", { location: { origin: "http://localhost" }, setInterval: setIntervalSpy });
  const shared = {
    onNavigate: () => {},
    data: null,
    loading: false,
    error: "",
    onRefresh: vi.fn(),
  };
  const renderOverview = () => {
    cursor = 0;
    pendingEffects.length = 0;
    return HubOverviewPage(shared);
  };
  const first = collectElements(renderOverview());
  expect(first.some((element) => element.props.children === "hub.overview.attentionAllClear")).toBe(false);
  expect(first.some((element) => element.props.children === "hub.overview.attentionLoading")).toBe(true);
  for (const effect of [...pendingEffects]) effect();
  expect(setIntervalSpy).not.toHaveBeenCalled();
  const refresh = first.find((element) => element.props.onClick && collectElements(element).some((child) => child.props.children === "common.refresh"));
  if (typeof refresh?.props.onClick !== "function") throw new Error("Overview refresh not found");
  refresh.props.onClick();
  expect(shared.onRefresh).toHaveBeenCalledOnce();
});

it("does not reuse a previous session's in-flight overview request after login", async () => {
  let resolveOld: (value: unknown) => void = () => {};
  const oldRequest = new Promise<unknown>((resolve) => { resolveOld = resolve; });
  const apiSpy = vi.spyOn(hubApi, "apiRequest");
  let overviewCalls = 0;
  apiSpy.mockImplementation(async (url) => {
    if (url === "/api/hub/overview") {
      overviewCalls += 1;
      return overviewCalls === 1 ? oldRequest : { status: "new session" };
    }
    if (url === "/api/hub/auth/logout") return {};
    return {};
  });
  const timers: Array<{ callback: () => void; delay: number }> = [];
  vi.stubGlobal("window", {
    location: { hash: "#hub/overview", pathname: "/" },
    setInterval: (callback: () => void, delay: number) => { timers.push({ callback, delay }); return timers.length; },
    clearInterval: () => {},
    addEventListener: () => {}, removeEventListener: () => {},
    history: { replaceState: () => {} },
  });
  const visibility = { hidden: false };
  vi.stubGlobal("document", visibility);
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {} });
  const session = { version: "1", username: "u", listeners: { gateway_listen: ":8080" } };
  function renderDashboard() {
    cursor = 0;
    pendingEffects.length = 0;
    const tree = App();
    const dashboard = collectElements(tree).find((element) => typeof element.type === "function" && element.type.name === "DashboardApp");
    if (!dashboard || typeof dashboard.type !== "function" || !("name" in dashboard.type)) throw new Error("Dashboard not found");
    return Reflect.apply(dashboard.type, undefined, [{}]);
  }
  renderDashboard();
  stateSlots[2] = session;
  stateSlots[3] = false;
  const first = collectElements(renderDashboard());
  const effects = [...pendingEffects];
  for (const effect of effects) effect();
  expect(timers).toHaveLength(1);
  expect(timers[0]?.delay).toBe(15000);
  const sidebar = first.find((element) => element.type === AppSidebar);
  const main = first.find((element) => element.type === "main");
  if (!sidebar || !main) throw new Error("Dashboard controls not found");
  const overview = collectElements(main).find((element) => typeof element.props.onRefresh === "function");
  const topBar = first.find((element) => typeof element.props.onLogout === "function");
  if (typeof overview?.props.onRefresh !== "function" || typeof topBar?.props.onLogout !== "function") throw new Error("Controls not found");
  overview.props.onRefresh();
  expect(overviewCalls).toBe(1);
  timers[0]?.callback();
  expect(overviewCalls).toBe(1);
  topBar.props.onLogout();
  await vi.waitFor(() => expect(stateSlots[2]).toBeNull());
  const login = collectElements(renderDashboard()).find((element) => typeof element.props.onSuccess === "function");
  if (typeof login?.props.onSuccess !== "function") throw new Error("Login not found");
  login.props.onSuccess(session);
  await vi.waitFor(() => expect(overviewCalls).toBe(2));
  await vi.waitFor(() => expect(stateSlots.some((value) => typeof value === "object" && value !== null && "status" in value && value.status === "new session")).toBe(true));
  visibility.hidden = true;
  timers[0]?.callback();
  await Promise.resolve();
  expect(overviewCalls).toBe(2);
  visibility.hidden = false;
  timers[0]?.callback();
  await vi.waitFor(() => expect(overviewCalls).toBe(3));
  resolveOld({ status: "old session" });
  await Promise.resolve();
  await Promise.resolve();
  expect(stateSlots.some((value) => typeof value === "object" && value !== null && "status" in value && value.status === "old session")).toBe(false);
});
