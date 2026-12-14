import { useEffect, useId, useState, type FormEvent } from "react";
import { Modal } from "./Modal";

export interface ConfirmModalProps {
  open: boolean;
  title: string;
  message: string;
  confirmLabel: string;
  cancelLabel: string;
  danger?: boolean;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}

export function ConfirmModal({
  open,
  title,
  message,
  confirmLabel,
  cancelLabel,
  danger = false,
  busy = false,
  onConfirm,
  onCancel,
}: ConfirmModalProps) {
  const handleClose = () => {
    if (!busy) onCancel();
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={title}
      maxWidth="max-w-md"
      footer={
        <>
          <button
            type="button"
            disabled={busy}
            onClick={handleClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {cancelLabel}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={onConfirm}
            className={`rounded-[var(--r-md)] px-3.5 py-1.5 text-[13px] font-medium disabled:opacity-50 ${
              danger
                ? "bg-[var(--bad)] text-white hover:opacity-90"
                : "btn-primary"
            }`}
          >
            {confirmLabel}
          </button>
        </>
      }
    >
      <p className="text-[13px] leading-relaxed text-[var(--text-2)] whitespace-pre-wrap break-words">
        {message}
      </p>
    </Modal>
  );
}

export interface PromptModalProps {
  open: boolean;
  title: string;
  label: string;
  initialValue?: string;
  placeholder?: string;
  inputType?: "text" | "number" | "password";
  min?: number;
  step?: string | number;
  confirmLabel: string;
  cancelLabel: string;
  busy?: boolean;
  onSubmit: (value: string) => void;
  onCancel: () => void;
}

export function PromptModal({
  open,
  title,
  label,
  initialValue = "",
  placeholder,
  inputType = "text",
  min,
  step,
  confirmLabel,
  cancelLabel,
  busy = false,
  onSubmit,
  onCancel,
}: PromptModalProps) {
  const [value, setValue] = useState(initialValue);
  const formId = useId();

  useEffect(() => {
    if (open) {
      setValue(initialValue);
    }
  }, [open, initialValue]);

  const handleClose = () => {
    if (!busy) onCancel();
  };

  const handleFormSubmit = (e: FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    if (!busy) {
      onSubmit(value);
    }
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={title}
      maxWidth="max-w-md"
      footer={
        <>
          <button
            type="button"
            disabled={busy}
            onClick={handleClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {cancelLabel}
          </button>
          <button
            type="submit"
            form={formId}
            disabled={busy}
            className="btn-primary px-3.5 py-1.5 text-[13px] font-medium disabled:opacity-50"
          >
            {confirmLabel}
          </button>
        </>
      }
    >
      <form id={formId} onSubmit={handleFormSubmit} className="space-y-2">
        <label className="block space-y-1.5">
          <span className="block text-xs font-medium text-[var(--text-2)]">{label}</span>
          <input
            type={inputType}
            min={inputType === "number" ? min : undefined}
            step={inputType === "number" ? step : undefined}
            autoFocus
            value={value}
            placeholder={placeholder}
            onChange={(e) => setValue(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-2 text-[13px] text-[var(--text-1)]"
          />
        </label>
      </form>
    </Modal>
  );
}
