import { resolve } from "node:path";
import { defineConfig, externalizeDepsPlugin } from "electron-vite";

export default defineConfig({
  main: {
    plugins: [externalizeDepsPlugin({ exclude: ["@multica/core", "zod", "react"] })],
    build: {
      outDir: "out-local/main",
      rolldownOptions: {
        external: ["electron"],
        input: { index: resolve("src/main/local-workbench/index.ts") },
      },
    },
  },
});
