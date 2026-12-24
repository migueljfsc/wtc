import path from "node:path";
import { mergeConfig } from "vite";
import portal from "./vite.config.ts";

// The live demo: the portal plus a wtc server compiled for the browser. Built on
// its own (deploy/demo/build.sh), so none of it ends up in the normal portal.
export default mergeConfig(portal, {
  root: path.resolve(import.meta.dirname, "demo"),
  publicDir: path.resolve(import.meta.dirname, "public"),
  build: { outDir: path.resolve(import.meta.dirname, "dist-demo"), emptyOutDir: true },
  worker: { format: "es" },
  optimizeDeps: { exclude: ["@sqlite.org/sqlite-wasm"] },
});
