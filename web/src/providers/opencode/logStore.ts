import { opencodeApi } from "./api";
import { mergeLogEvents } from "./helpers";
import type { OpenCodeLogEvent } from "./types";

export const LOG_RING_BUFFER_SIZE = 500;

export interface OpenCodeLogStoreSnapshot {
  readonly events: readonly OpenCodeLogEvent[];
  readonly paused: boolean;
  readonly connected: boolean;
  readonly bufferedCount: number;
  readonly gapCount: number;
}

export interface EventSourceLike {
  readonly readyState: number;
  addEventListener: (type: string, listener: EventListenerOrEventListenerObject) => void;
  removeEventListener: (type: string, listener: EventListenerOrEventListenerObject) => void;
  close: () => void;
}

const READY_STATE_OPEN = 1;
const READY_STATE_CLOSED = 2;

export class OpenCodeLogStore {
  private readonly urlFactory: () => string;
  private readonly createSource: (url: string) => EventSourceLike | null;
  private readonly maxEvents: number;

  private source: EventSourceLike | null = null;
  private events: OpenCodeLogEvent[] = [];
  private pausedBuffer: OpenCodeLogEvent[] = [];
  private paused = false;
  private connected = false;
  private gapCount = 0;
  private listeners = new Set<() => void>();
  private snapshot: OpenCodeLogStoreSnapshot;

  constructor(options?: {
    urlFactory?: () => string;
    createSource?: (url: string) => EventSourceLike | null;
    maxEvents?: number;
  }) {
    this.urlFactory = options?.urlFactory ?? (() => opencodeApi.logStreamUrl());
    this.createSource =
      options?.createSource ??
      ((url: string) => (typeof EventSource === "function" ? new EventSource(url) : null));
    this.maxEvents = options?.maxEvents ?? LOG_RING_BUFFER_SIZE;
    this.snapshot = this.buildSnapshot();
  }

  private buildSnapshot(): OpenCodeLogStoreSnapshot {
    return {
      events: this.events,
      paused: this.paused,
      connected: this.connected,
      bufferedCount: this.pausedBuffer.length,
      gapCount: this.gapCount,
    };
  }

  private notify(): void {
    this.snapshot = this.buildSnapshot();
    for (const listener of this.listeners) {
      listener();
    }
  }

  private readonly onOpen: EventListener = () => {
    if (!this.connected) {
      this.connected = true;
      this.notify();
    }
  };

  private readonly onError: EventListener = () => {
    if (this.connected) {
      this.connected = false;
      this.notify();
    }
    if (this.source && this.source.readyState === READY_STATE_CLOSED) {
      this.detachSource();
    }
  };

  private readonly onLog: EventListener = (evt) => {
    const data = "data" in evt ? String((evt as MessageEvent).data) : "";
    if (!data) return;
    let parsed: OpenCodeLogEvent;
    try {
      parsed = JSON.parse(data) as OpenCodeLogEvent;
    } catch {
      return;
    }
    if (this.paused) {
      this.pausedBuffer = mergeLogEvents(this.pausedBuffer, [parsed], this.maxEvents);
      this.notify();
      return;
    }
    this.events = mergeLogEvents(this.events, [parsed], this.maxEvents);
    this.notify();
  };

  private readonly onGap: EventListener = () => {
    this.gapCount += 1;
    this.notify();
  };

  private readonly onReset: EventListener = () => {
    this.events = [];
    this.pausedBuffer = [];
    this.notify();
  };

  private detachSource(): void {
    const active = this.source;
    if (!active) return;
    active.removeEventListener("open", this.onOpen);
    active.removeEventListener("error", this.onError);
    active.removeEventListener("log", this.onLog);
    active.removeEventListener("gap", this.onGap);
    active.removeEventListener("reset", this.onReset);
    active.close();
    this.source = null;
  }

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  readonly getSnapshot = (): OpenCodeLogStoreSnapshot => this.snapshot;

  readonly ensureConnected = (): void => {
    if (this.source && this.source.readyState !== READY_STATE_CLOSED) {
      return;
    }
    if (this.source) {
      this.detachSource();
    }
    const next = this.createSource(this.urlFactory());
    if (!next) return;
    this.source = next;
    next.addEventListener("open", this.onOpen);
    next.addEventListener("error", this.onError);
    next.addEventListener("log", this.onLog);
    next.addEventListener("gap", this.onGap);
    next.addEventListener("reset", this.onReset);
    if (next.readyState === READY_STATE_OPEN && !this.connected) {
      this.connected = true;
      this.notify();
    }
  };

  readonly reconnect = (): void => {
    this.detachSource();
    if (this.connected) {
      this.connected = false;
      this.notify();
    }
    this.ensureConnected();
  };

  readonly setPaused = (nextPaused: boolean): void => {
    if (this.paused === nextPaused) return;
    this.paused = nextPaused;
    if (!nextPaused && this.pausedBuffer.length > 0) {
      const queued = this.pausedBuffer;
      this.pausedBuffer = [];
      this.events = mergeLogEvents(this.events, queued, this.maxEvents);
    }
    this.notify();
  };

  readonly clear = (): void => {
    this.events = [];
    this.pausedBuffer = [];
    this.notify();
  };

  readonly disconnect = (): void => {
    this.detachSource();
    if (this.connected) {
      this.connected = false;
      this.notify();
    }
  };
}

export const opencodeLogStore = new OpenCodeLogStore();

export const subscribe = opencodeLogStore.subscribe;
export const getSnapshot = opencodeLogStore.getSnapshot;
export const ensureConnected = opencodeLogStore.ensureConnected;
export const reconnect = opencodeLogStore.reconnect;
export const setPaused = opencodeLogStore.setPaused;
export const clear = opencodeLogStore.clear;
