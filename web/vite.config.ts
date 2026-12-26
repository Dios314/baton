import { defineConfig } from "vite";

export default defineConfig({
  server: { proxy: { "/api": "http://127.0.0.1:8787" } },
  build: {
    rolldownOptions: {
      onwarn(warning, report) {
        // This is an entirely client-side app. Server-component boundaries
        // in component libraries have no effect on this build.
        if (
          warning.code === "MODULE_LEVEL_DIRECTIVE" &&
          warning.message.includes("use client") &&
          warning.message.includes("node_modules/")
        )
          return;
        report(warning);
      },
    },
  },
});
