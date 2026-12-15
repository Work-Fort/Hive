import solid from 'vite-plugin-solid';
import { defineConfig } from 'vitest/config';

// Skips the federation plugin of vite.config.ts. Component tests (.test.tsx)
// choose a DOM with a @vitest-environment comment.
export default defineConfig({
  plugins: [solid()],
  test: { environment: 'node', include: ['src/**/*.test.{ts,tsx}'] },
});
