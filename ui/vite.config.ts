import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import path from "node:path";

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { "@": path.resolve(__dirname, "./src") },
  },
  // From here, `go build` puts it into the wtc binary.
  build: { outDir: "../web/static/portal", emptyOutDir: true },
  server: {
    port: 5173,
    proxy: { "/api": process.env.WTC_SERVER ?? "http://localhost:8484" },
  },
});
