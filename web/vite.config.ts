import { defineConfig } from 'vite';
import solid from '@solidjs/vite-plugin';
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
      // Solid stays unshared: each remote bundles its own runtime.
      shared: {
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
