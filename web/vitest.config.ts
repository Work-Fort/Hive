import { defineConfig } from 'vitest/config';

// The tests cover plain TypeScript, so they skip the Solid and federation
// plugins of vite.config.ts.
export default defineConfig({
  test: { environment: 'node', include: ['src/**/*.test.ts'] },
});
