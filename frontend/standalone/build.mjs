import { build } from "vite";
import { fileURLToPath } from "node:url";
const local = (path) => fileURLToPath(new URL(path, import.meta.url));
await build({
  root: local("../"),
  configFile: false,
  publicDir: false,
  define: {
    global: "globalThis",
    "process.env.NODE_ENV": JSON.stringify("production"),
  },
  resolve: { alias: { "@": local("../src") } },
  base: "/bundle/",
  build: {
    outDir: local("../../standalone/ui/bundle"),
    emptyOutDir: true,
    lib: {
      entry: local("./index.jsx"),
      formats: ["es"],
      fileName: () => "console.js",
      cssFileName: "console",
    },
    rollupOptions: { output: { codeSplitting: false } },
  },
});
