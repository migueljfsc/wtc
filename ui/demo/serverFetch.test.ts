import assert from "node:assert/strict";
import { test } from "node:test";
import type { FromServer, ToServer } from "./protocol.ts";
import { serverFetch } from "./serverFetch.ts";

const bytes = (s: string) => new TextEncoder().encode(s);

/** A server that keeps what it was sent and answers when told to. */
function setup() {
  const sent: ToServer[] = [];
  const server = serverFetch((m) => sent.push(m));
  return { sent, ...server };
}
const settled = () => new Promise((r) => setTimeout(r, 0));

test("a request goes out whole and its answer comes back", async () => {
  const { sent, fetch, receive } = setup();
  const answer = fetch(
    new Request("http://demo/api/v1/config/rules?x=1", { method: "PUT", body: "{}", headers: { "X-A": "b" } }),
  );
  await settled();
  const m = sent[0];
  assert.ok(m.type === "request");
  assert.equal(m.method, "PUT");
  assert.equal(m.url, "/api/v1/config/rules?x=1");
  assert.equal(m.body, "{}");
  assert.equal(m.headers["x-a"], "b");

  receive({ type: "head", id: m.id, status: 400, headers: { "content-type": "application/json" } });
  receive({ type: "chunk", id: m.id, bytes: bytes('{"error":') });
  receive({ type: "chunk", id: m.id, bytes: bytes('"no"}') });
  receive({ type: "end", id: m.id });
  const res = await answer;
  assert.equal(res.status, 400);
  assert.deepEqual(await res.json(), { error: "no" });
});

test("answers go to the request they belong to", async () => {
  const { sent, fetch, receive } = setup();
  const answers = [fetch(new Request("http://demo/api/a")), fetch(new Request("http://demo/api/b"))];
  await settled();
  for (const m of sent.toReversed()) {
    assert.ok(m.type === "request");
    receive({ type: "head", id: m.id, status: 200, headers: {} });
    receive({ type: "chunk", id: m.id, bytes: bytes(m.url) });
    receive({ type: "end", id: m.id });
  }
  assert.deepEqual(await Promise.all(answers.map(async (a) => (await a).text())), ["/api/a", "/api/b"]);
});

test("a stream can be read as it arrives, and aborting cancels it", async () => {
  const { sent, fetch, receive } = setup();
  const abort = new AbortController();
  const answer = fetch(new Request("http://demo/api/v1/stream", { signal: abort.signal }));
  await settled();
  const { id } = sent[0];
  receive({ type: "head", id, status: 200, headers: {} });
  const reader = (await answer).body!.getReader();
  receive({ type: "chunk", id, bytes: bytes("data: 1") });
  assert.equal(new TextDecoder().decode((await reader.read()).value), "data: 1");

  abort.abort();
  await assert.rejects(reader.read(), { name: "AbortError" });
  assert.deepEqual(sent[1], { type: "cancel", id });
  const late: FromServer[] = [{ type: "chunk", id, bytes: bytes("late") }, { type: "end", id }];
  late.forEach(receive); // must not throw
});

test("aborting before there is an answer rejects", async () => {
  const { sent, fetch } = setup();
  const abort = new AbortController();
  const answer = fetch(new Request("http://demo/api/a", { signal: abort.signal }));
  await settled();
  abort.abort();
  await assert.rejects(answer, { name: "AbortError" });
  assert.equal(sent.at(-1)!.type, "cancel");
});

test("an answer without a body is allowed", async () => {
  const { sent, fetch, receive } = setup();
  const answer = fetch(new Request("http://demo/api/a", { method: "DELETE" }));
  await settled();
  const { id } = sent[0];
  receive({ type: "head", id, status: 204, headers: {} });
  receive({ type: "end", id });
  assert.equal((await answer).status, 204);
});
