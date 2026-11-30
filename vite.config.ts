import { cloudflare } from "@cloudflare/vite-plugin";
import react from "@vitejs/plugin-react";
import agents from "agents/vite";
import { defineConfig } from "vite";

// agents() keeps class names through bundling: Workflow callbacks are routed
// back to the originating Agent by its class name.
export default defineConfig({
  plugins: [agents(), react(), cloudflare()]
});
