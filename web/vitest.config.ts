import solid from '@solidjs/vite-plugin';
import { defineConfig } from 'vitest/config';

// Skips the federation plugin of vite.config.ts. Every test runs in a DOM:
// @solidjs/vite-plugin compiles for the server when the environment is node.
export default defineConfig({
  plugins: [solid()],
  test: { environment: 'happy-dom', include: ['src/**/*.test.{ts,tsx}'] },
});
