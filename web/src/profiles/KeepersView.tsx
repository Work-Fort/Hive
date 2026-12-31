import { Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import type { HiveClient, KeeperSettings } from '../api';
import { on } from '../events';
import { createReload } from '../reactive';
import { ErrorAlert, ListProblemNotice, Text, listProblem } from './shared';
import { errorText } from './store';

/** The default keepers of new accounts. Shown to holders of policy:manage or policy:admin only. */
export function KeepersView(props: { client: HiveClient; refresh: number }) {
  const settings = createReload(
    () => [props.client, props.refresh],
    () => props.client.getKeeperSettings(),
    undefined as KeeperSettings | undefined,
  );
  return (
    <void-section aria-label="Default keepers">
      <void-section-head>
        <h2>Default keepers</h2>
        <p>Default sign-in keepers used when creating new provider accounts.</p>
      </void-section-head>
      <ListProblemNotice
        problem={settings.error() ? listProblem(settings.error()) : undefined}
        what="the default keepers"
        capability="policy:manage"
      />
      <Show when={!settings.error() && settings.value()} keyed>
        {(s) => <KeepersForm client={props.client} settings={s} onSaved={(saved) => settings.mutate(() => saved)} />}
      </Show>
    </void-section>
  );
}

function KeepersForm(props: { client: HiveClient; settings: KeeperSettings; onSaved: (saved: KeeperSettings) => void }) {
  const { client, settings } = props;
  const [keeper, setKeeper] = createSignal(settings.default_keeper ?? '');
  const [loginKeeper, setLoginKeeper] = createSignal(settings.default_login_keeper ?? '');
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  /** Only what was changed here, so that a change by someone else stays. */
  const change = (): KeeperSettings => {
    const out: KeeperSettings = {};
    if (keeper().trim() !== (settings.default_keeper ?? '')) out.default_keeper = keeper().trim();
    if (loginKeeper().trim() !== (settings.default_login_keeper ?? '')) out.default_login_keeper = loginKeeper().trim();
    return out;
  };
  const unchanged = () => Object.keys(change()).length === 0;

  const save = async () => {
    if (busy() || unchanged()) return;
    setFailure('');
    setBusy(true);
    try {
      const saved = await client.putKeeperSettings(change());
      toast({ color: 'success', description: 'Default keepers saved.' });
      props.onSaved(saved);
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form
      novalidate
      onSubmit={(ev) => {
        ev.preventDefault();
        void save();
      }}
    >
      <void-stack gap="stack">
        <ErrorAlert title="Not saved" message={failure()} />
        <Text label="Default ChatGPT keeper" value={keeper()} disabled={busy()} onChange={setKeeper} />
        <Text label="Suggested login keeper" value={loginKeeper()} disabled={busy()} onChange={setLoginKeeper} />
        <void-actions>
          <void-button variant="filled" disabled={busy() || unchanged()} ref={on('void-button', { 'void-click': () => void save() })}>
            Save
          </void-button>
        </void-actions>
      </void-stack>
      {/* Lets Enter submit. */}
      <button type="submit" hidden />
    </form>
  );
}
