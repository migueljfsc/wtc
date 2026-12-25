import { test } from "node:test";
import assert from "node:assert/strict";
import { firstSources } from "./firstSource.ts";

test("says which sources are already set up", () => {
  const ready = (cfg?: Parameters<typeof firstSources>[0]) => firstSources(cfg).filter((s) => s.ready).map((s) => s.name);
  assert.deepEqual(ready(), []);
  assert.deepEqual(
    ready({
      github: { poller_enabled: true, webhook_secret: "" },
      gitlab: { poller_enabled: false, webhook_secret: "" },
      flux: { hmac_key: "••••" },
      argocd: { webhook_secret: "" },
      webhooks: [],
    }),
    ["GitHub", "Flux"],
  );
});
