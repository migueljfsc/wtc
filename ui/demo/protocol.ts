// What the page and the worker running the server say to each other.

export type ToServer =
  | { type: "request"; id: number; method: string; url: string; headers: Record<string, string>; body: string }
  | { type: "cancel"; id: number };

export type FromServer =
  | { type: "progress"; loaded: number; total: number }
  | { type: "starting" }
  | { type: "ready" }
  | { type: "failed"; message: string }
  | { type: "head"; id: number; status: number; headers: Record<string, string> }
  | { type: "chunk"; id: number; bytes: Uint8Array<ArrayBuffer> }
  | { type: "end"; id: number };
