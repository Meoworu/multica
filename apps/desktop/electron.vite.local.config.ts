import { resolve } from "node:path";
import { defineConfig, externalizeDepsPlugin } from "electron-vite";

export default defineConfig({
  main: {
    plugins: [externalizeDepsPlugin()],
    build: { outDir: "out-local/main", rollupOptions: { input: { index: resolve("src/main/local-workbench/index.ts") } } },
  },
});
