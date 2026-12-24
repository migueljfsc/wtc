import { setToken } from "@/lib/token";
import type { FromServer } from "./protocol.ts";
import { serverFetch } from "./serverFetch.ts";

// The live demo: the portal, talking to a wtc server that runs in this tab.

const loading = document.getElementById("loading")!;
const note = document.getElementById("loading-note")!;
const bar = document.getElementById("demo-bar")!;

const MB = 1024 * 1024;
function showProgress(loaded: number, total: number) {
  note.textContent = total
    ? `${(loaded / MB).toFixed(1)} of ${(total / MB).toFixed(1)} MB`
    : `${(loaded / MB).toFixed(1)} MB`;
  loading.style.setProperty("--done", String(total ? loaded / total : 0));
}

function showFailure(message: string) {
  console.error("wtc demo:", message);
  loading.remove();
  bar.hidden = true;
  document.getElementById("root")!.remove();
  document.getElementById("failure")!.hidden = false;
}

async function showPortal() {
  // The ledger is the visitor's own, so there is nothing to sign in to.
  setToken("demo");
  window.__WTC_CONFIG__ = { apiBaseUrl: "", demo: true };
  await import("@/main");
  bar.hidden = false;
  loading.remove();
}

function start() {
  const worker = new Worker(new URL("./worker.ts", import.meta.url), { type: "module" });
  const server = serverFetch((message) => worker.postMessage(message));

  const network = window.fetch.bind(window);
  window.fetch = (input, init) => {
    const request = new Request(input, init);
    const url = new URL(request.url);
    return url.origin === location.origin && url.pathname.startsWith("/api/") ? server.fetch(request) : network(request);
  };

  worker.onerror = (e) => showFailure(e.message || "the worker didn't load");
  worker.onmessage = ({ data }: MessageEvent<FromServer>) => {
    switch (data.type) {
      case "progress":
        return showProgress(data.loaded, data.total);
      case "starting":
        note.textContent = "Filling in a week of changes";
        return;
      case "ready":
        return void showPortal().catch((e) => showFailure(String(e)));
      case "failed":
        return showFailure(data.message);
      default:
        server.receive(data);
    }
  };
}

if (typeof WebAssembly === "object" && "DecompressionStream" in window) start();
else showFailure("this browser is missing WebAssembly or DecompressionStream");
