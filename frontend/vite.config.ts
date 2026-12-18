import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

// The page is served by magpie under /admin/ (internal/admin). In
// development its API is magpie's own, on MAGPIE_DEV_GATEWAY.
const gateway = process.env.MAGPIE_DEV_GATEWAY ?? "http://127.0.0.1:3000";

// the theme put on <html> before the page paints, as magpie's server does
// for the built page (internal/admin/appearance.go themeScript)
const themeScript = `(function(){var d=document.documentElement,m=matchMedia("(prefers-color-scheme: dark)"),s=function(){var t=d.dataset.theme;d.classList.toggle("dark",t==="dark"||(t!=="light"&&m.matches))};s();m.addEventListener("change",s)})()`;

// appearance draws the dev server's page in magpie's look from its first
// paint, as the built page is when magpie serves it: the theme on <html>
// and the accent's stylesheet in the head, from the gateway's public
// /admin/api/appearance. Without a gateway the page keeps its defaults.
function appearance(): Plugin {
  return {
    name: "magpie-appearance",
    apply: "serve",
    async transformIndexHtml(html) {
      let look = { theme: "system", css: "" };
      try {
        const res = await fetch(`${gateway}/admin/api/appearance`);
        if (res.ok) look = (await res.json()) as typeof look;
      } catch {
        // no gateway running: magpie's own look
      }
      const theme = ["light", "dark"].includes(look.theme) ? look.theme : "system";
      return html
        .replace("<html", `<html data-theme="${theme}"${theme === "dark" ? ' class="dark"' : ""}`)
        .replace("</head>", `<script>${themeScript}</script><style id="magpie-appearance">${look.css}</style></head>`);
    },
  };
}

export default defineConfig({
  base: "/admin/",
  plugins: [react(), tailwindcss(), appearance()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  server: {
    port: 8888,
    proxy: { "/admin/api": { target: gateway, changeOrigin: true } },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // one bundle for the whole page, served once and kept (internal/admin)
    chunkSizeWarningLimit: 1024,
  },
});
