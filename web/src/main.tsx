import '@voidable/theme';
import { mount } from './index';

// Logs misused void-* markup to the console; never part of a build.
if (import.meta.env.DEV) void import('@voidable/ui/dev');

const root = document.getElementById('app');
if (root) {
  mount(root, {
    apiBase: '',
    connected: true,
    route: window.location.pathname,
  });
}
