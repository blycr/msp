import { defineConfig } from 'vite'
import { VitePWA } from 'vite-plugin-pwa'
const backend = process.env.MSP_DEV_BACKEND || 'http://127.0.0.1:8099'

function inlineEntryCss() {
  return {
    name: 'inline-entry-css',
    apply: 'build',
    enforce: 'post',
    generateBundle(_, bundle) {
      const htmlAsset = bundle['index.html']
      if (!htmlAsset || htmlAsset.type !== 'asset') return
      let html = typeof htmlAsset.source === 'string'
        ? htmlAsset.source
        : Buffer.from(htmlAsset.source).toString('utf8')

      html = html.replace(
        /<link\b[^>]*\brel=["']stylesheet["'][^>]*\bhref=["']([^"']+\.css)["'][^>]*>/gi,
        (match, href) => {
          const key = href.replace(/^\//, '')
          const cssAsset = bundle[key]
          if (!cssAsset || cssAsset.type !== 'asset') return match
          const css = typeof cssAsset.source === 'string'
            ? cssAsset.source
            : Buffer.from(cssAsset.source).toString('utf8')
          delete bundle[key]
          return `<style>${css}</style>`
        }
      )

      htmlAsset.source = html
    },
  }
}

export default defineConfig({
  plugins: [
    inlineEntryCss(),
    VitePWA({
      registerType: 'autoUpdate',
      includeAssets: ['favicon.ico', 'logo.svg'],
      manifest: false,
      workbox: {
        navigateFallbackDenylist: [/^\/api\//],
        cleanupOutdatedCaches: true,
        skipWaiting: true,
        clientsClaim: true,
        runtimeCaching: [
          {
            urlPattern: /^\/api\//,
            handler: 'NetworkOnly',
          },
        ],
      }
    })
  ],
  server: {
    host: '0.0.0.0',
    proxy: {
      '/api': {
        target: backend,
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  }
})
