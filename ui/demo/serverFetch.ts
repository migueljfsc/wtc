import type { FromServer, ToServer } from "./protocol.ts";

interface Pending {
  head: (response: Response) => void;
  body: ReadableStreamDefaultController<Uint8Array<ArrayBuffer>>;
  stream: ReadableStream<Uint8Array<ArrayBuffer>>;
}

/** A `fetch` answered by the server at the other end of `send` and `receive`. */
export function serverFetch(send: (message: ToServer) => void) {
  const pending = new Map<number, Pending>();
  let lastId = 0;

  async function fetch(request: Request): Promise<Response> {
    const { signal } = request;
    const body = await request.text();
    signal.throwIfAborted();
    const id = ++lastId;
    const url = new URL(request.url);
    return new Promise((resolve, reject) => {
      let controller!: Pending["body"];
      const cancel = () => {
        if (pending.delete(id)) send({ type: "cancel", id });
      };
      const stream = new ReadableStream<Uint8Array<ArrayBuffer>>({
        start: (c) => void (controller = c),
        cancel,
      });
      pending.set(id, { head: resolve, body: controller, stream });
      signal.addEventListener("abort", () => {
        if (!pending.has(id)) return;
        cancel();
        controller.error(signal.reason);
        reject(signal.reason);
      });
      send({
        type: "request",
        id,
        method: request.method,
        url: url.pathname + url.search,
        headers: Object.fromEntries(request.headers),
        body,
      });
    });
  }

  function receive(message: FromServer) {
    if (!("id" in message)) return;
    const p = pending.get(message.id);
    if (!p) return; // cancelled
    if (message.type === "head") {
      const empty = message.status === 204 || message.status === 304;
      p.head(new Response(empty ? null : p.stream, { status: message.status, headers: message.headers }));
    } else if (message.type === "chunk") {
      p.body.enqueue(message.bytes);
    } else {
      pending.delete(message.id);
      p.body.close();
    }
  }

  return { fetch, receive };
}
