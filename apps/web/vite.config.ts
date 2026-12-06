import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "");
  const proxyTarget =
    process.env.API_PROXY_TARGET || env.API_PROXY_TARGET || "http://localhost:4010";

  return {
    plugins: [react(), tailwindcss()],
    build: {
      rollupOptions: {
        output: {
          manualChunks: {
            "vendor-react": ["react", "react-dom"],
            "vendor-charts": ["lightweight-charts"],
            "vendor-icons": ["lucide-react"],
          },
        },
      },
    },
    server: {
      port: 5175,
      proxy: {
        "/api": {
          target: proxyTarget,
          changeOrigin: true,
        },
        "/lighter-api": {
          target: "https://mainnet.zklighter.elliot.ai",
          changeOrigin: true,
          rewrite: (p) => p.replace(/^\/lighter-api/, ""),
          configure: (proxy) => {
            proxy.on("proxyReq", (proxyReq) => {
              proxyReq.removeHeader("origin");
              proxyReq.removeHeader("referer");
            });
          },
        },
      },
    },
  };
});
