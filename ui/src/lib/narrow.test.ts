import { test } from "node:test";
import assert from "node:assert/strict";
import { narrow, prune } from "./narrow.ts";

const facets = {
  owners: ["core", "frontend"],
  repos: ["acme/infra", "acme/platform", "acme/storefront"],
  services: ["api", "web", "worker"],
  links: [
    { service: "", repo: "acme/infra", owner: "core" },
    { service: "api", repo: "", owner: "core" }, // a deploy that names no repo
    { service: "api", repo: "acme/platform", owner: "core" },
    { service: "worker", repo: "acme/platform", owner: "" }, // nobody owns it
    { service: "web", repo: "acme/storefront", owner: "frontend" },
  ],
};

test("without a repo or owner everything is offered", () => {
  assert.deepEqual(narrow(facets, { owner: "", repo: "" }), { repos: facets.repos, services: facets.services });
});

test("a repo leaves only its services", () => {
  assert.deepEqual(narrow(facets, { owner: "", repo: "acme/platform" }).services, ["api", "worker"]);
  assert.deepEqual(narrow(facets, { owner: "", repo: "acme/platform,acme/storefront" }).services, ["api", "web", "worker"]);
});

test("an owner leaves only their repos and services", () => {
  assert.deepEqual(narrow(facets, { owner: "core", repo: "" }), { repos: ["acme/infra", "acme/platform"], services: ["api"] });
});

test("owner and repo apply together", () => {
  assert.deepEqual(narrow(facets, { owner: "core", repo: "acme/platform" }).services, ["api"]);
  assert.deepEqual(narrow(facets, { owner: "frontend", repo: "acme/platform" }).services, []);
});

test("a server that doesn't send links offers everything", () => {
  const old = { ...facets, links: undefined };
  assert.deepEqual(narrow(old, { owner: "core", repo: "acme/infra" }), { repos: facets.repos, services: facets.services });
});

test("picking a repo drops selected services that aren't in it", () => {
  const scope = { owner: "", repo: "", service: "api,web" };
  assert.deepEqual(prune(facets, scope, { repo: "acme/platform" }), { repo: "acme/platform", service: "api" });
  assert.deepEqual(prune(facets, { ...scope, repo: "acme/platform" }, { owner: "frontend" }), { owner: "frontend", repo: "", service: "web" });
  assert.deepEqual(prune(facets, scope, { repo: "" }), { repo: "" });
  assert.deepEqual(prune(undefined, scope, { repo: "acme/platform" }), { repo: "acme/platform" });
});
