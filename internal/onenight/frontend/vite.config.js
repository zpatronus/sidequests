import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  base: '/one-night-werewolf/',
  build: { outDir: '../dist', emptyOutDir: true },
  plugins: [vue()],
  server: {
    // Bind to all interfaces so other machines on the LAN can open the app via
    // http://<host-ip>:5173 (Vite prints the network URLs on startup).
    host: true,
    proxy: {
      '/one-night-werewolf/api': { target: 'http://localhost:8080' },
    },
  },
})
