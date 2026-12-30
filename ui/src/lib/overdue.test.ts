import { test } from "node:test";
import assert from "node:assert/strict";
import { explain, inEnvs, overdueTitle, whereMissing } from "./overdue.ts";

test("counts what is overdue", () => {
  assert.equal(overdueTitle(1), "1 thing is overdue");
  assert.equal(overdueTitle(3), "3 things are overdue");
});

test("an env filter keeps what is missing there or waiting to leave it", () => {
  const items = [{ env: "prod" }, { env: "prod", from_env: "staging" }, { env: "dev" }, {}];
  assert.equal(inEnvs(items, "").length, 4);
  assert.deepEqual(inEnvs(items, "staging,dev"), [items[1], items[2]]);
});

test("explains in sentences", () => {
  assert.equal(explain({ detail: "started 3 h ago" }), "Started 3 h ago.");
  assert.equal(
    explain({ detail: "last heard of 3 h ago, runs every 10 min", note: "it may be suspended" }),
    "Last heard of 3 h ago, runs every 10 min. It may be suspended.",
  );
});

test("lists all that wait for the same, if there are more than fit", () => {
  const objects = ["Kustomization/shop/api", "Kustomization/shop/cart", "Kustomization/shop/web"];
  assert.equal(explain({ detail: "for 2 h", objects }), "For 2 h.");
  assert.equal(
    explain({ detail: "for 2 h", note: "Kustomization infra/gateway fails there", objects: [...objects, "Kustomization/shop/mail"] }),
    "For 2 h. Kustomization infra/gateway fails there. All of them: shop/api, shop/cart, shop/web, shop/mail.",
  );
});

test("names the environment once", () => {
  assert.equal(whereMissing({ what: "sha-1 to prod", env: "prod" }), "");
  assert.equal(whereMissing({ what: "sha-1 in staging, not in prod", env: "prod" }), "");
  assert.equal(whereMissing({ what: "Kustomization shop/product", env: "prod" }), "prod");
  assert.equal(whereMissing({ what: "Tests build" }), "");
});
