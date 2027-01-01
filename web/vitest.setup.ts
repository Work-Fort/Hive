import { afterAll } from 'vitest';

// A toast still on screen when a test file ends keeps its timers, and they can
// fire after the DOM is gone. Removing the container clears them.
afterAll(() => {
  for (const c of document.querySelectorAll('void-toast-container')) c.remove();
});
