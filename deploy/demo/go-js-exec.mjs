import { execFileSync } from "node:child_process";
import { createRequire } from "node:module";

// SQLite is a dependency of the portal, which is what ships the demo.
const ui = createRequire(new URL("../../ui/package.json", import.meta.url));
const { default: init } = await import(ui.resolve("@sqlite.org/sqlite-wasm").replace("index.mjs", "node.mjs"));
globalThis.sqlite3 = await init();

const goroot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
createRequire(import.meta.url)(`${goroot}/lib/wasm/wasm_exec_node.js`);
