import { defineConfig } from 'vite';
import solid from 'vite-plugin-solid';
import { federation } from '@module-federation/vite';

export default defineConfig({
  base: '/ui/',
  plugins: [
    solid(),
    federation({
      name: 'hive',
      filename: 'remoteEntry.js',
      exposes: {
        './index': './src/index.tsx',
      },
      shared: {
        'solid-js': { singleton: true, requiredVersion: '^1.9.0' },
        'solid-js/web': { singleton: true },
        'solid-js/store': { singleton: true },
        '@voidable/ui': { singleton: true },
      },
    }),
  ],
  build: {
    target: 'esnext',
    outDir: 'dist',
    emptyOutDir: true,
  },
});
