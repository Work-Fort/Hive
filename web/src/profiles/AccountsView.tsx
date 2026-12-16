import { For, Show, createResource, createSignal } from 'solid-js';
import { createStore } from 'solid-js/store';
import { toast } from '@voidable/ui';
import type { Credential, ProviderAccount, ProviderAccountInput } from '../api';
import { ACCOUNT_KINDS, Errors, credentialChoices, isACP, isEmpty, knownKind, usesSharedLogin, validateAccount, validateModelID } from './model';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text } from './shared';
import { ProfilesStore, errorText } from './store';

export function AccountsView(props: { store: ProfilesStore; onShowAgents: (account: string) => void }) {
  const { store } = props;
  const [editing, setEditing] = createSignal<{ account?: ProviderAccount }>();
  const [removing, setRemoving] = createSignal<ProviderAccount>();
  const [models, setModels] = createSignal<ProviderAccount>();

  const users = (name: string) =>
    store.state.agents.filter((r) => r.profile?.effective?.account === name).length;

  const remove = async (name: string) => {
    await store.client().deleteAccount(name);
    toast({ color: 'success', description: `Account ${name} deleted.` });
    void store.load();
  };

  return (
    <void-section>
      <void-section-head>
        <h2>Provider accounts</h2>
        <p>Hive stores the name of each credential, never the key itself.</p>
        <void-actions>
          <void-button size="sm" variant="filled" on:void-click={() => setEditing({})}>
            Add account
          </void-button>
        </void-actions>
      </void-section-head>
      <Show
        when={store.state.accounts.length > 0}
        fallback={
          <void-empty bordered size="sm">
            <h3>No provider accounts</h3>
            <p>Add one before choosing a model for an agent.</p>
          </void-empty>
        }
      >
        <void-table attr:stack="" hoverable aria-label="Provider accounts">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Account</th>
                <th>Kind</th>
                <th>Runtime</th>
                <th>Endpoint</th>
                <th>Credential name</th>
                <th>Agents</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={store.state.accounts}>
                {(a) => (
                  <tr>
                    <td>
                      <strong>{a.name}</strong>
                      <div data-void-type="caption">{a.description}</div>
                    </td>
                    <td>{a.kind}</td>
                    <td>
                      {a.runtime}
                      <div data-void-type="caption">{a.harness}</div>
                    </td>
                    <td>{a.base_url || '-'}</td>
                    <td>{a.credential_ref || '-'}</td>
                    <td>
                      <Show when={users(a.name) > 0} fallback="0">
                        <void-button
                          variant="ghost"
                          size="sm"
                          aria-label={`Show agents on ${a.name}`}
                          on:void-click={() => props.onShowAgents(a.name)}
                        >
                          {users(a.name)}
                        </void-button>
                      </Show>
                    </td>
                    <td>
                      <void-actions>
                        <void-button variant="ghost" size="sm" aria-label={`Models on ${a.name}`} on:void-click={() => setModels(a)}>
                          Models
                        </void-button>
                        <void-button variant="ghost" size="sm" aria-label={`Edit ${a.name}`} on:void-click={() => setEditing({ account: a })}>
                          Edit
                        </void-button>
                        <void-button variant="ghost" size="sm" aria-label={`Delete ${a.name}`} on:void-click={() => setRemoving(a)}>
                          Delete
                        </void-button>
                      </void-actions>
                    </td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Show when={editing()} keyed>
        {(e) => <AccountEditor store={store} account={e.account} onClose={() => setEditing(undefined)} />}
      </Show>
      <Show when={models()} keyed>
        {(a) => <ModelsDrawer store={store} account={a} onClose={() => setModels(undefined)} />}
      </Show>
      <Show when={removing()} keyed>
        {(a) => (
          <ConfirmDialog
            title={`Delete ${a.name}?`}
            description="Its discovered models are deleted too. Hive refuses while an agent or team profile still selects the account."
            action="Delete account"
            onConfirm={() => remove(a.name)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

const CUSTOM_KIND = ' custom';
const CUSTOM_CREDENTIAL = ' custom';

function AccountEditor(props: { store: ProfilesStore; account?: ProviderAccount; onClose: () => void }) {
  const { store, account } = props;
  const defaults = account && knownKind(account.kind);
  // The API returns effective values; only those that differ are overrides.
  const override = (field: 'runtime' | 'harness' | 'provider') =>
    account && account[field] !== defaults?.[field] ? account[field] : '';

  const [name, setName] = createSignal(account?.name ?? '');
  const [customKind, setCustomKind] = createSignal(!!account && !defaults);
  const [form, setForm] = createStore<ProviderAccountInput>({
    kind: account?.kind ?? 'claude-acp',
    base_url: account?.base_url ?? '',
    credential_ref: account?.credential_ref ?? '',
    runtime: override('runtime'),
    harness: override('harness'),
    provider: override('provider'),
    description: account?.description ?? '',
  });
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const known = () => knownKind(form.kind);
  const fixed = () => !!known()?.fixed;
  const hidesBaseURL = () => isACP(form) || fixed();
  const input = (): ProviderAccountInput => ({
    ...form,
    ...(fixed() ? { runtime: '', harness: '', provider: '' } : {}),
    base_url: hidesBaseURL() ? '' : form.base_url.trim(),
    credential_ref: form.credential_ref.trim(),
  });
  const errors = (): Errors => (submitted() ? validateAccount(name(), input()) : {});

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    if (!isEmpty(errors())) return;
    setBusy(true);
    try {
      if (account) await store.client().updateAccount(account.name, input());
      else await store.client().createAccount(name(), input());
      toast({ color: 'success', description: `Account ${name()} saved.` });
      void store.load();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={account ? `Edit ${account.name}` : 'Add provider account'}
      description={
        account
          ? 'Agents on this account pick up the change at their next turn.'
          : 'An account is a subscription or endpoint that agents can run on.'
      }
      busy={busy()}
      submitLabel={account ? 'Save' : 'Add account'}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Show when={!account}>
        <Text
          label="Name"
          required
          value={name()}
          error={errors().name}
          helper="Cannot be changed later."
          placeholder="claude-work"
          onChange={setName}
        />
      </Show>
      <Choice
        label="Kind"
        required
        value={customKind() ? CUSTOM_KIND : form.kind}
        helper={known() ? `Runs on ${input().runtime || known()!.runtime} with ${input().harness || known()!.harness}.` : undefined}
        groups={[
          {
            options: [
              ...ACCOUNT_KINDS.map((k) => ({ value: k.kind, label: `${k.label}: ${k.kind}` })),
              { value: CUSTOM_KIND, label: 'Custom...' },
            ],
          },
        ]}
        onChange={(v) => {
          setCustomKind(v === CUSTOM_KIND);
          setForm({ kind: v === CUSTOM_KIND ? '' : v, runtime: '', harness: '', provider: '' });
        }}
      />
      <Show when={customKind()}>
        <Text label="Custom kind" required value={form.kind} error={errors().kind} placeholder="github-copilot" onChange={(v) => setForm('kind', v)} />
      </Show>
      <Show when={!hidesBaseURL()}>
        <Text
          label="Base URL"
          required={!!known()?.baseURLRequired}
          value={form.base_url}
          error={errors().base_url}
          helper={known()?.baseURLRequired ? 'Any http:// or https:// address.' : 'Leave empty for the provider default.'}
          placeholder="http://host:8000/v1"
          onChange={(v) => setForm('base_url', v)}
        />
      </Show>
      <CredentialPicker
        store={store}
        sharedLogin={usesSharedLogin(form)}
        required={!!known()?.credentialRequired}
        value={form.credential_ref}
        error={errors().credential_ref}
        onChange={(v) => setForm('credential_ref', v)}
      />
      <Show when={!known() || input().runtime || input().harness || input().provider}>
        <Text label="Runtime" required={!known()} value={form.runtime} error={errors().runtime} placeholder="adjutant-openai" onChange={(v) => setForm('runtime', v)} />
        <Text label="Harness" required={!known()} value={form.harness} error={errors().harness} placeholder="openai-loop" onChange={(v) => setForm('harness', v)} />
        <Text label="Provider" required={!known()} value={form.provider} error={errors().provider} placeholder="openai-compatible" onChange={(v) => setForm('provider', v)} />
      </Show>
      <Text label="Description" value={form.description} onChange={(v) => setForm('description', v)} />
    </FormDrawer>
  );
}

/** Picks a credential name that Hive knows, or takes any other as free text. */
function CredentialPicker(props: {
  store: ProfilesStore;
  /** Lists shared logins before secrets. */
  sharedLogin: boolean;
  required: boolean;
  value: string;
  error?: string;
  onChange: (value: string) => void;
}) {
  const [catalog] = createResource(() =>
    props.store
      .client()
      .listCredentials()
      .then((credentials) => ({ credentials, error: '' }))
      .catch((err: unknown) => ({ credentials: [] as Credential[], error: errorText(err) })),
  );
  // Stays set while typing, so a name that matches a known one keeps the input.
  const [typing, setTyping] = createSignal(false);

  const known = () => catalog()?.credentials ?? [];
  const pickable = () => catalog.loading || known().length > 0;
  const custom = () =>
    !pickable() || typing() || (!catalog.loading && props.value !== '' && !known().some((c) => c.ref === props.value));
  const choices = () => credentialChoices(known(), props.sharedLogin);
  const options = (list: Credential[]) => list.map((c) => ({ value: c.ref, label: c.ref }));

  const shares = () => ({ label: 'Shared logins', options: options(props.sharedLogin ? choices().preferred : choices().other) });
  const secrets = () => ({ label: 'Secrets', options: options(props.sharedLogin ? choices().other : choices().preferred) });
  const optional = () => (props.required ? '' : ' Optional.');

  return (
    <void-stack gap="inside">
      <Show when={pickable()}>
        <Choice
          label="Credential"
          required={props.required}
          value={custom() ? CUSTOM_CREDENTIAL : props.value}
          error={custom() ? undefined : props.error}
          helper={catalog.loading ? 'Loading credentials...' : `Names that Hive knows; the keys stay on the runtime.${optional()}`}
          groups={[
            {
              options: [
                { value: '', label: props.required ? 'Choose a credential' : 'None' },
                // Keeps the saved name selected until the list arrives.
                ...(catalog.loading && props.value ? [{ value: props.value, label: props.value }] : []),
              ],
            },
            ...(props.sharedLogin ? [shares(), secrets()] : [secrets(), shares()]),
            { label: 'Other', options: [{ value: CUSTOM_CREDENTIAL, label: 'Custom...' }] },
          ]}
          onChange={(v) => {
            setTyping(v === CUSTOM_CREDENTIAL);
            props.onChange(v === CUSTOM_CREDENTIAL ? '' : v);
          }}
        />
      </Show>
      <Show when={custom()}>
        <Text
          label={pickable() ? 'Custom credential name' : 'Credential name'}
          required={props.required}
          value={props.value}
          error={props.error}
          helper={
            catalog()?.error
              ? `Known credentials are unavailable: ${catalog()!.error}`
              : `The name of the secret or shared login on the runtime, not the key.${optional()}`
          }
          placeholder="claude-work"
          onChange={(v) => {
            setTyping(true);
            props.onChange(v);
          }}
        />
      </Show>
    </void-stack>
  );
}

function ModelsDrawer(props: { store: ProfilesStore; account: ProviderAccount; onClose: () => void }) {
  const { store, account } = props;
  const [catalog, { mutate }] = createResource(() => store.client().listModels(account.name));
  const [id, setID] = createSignal('');
  const [contextWindow, setContextWindow] = createSignal<number | null>(null);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const models = () => (catalog.error ? [] : (catalog()?.models ?? []));

  const add = async () => {
    setSubmitted(true);
    setFailure('');
    if (validateModelID(id().trim())) return;
    setBusy(true);
    try {
      const window = contextWindow();
      mutate(
        await store.client().addModels(account.name, [
          { id: id().trim(), ...(window ? { context_window: window } : {}) },
        ]),
      );
      setID('');
      setContextWindow(null);
      setSubmitted(false);
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={`Models on ${account.name}`}
      description="Runtimes report the models they find. You can add one by hand; models are never removed."
      busy={busy()}
      submitLabel="Add model"
      closeLabel="Close"
      onSubmit={() => void add()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Models could not be loaded" message={catalog.error ? errorText(catalog.error) : ''} />
      <ErrorAlert title="Not added" message={failure()} />
      <Show
        when={models().length > 0}
        fallback={<p>{catalog.loading ? 'Loading models...' : 'No models discovered yet.'}</p>}
      >
        <void-table compact scrollable attr:max-height="20rem" aria-label={`Models on ${account.name}`}>
          <table>
            <thead>
              <tr>
                <th>Model</th>
                <th data-numeric>Context window</th>
                <th>Preset</th>
              </tr>
            </thead>
            <tbody>
              <For each={models()}>
                {(m) => (
                  <tr>
                    <td>
                      <span data-void-type="code">{m.id}</span>
                    </td>
                    <td data-numeric>{m.context_window?.toLocaleString('en-US') ?? '-'}</td>
                    <td>{m.preset ?? '-'}</td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Text
        label="Model ID"
        required
        value={id()}
        error={submitted() ? validateModelID(id().trim()) : undefined}
        placeholder="vendor/model-name"
        onChange={setID}
      />
      <void-field label="Context window" helper="Tokens. Optional.">
        <void-number-input
          value={contextWindow()}
          min={1}
          step={1000}
          precision={0}
          controls="right"
          on:void-input={(ev) => setContextWindow(ev.detail.value)}
          on:void-change={(ev) => setContextWindow(ev.detail.value)}
        />
      </void-field>
    </FormDrawer>
  );
}
