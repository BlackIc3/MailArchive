import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// The build is embedded into the Go binary (internal/server/ui/dist).
// In development use `make dev` (or `go run ./cmd/devrun`): it starts this
// dev server and a live-rebuilding backend; API calls are proxied to it.
const backend = process.env.MAILARCHIVE_BACKEND ?? 'http://127.0.0.1:47322';

export default defineConfig({
  plugins: [svelte()],
  build: {
    outDir: '../internal/server/ui/dist',
    emptyOutDir: true,
    target: 'es2022',
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': {
        target: backend,
        changeOrigin: true,
        // When the backend restarts, end the browser's event stream too
        // (the proxy would otherwise keep it open and the UI never notices).
        configure: (proxy) => {
          proxy.on('proxyRes', (proxyRes, _req, res) => {
            proxyRes.on('close', () => {
              if (!res.writableEnded) res.destroy();
            });
          });
        },
      },
    },
  },
});
