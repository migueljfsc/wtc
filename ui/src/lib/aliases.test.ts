import assert from "node:assert/strict";
import { test } from "node:test";
import { withAliasRules, aliasRuleText } from "./aliases.ts";

const shop = { service: "shop", called: "shop-frontend", repo: "acme/shop-frontend", source: "github" };

test("a rule for each repo goes before the others", () => {
  const old = [{ match: { source: "github" }, set: { service: "{{ .Repo }}" } }];
  assert.deepEqual(withAliasRules(old, [shop]), [
    { match: { source: "github", repo: "acme/shop-frontend" }, set: { service: "shop" } },
    ...old,
  ]);
  assert.equal(withAliasRules(old, []), old);
});

test("the rule reads as YAML", () => {
  assert.equal(aliasRuleText(shop), '- { match: { source: "github", repo: "acme/shop-frontend" }, set: { service: "shop" } }');
});
