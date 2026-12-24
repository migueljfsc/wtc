import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { getToken, onTokenRejected, rejectToken, setToken, tokenAccepted } from "./token.ts";

const stored = new Map<string, string>();
globalThis.localStorage = {
  getItem: (k: string) => stored.get(k) ?? null,
  setItem: (k: string, v: string) => void stored.set(k, v),
  removeItem: (k: string) => void stored.delete(k),
} as Storage;

beforeEach(() => stored.clear());

test("a rejected token is forgotten and reported", () => {
  let told = 0;
  const stop = onTokenRejected(() => told++);
  setToken("old");
  rejectToken("old");
  assert.equal(getToken(), null);
  assert.equal(told, 1);
  rejectToken("old"); // several requests fail together
  assert.equal(told, 1);
  stop();
});

test("a late answer to an old token leaves the new one alone", () => {
  let told = 0;
  const stop = onTokenRejected(() => told++);
  setToken("new");
  rejectToken("old");
  assert.equal(getToken(), "new");
  assert.equal(told, 0);
  stop();
});

test("only a 401 means the token is wrong", () => {
  assert.equal(tokenAccepted(200), true);
  assert.equal(tokenAccepted(401), false);
  assert.throws(() => tokenAccepted(502), /502/);
});
