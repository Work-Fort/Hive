import { vi } from 'vitest';
import { flush } from 'solid-js';

export interface Call {
  method: string;
  url: string;
  body?: unknown;
  /** The If-Match header, when sent. */
  ifMatch?: string;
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
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : (init.body ?? undefined);
    const ifMatch = (init.headers as Record<string, string> | undefined)?.['If-Match'];
    // Without a route for them, this Hive keeps files in its database.
    if (method === 'POST' && url.endsWith('/attachments/uploads') && !(`POST ${url}` in routes)) return new Response('{}', { status: 405 });
    const call: Call = ifMatch === undefined ? { method, url, body } : { method, url, body, ifMatch };
    calls.push(call);
    let answer = routes[`${method} ${url}`] ?? (method === 'GET' ? routes[url] : undefined);
    if (typeof answer === 'function') answer = await answer(call);
    if (answer && typeof answer === 'object' && '$status' in answer) {
      const { $status, ...rest } = answer as { $status: number };
      return new Response(JSON.stringify(rest), { status: $status });
    }
    if (answer === undefined && method === 'DELETE') return new Response(null, { status: 204 });
    // Without a list of every profile, the UI reads them one by one, as from an older Hive.
    if (answer === undefined && url === '/v1/agent-profiles') return new Response('{}', { status: 404 });
    return new Response(JSON.stringify(answer ?? (method === 'GET' ? [] : {})));
  });
  return {
    calls,
    // The authorization check is a POST that only reads.
    writes: () => calls.filter((c) => c.method !== 'GET' && c.url !== '/v1/authz/check'),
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

/** An attribute, such as error, of the field with this label. */
export function fieldAttr(root: ParentNode, label: string, attr: string): string | null | undefined {
  const field = [...root.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label);
  return field?.getAttribute(attr);
}

/** The helper text of the field with this label. */
export function fieldHelper(root: ParentNode, label: string): string | null | undefined {
  const field = [...root.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label);
  return field?.querySelector('void-field-helper')?.textContent;
}

/** The page of one domain: agents, teams, roles, memory or accounts. */
export function domain(root: ParentNode, name: string): HTMLElement {
  const page = root.querySelector<HTMLElement>(`void-page[data-domain="${name}"]`);
  if (!page) throw new Error(`no domain ${name}`);
  return page;
}

/** Chooses an item of the row menu whose button has this label. */
export function menu(root: ParentNode, label: string, value: string) {
  const trigger = [...root.querySelectorAll('void-dropdown-menu-trigger void-button')].find(
    (b) => b.getAttribute('aria-label') === label,
  );
  if (!trigger) throw new Error(`no menu ${label}`);
  const item = trigger.closest('void-dropdown-menu')?.querySelector(`void-dropdown-menu-item[value="${value}"]`);
  if (!item) throw new Error(`no item ${value} in menu ${label}`);
  if (item.hasAttribute('disabled')) throw new Error(`item ${value} in menu ${label} is disabled`);
  item.dispatchEvent(new CustomEvent('void-select', { bubbles: true, detail: { item, value } }));
  flush();
}

/** Picks a segment of the segmented control with this aria-label. */
export function segment(root: ParentNode, label: string, value: string) {
  const control = [...root.querySelectorAll('void-segmented-control')].find((c) => c.getAttribute('aria-label') === label);
  if (!control) throw new Error(`no segmented control ${label}`);
  control.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
  flush();
}

/** Opens a tab of the tabs whose list has this aria-label. */
export function tab(root: ParentNode, label: string, value: string) {
  const list = [...root.querySelectorAll('void-tabs-list')].find((l) => l.getAttribute('aria-label') === label);
  if (!list) throw new Error(`no tabs ${label}`);
  const trigger = list.querySelector<HTMLElement>(`void-tabs-trigger[value="${value}"]`);
  if (!trigger) throw new Error(`no tab ${value} in ${label}`);
  trigger.click();
  flush();
}
