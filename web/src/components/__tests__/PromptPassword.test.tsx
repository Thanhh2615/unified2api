import * as React from "react";
import { afterEach, expect, it, vi } from "vitest";
import { Modal } from "../Modal";
import { PromptModal, type PromptModalProps } from "../ConfirmModal";

interface EffectSlot {
  deps: readonly unknown[] | undefined;
  cleanup: void | (() => void);
}

const values: unknown[] = [];
const effects: EffectSlot[] = [];
const queuedEffects: Array<() => void> = [];
let cursor = 0;
let effectCursor = 0;

function depsChanged(prev: readonly unknown[] | undefined, next: readonly unknown[] | undefined): boolean {
  if (!prev || !next) return true;
  if (prev.length !== next.length) return true;
  return next.some((v, idx) => !Object.is(v, prev[idx]));
}

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => {
      const slot = cursor++;
      if (!(slot in values)) values[slot] = initial;
      return [values[slot], (value: unknown) => { values[slot] = value; }];
    },
    useEffect: (effect: () => void | (() => void), deps?: readonly unknown[]) => {
      const slot = effectCursor++;
      const existing = effects[slot];
      if (!existing || depsChanged(existing.deps, deps)) {
        queuedEffects.push(() => {
          if (typeof existing?.cleanup === "function") existing.cleanup();
          effects[slot] = { deps, cleanup: effect() };
        });
      }
    },
    useId: () => "test-form",
  };
});

function elements(node: React.ReactNode): React.ReactElement<Record<string, unknown>>[] {
  if (Array.isArray(node)) return node.flatMap(elements);
  if (!React.isValidElement<Record<string, unknown>>(node)) return [];
  return [node, ...Object.values(node.props).flatMap((value) =>
    React.isValidElement(value) || Array.isArray(value) ? elements(value) : [],
  )];
}

function renderPrompt(props: PromptModalProps) {
  cursor = 0;
  effectCursor = 0;
  queuedEffects.length = 0;
  const tree = PromptModal(props);
  for (const run of queuedEffects.splice(0)) run();
  return tree;
}

function makeProps(overrides: Partial<PromptModalProps> = {}): PromptModalProps {
  return {
    open: true,
    title: "Verify",
    label: "Password",
    inputType: "password",
    confirmLabel: "Submit",
    cancelLabel: "Cancel",
    onSubmit: vi.fn(),
    onCancel: vi.fn(),
    ...overrides,
  };
}

afterEach(() => {
  for (const slot of effects) {
    if (typeof slot?.cleanup === "function") slot.cleanup();
  }
  effects.length = 0;
  values.length = 0;
  queuedEffects.length = 0;
  vi.clearAllMocks();
});

it("clears the password immediately on submit", () => {
  const props = makeProps();
  const input = elements(renderPrompt(props)).find((element) => element.type === "input");
  if (typeof input?.props.onChange !== "function") throw new Error("Password input not found");
  input.props.onChange({ target: { value: "temporary-password" } });
  const form = elements(renderPrompt(props)).find((element) => element.type === "form");
  if (typeof form?.props.onSubmit !== "function") throw new Error("Password form not found");
  form.props.onSubmit({ preventDefault: () => {}, stopPropagation: () => {} });
  expect(props.onSubmit).toHaveBeenCalledWith("temporary-password");
  expect(elements(renderPrompt(props)).find((element) => element.type === "input")?.props.value).toBe("");
});

it("clears the password when cancelled", () => {
  const props = makeProps();
  const input = elements(renderPrompt(props)).find((element) => element.type === "input");
  if (typeof input?.props.onChange !== "function") throw new Error("Password input not found");
  input.props.onChange({ target: { value: "temporary-password" } });
  const cancel = elements(renderPrompt(props)).find((element) => element.type === "button" && element.props.children === "Cancel");
  if (typeof cancel?.props.onClick !== "function") throw new Error("Cancel button not found");
  cancel.props.onClick();
  expect(props.onCancel).toHaveBeenCalledOnce();
  expect(elements(renderPrompt(props)).find((element) => element.type === "input")?.props.value).toBe("");
});

it("clears the password when closed via Modal onClose", () => {
  const props = makeProps();
  const input = elements(renderPrompt(props)).find((element) => element.type === "input");
  if (typeof input?.props.onChange !== "function") throw new Error("Password input not found");
  input.props.onChange({ target: { value: "modal-dismiss-secret" } });
  const modal = elements(renderPrompt(props)).find((element) => element.type === Modal);
  if (typeof modal?.props.onClose !== "function") throw new Error("Modal onClose not found");
  modal.props.onClose();
  expect(props.onCancel).toHaveBeenCalledOnce();
  expect(elements(renderPrompt(props)).find((element) => element.type === "input")?.props.value).toBe("");
});

it("clears the password when closed externally via open=false", () => {
  const openProps = makeProps({ open: true });
  const input = elements(renderPrompt(openProps)).find((element) => element.type === "input");
  if (typeof input?.props.onChange !== "function") throw new Error("Password input not found");
  input.props.onChange({ target: { value: "external-close-secret" } });
  expect(elements(renderPrompt(openProps)).find((element) => element.type === "input")?.props.value).toBe("external-close-secret");

  const closedProps = makeProps({ open: false });
  renderPrompt(closedProps);
  expect(elements(renderPrompt(closedProps)).find((element) => element.type === "input")?.props.value).toBe("");
});

it("does not submit or cancel while busy", () => {
  const props = makeProps({ busy: true });
  const form = elements(renderPrompt(props)).find((element) => element.type === "form");
  const modal = elements(renderPrompt(props)).find((element) => element.type === Modal);
  if (typeof form?.props.onSubmit !== "function" || typeof modal?.props.onClose !== "function") {
    throw new Error("Expected form submit and modal close handlers");
  }
  form.props.onSubmit({ preventDefault: () => {}, stopPropagation: () => {} });
  modal.props.onClose();
  expect(props.onSubmit).not.toHaveBeenCalled();
  expect(props.onCancel).not.toHaveBeenCalled();
});
