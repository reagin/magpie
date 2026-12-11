import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The page is served by magpie under /admin/ (internal/admin). In
// development its API is magpie's own, on MAGPIE_DEV_GATEWAY.
const gateway = process.env.MAGPIE_DEV_GATEWAY ?? "http://127.0.0.1:3000";

export default defineConfig({
  base: "/admin/",
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  server: {
    proxy: { "/admin/api": { target: gateway, changeOrigin: true } },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // one bundle for the whole page, served once and kept (internal/admin)
    chunkSizeWarningLimit: 1024,
  },
});
