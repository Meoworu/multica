import { resolve } from "node:path";
import { defineConfig, externalizeDepsPlugin } from "electron-vite";

export default defineConfig({
  preload: {
    build: {
      outDir: "out-local/preload",
      rolldownOptions: {
        external: ["electron"],
        input: { local: resolve("src/preload/local-workbench.ts") },
        output: { format: "cjs", entryFileNames: "[name].cjs" },
      },
    },
  },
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
