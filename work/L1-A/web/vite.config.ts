import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Dev: phone -> https://<laptop>.<tailnet>.ts.net (tailscale serve) -> :5173 (vite)
//      vite proxies /api to rodi-api on :8080. Prod: rodi-api serves dist/ itself.
export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    allowedHosts: [".ts.net", ".trycloudflare.com", "localhost"],
    proxy: {
      "/api": { target: "http://127.0.0.1:8080", changeOrigin: false },
      "/healthz": "http://127.0.0.1:8080",
    },
    fs: { allow: [".."] }, // import ../schemas/zones.json (shared with Go)
  },
  build: { outDir: "dist", sourcemap: true },
});
