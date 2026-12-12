import '@voidable/theme';
import { mount } from './index';

const root = document.getElementById('app');
if (root) {
  mount(root, {
    apiBase: '',
    connected: true,
    route: window.location.pathname,
  });
}
