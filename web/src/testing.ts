import { vi } from 'vitest';
import { flush } from 'solid-js';

export interface Call {
  method: string;
  url: string;
  body?: unknown;
}

/**
 * Stubs fetch with a fake Hive. `routes` answers by "METHOD url" or, for
 * reads, by url alone; a function computes the answer from the call. A value
 * of the form `{ status, body }` under the `$status` key replies with an error.
 */
export function fakeHive(routes: Record<string, unknown>) {
  const calls: Call[] = [];
  vi.stubGlobal('fetch', async (url: string, init: RequestInit = {}) => {
    const method = init.method ?? 'GET';
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
    const call = { method, url, body };
    calls.push(call);
    let answer = routes[`${method} ${url}`] ?? (method === 'GET' ? routes[url] : undefined);
    if (typeof answer === 'function') answer = await answer(call);
    if (answer && typeof answer === 'object' && '$status' in answer) {
      const { $status, ...rest } = answer as { $status: number };
      return new Response(JSON.stringify(rest), { status: $status });
    }
    if (answer === undefined && method === 'DELETE') return new Response(null, { status: 204 });
    return new Response(JSON.stringify(answer ?? (method === 'GET' ? [] : {})));
  });
  return {
    calls,
    writes: () => calls.filter((c) => c.method !== 'GET'),
  };
}

export const busy = (el: HTMLElement) => el.getAttribute('data-wf-busy');

/** Finds a button by its aria-label attribute or text. */
export function button(name: string, root: ParentNode = document): Element {
  const found = [...root.querySelectorAll('void-button')].find(
    (b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name,
  );
  if (!found) throw new Error(`no button ${name}`);
  return found;
}

export function click(target: Element) {
  target.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
  flush();
}

export function modals(root: ParentNode = document): Element[] {
  return [...root.querySelectorAll('void-drawer, void-dialog')];
}

/** Types into the input of the field with this label. */
export function type(root: ParentNode, label: string, value: string) {
  const field = [...root.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label);
  const input = field?.querySelector('void-input, void-textarea');
  if (!input) throw new Error(`no input ${label}`);
  input.dispatchEvent(new CustomEvent('void-input', { detail: { value } }));
  flush();
}

/** Picks an option of the select of the field with this label. */
export function choose(root: ParentNode, label: string, value: string) {
  const field = [...root.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label);
  const select = field?.querySelector('void-select');
  if (!select) throw new Error(`no select ${label}`);
  select.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
  flush();
}

export function closeModal(modal: Element) {
  modal.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
  flush();
}

/** An attribute, such as error or helper, of the field with this label. */
export function fieldAttr(root: ParentNode, label: string, attr: string): string | null | undefined {
  const field = [...root.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label);
  return field?.getAttribute(attr);
}
