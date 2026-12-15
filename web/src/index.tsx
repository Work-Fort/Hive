import '@voidable/ui';
import { render } from 'solid-js/web';
import { App, HiveAppProps } from './App';
import { BUSY_ATTRIBUTE, BusyContext, createBusyTracker } from './busy';

export interface ScopeManifest {
  name: string;
  label: string;
  route: string;
  display: 'nav' | 'menu';
  setup_mode?: boolean;
  admin_only?: boolean;
  ws_paths?: string[];
  notification_path?: string | null;
}

export const manifest: ScopeManifest = {
  name: 'hive',
  label: 'Hive',
  route: '/hive',
  display: 'nav',
  setup_mode: false,
  admin_only: false,
  ws_paths: [],
  notification_path: null,
};

const cleanups = new WeakMap<HTMLElement, () => void>();

export function mount(el: HTMLElement, props: HiveAppProps): void {
  unmount(el);
  const acquireBusy = createBusyTracker(el);
  const dispose = render(
    () => (
      <BusyContext.Provider value={acquireBusy}>
        <App {...props} />
      </BusyContext.Provider>
    ),
    el,
  );
  cleanups.set(el, dispose);
}

export function unmount(el: HTMLElement): void {
  const dispose = cleanups.get(el);
  if (dispose) {
    dispose();
    cleanups.delete(el);
  }
  el.removeAttribute(BUSY_ATTRIBUTE);
  el.replaceChildren();
}
