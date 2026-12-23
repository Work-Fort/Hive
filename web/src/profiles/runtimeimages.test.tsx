// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import type { RuntimeImage } from '../api';
import { type Call, button, click, fakeHive, menu, modals, type as typeIn } from '../testing';

describe('runtime images', () => {
  let el: HTMLElement;
  let images: RuntimeImage[];
  let hive: ReturnType<typeof fakeHive>;

  beforeEach(() => {
    images = [{ runtime: 'adjutant-acp', tool_set: 'dev', image: 'localhost/x:v1' }];
    el = document.createElement('div');
    document.body.append(el);
  });

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  async function open(routes: Record<string, unknown> = {}) {
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      // ProtoJSON leaves an empty list out.
      '/v1/runtime-images': () => (images.length > 0 ? { images } : {}),
      ...routes,
    });
    mount(el, { apiBase: '', route: '/hive/images' });
    await vi.waitFor(() => button('Add image', el));
  }

  const table = () => el.querySelector('void-table[aria-label="Runtime images"]');

  async function add(runtime: string, toolSet: string, image: string) {
    click(button('Add image', el));
    typeIn(modals(el)[0], 'Runtime', runtime);
    typeIn(modals(el)[0], 'Tool set', toolSet);
    typeIn(modals(el)[0], 'Image', image);
    click(button('Add image', modals(el)[0]));
  }

  it('lists the images', async () => {
    await open();
    await vi.waitFor(() => expect(table()?.textContent).toContain('localhost/x:v1'));
    expect(table()?.textContent).toContain('adjutant-acp');
    expect(table()?.textContent).toContain('dev');
  });

  it('adds an image and reads the list again', async () => {
    images = [];
    await open({
      'PUT /v1/runtime-images/adjutant-acp/web%2Fui': ({ body }: Call) => {
        images = [{ runtime: 'adjutant-acp', tool_set: 'web/ui', ...(body as { image: string }) }];
        return images[0];
      },
    });
    await vi.waitFor(() => expect(el.textContent).toContain('No runtime images'));
    await add('adjutant-acp', 'web/ui', 'localhost/y:v2');
    await vi.waitFor(() => expect(table()?.textContent).toContain('localhost/y:v2'));
    expect(hive.writes()).toEqual([
      { method: 'PUT', url: '/v1/runtime-images/adjutant-acp/web%2Fui', body: { image: 'localhost/y:v2' } },
    ]);
  });

  it('shows why an image was refused', async () => {
    await open({ 'PUT /v1/runtime-images/claude/dev': { $status: 409, detail: 'image is listed twice' } });
    await add('claude', 'dev', 'localhost/x:v1');
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('image is listed twice'));
  });

  it('removes an image after a confirmation', async () => {
    await open({
      'DELETE /v1/runtime-images/adjutant-acp/dev': () => {
        images = [];
      },
    });
    await vi.waitFor(() => expect(table()).toBeTruthy());
    menu(el, 'More actions for adjutant-acp dev', 'delete');
    expect(hive.writes()).toEqual([]);
    click(button('Remove image', modals(el)[0]));
    await vi.waitFor(() => expect(el.textContent).toContain('No runtime images'));
    expect(hive.writes()).toEqual([{ method: 'DELETE', url: '/v1/runtime-images/adjutant-acp/dev', body: undefined }]);
  });
});
