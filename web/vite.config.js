import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

const root = path.dirname(fileURLToPath(import.meta.url))

// Keep the dist directory tracked (with a placeholder) after `emptyOutDir`
// so `go build` works on a fresh clone before the frontend is built.
function keepDistPlaceholder() {
  return {
    name: 'keep-dist-placeholder',
    closeBundle() {
      fs.writeFileSync(path.resolve(root, '../internal/web/dist/.gitkeep'), '')
    },
  }
}

export default defineConfig({
  plugins: [vue(), keepDistPlaceholder()],
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:18443',
    },
  },
})
