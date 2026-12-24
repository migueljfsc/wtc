import initSQLite from "@sqlite.org/sqlite-wasm";
import "./server/wasm_exec.js";
import type { FromServer, ToServer } from "./protocol.ts";

// Runs the wtc server (cmd/wtc-demo) off the main thread, so the page stays smooth.

interface GoRuntime {
  importObject: WebAssembly.Imports;
  run: (instance: WebAssembly.Instance) => Promise<void>;
}
type Serve = (
  request: { method: string; url: string; headers: Record<string, string>; body: string },
  answer: {
    head: (status: number, headers: Record<string, string>) => void;
    chunk: (bytes: Uint8Array<ArrayBuffer>) => void;
    end: () => void;
  },
) => () => void;

const scope = globalThis as unknown as {
  Go: new () => GoRuntime;
  sqlite3: unknown;
  wtcReady: (serve: Serve) => void;
  wtcFailed: (message: string) => void;
};
const send = (message: FromServer) => self.postMessage(message);
const fail = (reason: unknown) =>
  send({ type: "failed", message: reason instanceof Error ? reason.message : String(reason) });

/** The server is over the host's file size limit, so it's shipped compressed. */
async function download(url: URL): Promise<Response> {
  const res = await fetch(url);
  if (!res.ok || !res.body) throw new Error(`download failed: ${res.status}`);
  const total = Number(res.headers.get("Content-Length"));
  let loaded = 0;
  const counted = new TransformStream<Uint8Array<ArrayBuffer>, Uint8Array<ArrayBuffer>>({
    transform(chunk, out) {
      loaded += chunk.length;
      send({ type: "progress", loaded, total });
      out.enqueue(chunk);
    },
  });
  return new Response(res.body.pipeThrough(counted).pipeThrough(new DecompressionStream("gzip")), {
    headers: { "Content-Type": "application/wasm" },
  });
}

const running = new Map<number, () => void>();

scope.wtcFailed = fail;
scope.wtcReady = (serve) => {
  self.onmessage = ({ data }: MessageEvent<ToServer>) => {
    const { id } = data;
    if (data.type === "cancel") {
      running.get(id)?.();
      running.delete(id);
      return;
    }
    const cancel = serve(data, {
      head: (status, headers) => send({ type: "head", id, status, headers }),
      chunk: (bytes) => send({ type: "chunk", id, bytes }),
      end: () => {
        running.delete(id);
        send({ type: "end", id });
      },
    });
    running.set(id, cancel);
  };
  send({ type: "ready" });
};

async function start() {
  const go = new scope.Go();
  const [sqlite3, server] = await Promise.all([
    initSQLite(),
    download(new URL("./server/wtc.bin", import.meta.url)).then((res) =>
      WebAssembly.instantiateStreaming(res, go.importObject),
    ),
  ]);
  scope.sqlite3 = sqlite3;
  send({ type: "starting" });
  await go.run(server.instance);
  fail("the server stopped");
}
start().catch(fail);
