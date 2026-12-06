import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// The production build is embedded into the Go binary, so it is written straight into
// internal/webui/dist. During development the API (and WebSocket) is proxied to a local backend.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    sourcemap: false,
    target: 'es2022',
  },
  server: {
    port: 5173,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8090', changeOrigin: false, ws: true },
    },
  },
});
