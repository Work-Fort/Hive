import { For, Show, createSignal, createStore, onSettled } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { APIError, type AccountSignIn, type Credential, type ProviderAccount, type ProviderAccountInput } from '../api';
import { type Reload, createLoad, createReload, fieldSetter } from '../reactive';
import { ACCOUNT_KINDS, Errors, credentialChoices, isACP, isEmpty, keptKey, knownKind, signInProgram, startsSignIn, suggestName, takesKey, usesSharedLogin, validateAccount, validateModelID } from './model';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text } from './shared';
import { ProfilesStore, errorText } from './store';
import { SIGN_IN_POLL_MS, SIGN_IN_PROVIDER, SignInDrawer, signInBridge, signInStateView } from './SignIn';
import { ProgramSignInDrawer, canSeal, reasonText } from './ProgramSignIn';
import { UseAccountDrawer } from './UseAccount';
import { ApiKeyDrawer, keyStateView } from './ApiKey';
import { RowMenu } from '../ui';

export function AccountsView(props: { store: ProfilesStore; onShowAgents: (account: string) => void }) {
  const { store } = props;
  const [editing, setEditing] = createSignal<{ account?: ProviderAccount }>();
  const [removing, setRemoving] = createSignal<ProviderAccount>();
  const [models, setModels] = createSignal<ProviderAccount>();
  const [using, setUsing] = createSignal<ProviderAccount>();
  const [signingIn, setSigningIn] = createSignal<{ account: ProviderAccount; autoStart?: boolean }>();
  const [keying, setKeying] = createSignal<ProviderAccount>();

  // Read again after every load of the accounts; null when a read failed.
  const signIns: Reload<Record<string, AccountSignIn | null>> = createReload(
    () => store.state.loading,
    async () => {
      if (store.state.loading) return signIns.value();
      const names = store.state.accounts.filter((a) => a.kind === SIGN_IN_PROVIDER || startsSignIn(a) || keptKey(a)).map((a) => a.name);
      const states = await Promise.all(names.map((name) => store.client().getSignIn(name).catch(() => null)));
      return Object.fromEntries(names.map((name, i) => [name, states[i]]));
    },
    {},
  );
  onSettled(() => {
    const poll = setInterval(() => {
      if (Object.values(signIns.value()).some((s) => s?.state === 'waiting_for_receiver')) void signIns.reload();
    }, SIGN_IN_POLL_MS);
    return () => clearInterval(poll);
  });
  const needsSignIn = (name: string) => {
    const s = signIns.value()[name];
    return s !== undefined && s?.state !== 'connected' && s?.state !== 'waiting_for_receiver';
  };
  /** A program account that had a sign-in, or whose renewal failed, is signed in to again. */
  const again = (a: ProviderAccount) => startsSignIn(a) && ['connected', 'failed'].includes(signIns.value()[a.name]?.state ?? '');
  const connectedHere = (name: string) => signIns.value()[name]?.state === 'connected';
  const closeSignIn = () => {
    setSigningIn(undefined);
    void signIns.reload();
  };
  const closeKey = () => {
    setKeying(undefined);
    void signIns.reload();
  };
  /** A key account that has had a working key replaces it. */
  const replacesKey = (name: string) => !!signIns.value()[name]?.connected;

  const users = (name: string) =>
    store.state.agents.filter((r) => r.profile?.effective?.account === name).length;

  /** Ready, but neither a team nor an agent uses it: adding it was not finished. */
  const unused = (a: ProviderAccount) =>
    store.state.loaded &&
    (!(a.kind === SIGN_IN_PROVIDER || startsSignIn(a) || keptKey(a)) || connectedHere(a.name)) &&
    users(a.name) === 0 &&
    !store.state.teams.some((t) => t.profile?.profile?.account === a.name);

  const remove = async (name: string) => {
    await store.client().deleteAccount(name);
    toast({ color: 'success', description: `Account ${name} deleted.` });
    void store.load();
  };

  return (
    <void-section aria-label="Provider accounts">
      <void-section-head>
        <h2>Provider accounts</h2>
        <p>Hive stores the name of each credential, never the key itself.</p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add account
          </void-button>
        </void-actions>
      </void-section-head>
      <Show
        when={store.state.accounts.length > 0}
        fallback={
          <void-empty size="sm">
            <h3>No provider accounts</h3>
            <p>Add one before choosing a model for an agent.</p>
          </void-empty>
        }
      >
        <void-table stack="48rem" hoverable aria-label="Provider accounts">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Account</th>
                <th>Kind</th>
                <th>Runtime</th>
                <th>Sign-in</th>
                <th>Endpoint</th>
                <th>Credential name</th>
                <th data-align="end">Agents</th>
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
                    <td data-signin-account={a.name}>
                      <Show when={signIns.value()[a.name]} fallback="-">
                        {(s) => (
                          <>
                            <void-state color={(keptKey(a) ? keyStateView : signInStateView)(s().state).color}>
                              {(keptKey(a) ? keyStateView : signInStateView)(s().state).label}
                            </void-state>
                            <Show when={s().state === 'failed' && s().reason}>
                              <div data-void-type="caption">{startsSignIn(a) || keptKey(a) ? reasonText(s().reason) : s().reason}</div>
                            </Show>
                          </>
                        )}
                      </Show>
                    </td>
                    <td>{a.base_url || '-'}</td>
                    <td>{a.credential_ref || '-'}</td>
                    <td data-align="end">
                      <void-button
                        variant="outline"
                        size="sm"
                        disabled={users(a.name) === 0}
                        aria-label={`Show agents on ${a.name}`}
                        ref={on('void-button', { 'void-click': () => props.onShowAgents(a.name) })}
                      >
                        {users(a.name)}
                      </void-button>
                    </td>
                    <td>
                      <void-actions>
                        <Show when={keptKey(a) && needsSignIn(a.name)}>
                          <void-button size="sm" aria-label={`Enter a key for ${a.name}`} ref={on('void-button', { 'void-click': () => setKeying(a) })}>
                            Enter key
                          </void-button>
                        </Show>
                        <Show when={!keptKey(a) && needsSignIn(a.name)}>
                          <void-button size="sm" aria-label={`${again(a) ? 'Sign in again to' : 'Sign in to'} ${a.name}`} ref={on('void-button', { 'void-click': () => setSigningIn({ account: a }) })}>
                            {again(a) ? 'Sign in again' : 'Sign in'}
                          </void-button>
                        </Show>
                        <Show when={unused(a) && !needsSignIn(a.name)}>
                          <void-button size="sm" aria-label={`Choose a model for ${a.name}`} ref={on('void-button', { 'void-click': () => setUsing(a) })}>
                            Choose a model
                          </void-button>
                        </Show>
                        <void-button variant="outline" size="sm" aria-label={`Edit ${a.name}`} ref={on('void-button', { 'void-click': () => setEditing({ account: a }) })}>
                          Edit
                        </void-button>
                        <RowMenu
                          label={`More actions for ${a.name}`}
                          items={[
                            { value: 'agents', label: 'View agents', disabled: users(a.name) === 0 },
                            ...(a.kind === SIGN_IN_PROVIDER || startsSignIn(a) ? [{ value: 'signin', label: again(a) ? 'Sign in again' : 'Sign in' }] : []),
                            ...(keptKey(a) ? [{ value: 'key', label: replacesKey(a.name) ? 'Replace key' : 'Enter key' }] : []),
                            { value: 'use', label: 'Choose model and teams' },
                            { value: 'models', label: 'Models' },
                            { value: 'delete', label: 'Delete', destructive: true, separated: true },
                          ]}
                          onSelect={(v) => {
                            if (v === 'agents') props.onShowAgents(a.name);
                            else if (v === 'signin') setSigningIn({ account: a });
                            else if (v === 'key') setKeying(a);
                            else if (v === 'use') setUsing(a);
                            else if (v === 'models') setModels(a);
                            else if (v === 'delete') setRemoving(a);
                          }}
                        />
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
        {(e) => (
          <AccountEditor
            store={store}
            account={e.account}
            onSignIn={(account) => {
              setEditing(undefined);
              setSigningIn({ account, autoStart: true });
            }}
            onEnterKey={(account) => {
              setEditing(undefined);
              setKeying(account);
            }}
            onCreated={(account) => {
              setEditing(undefined);
              setUsing(account);
            }}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={models()} keyed>
        {(a) => <ModelsDrawer store={store} account={a} onClose={() => setModels(undefined)} />}
      </Show>
      <Show when={using()} keyed>
        {(a) => <UseAccountDrawer store={store} account={a} onClose={() => setUsing(undefined)} />}
      </Show>
      <Show when={signingIn()} keyed>
        {(s) => {
          const drawerProps = {
            store,
            account: s.account,
            autoStart: s.autoStart,
            onChooseModel: () => {
              closeSignIn();
              setUsing(s.account);
            },
            onClose: closeSignIn,
          };
          return startsSignIn(s.account) ? <ProgramSignInDrawer {...drawerProps} /> : <SignInDrawer {...drawerProps} />;
        }}
      </Show>
      <Show when={keying()} keyed>
        {(a) => (
          <ApiKeyDrawer
            store={store}
            account={a}
            onChooseModel={() => {
              closeKey();
              setUsing(a);
            }}
            onClose={closeKey}
          />
        )}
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

function AccountEditor(props: {
  store: ProfilesStore;
  account?: ProviderAccount;
  /** Signs in to the account just created. */
  onSignIn: (account: ProviderAccount) => void;
  /** Enters the key of the account just created. */
  onEnterKey: (account: ProviderAccount) => void;
  /** Goes on to the model and teams of the account just created. */
  onCreated: (account: ProviderAccount) => void;
  onClose: () => void;
}) {
  const { store, account } = props;
  const defaults = account && knownKind(account.kind);
  // The API returns effective values; only those that differ are overrides.
  const override = (field: 'runtime' | 'harness' | 'provider') =>
    account && account[field] !== defaults?.[field] ? account[field] : '';

  /** The name the user typed; until then a suggested one follows the kind. */
  const [typedName, setTypedName] = createSignal<string>();
  /** A name that the server refused because it is in use. */
  const [takenName, setTakenName] = createSignal<string>();
  const [customKind, setCustomKind] = createSignal(!!account && !defaults);
  const [form, setForm] = createStore<ProviderAccountInput>({
    kind: account?.kind ?? 'claude-acp',
    base_url: account?.base_url ?? '',
    credential_ref: account?.credential_ref ?? '',
    runtime: override('runtime'),
    harness: override('harness'),
    provider: override('provider'),
    description: account?.description ?? '',
    keeper: account?.keeper ?? '',
  });
  const setField = fieldSetter(setForm);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const known = () => knownKind(form.kind);
  const fixed = () => !!known()?.fixed;
  const hidesBaseURL = () => isACP(form) || fixed();
  const signsIn = () => form.kind === SIGN_IN_PROVIDER;
  /** Hive names the credential of an account that becomes a sign-in account. */
  const namesCredential = () => signsIn() && account?.kind !== SIGN_IN_PROVIDER;

  // Names of other logins in the share; the server checks them again.
  const credentials = createLoad(() => (account ? Promise.resolve([]) : store.client().listCredentials()));
  const settings = createLoad(() => (account ? Promise.resolve(undefined) : store.client().getSignInSettings()));
  // Claude and Antigravity: sign in from here with the installation's login keeper, or use a sign-in that exists.
  const program = () => (account ? undefined : signInProgram(form.kind));
  const loginKeeper = () => settings.value()?.default_login_keeper?.trim() ?? '';
  const [how, setHow] = createSignal<'here' | 'existing'>('here');
  const here = () => !!program() && !!loginKeeper() && how() === 'here';
  // API keys: enter one here, kept by the installation's default keeper, or name an existing credential.
  const keyKind = () => !account && takesKey(form.kind);
  const defaultKeeper = () => settings.value()?.default_keeper?.trim() ?? '';
  const [keyHow, setKeyHow] = createSignal<'enter' | 'existing'>('enter');
  const entersKey = () => keyKind() && !!defaultKeeper() && keyHow() === 'enter';
  const name = () =>
    account?.name ??
    typedName() ??
    (signsIn()
      ? suggestName('chatgpt', store.state.accounts, credentials.value())
      : here()
        ? suggestName(form.kind === 'claude-acp' ? 'claude' : 'antigravity', store.state.accounts, credentials.value())
        : '');
  const creatingSignIn = () => !account && signsIn();
  /** Why a new account could not be signed in to from here. */
  const blocked = (): { title: string; message: string } | undefined => {
    if (entersKey() && !canSeal()) {
      return {
        title: 'Entering a key needs an up-to-date WorkFort app',
        message: 'Update WorkFort and open this page again, or use an existing credential.',
      };
    }
    if (here() && !canSeal()) {
      return {
        title: 'Signing in from here needs an up-to-date WorkFort app',
        message: 'Open this page in the latest WorkFort app, or add the account with an existing sign-in.',
      };
    }
    if (!creatingSignIn() || settings.loading()) return undefined;
    if (!form.keeper?.trim() && !settings.value()?.default_keeper) {
      return settings.error()
        ? { title: 'Sign-in could not be checked', message: errorText(settings.error()) }
        : {
            title: "ChatGPT sign-in isn't available on this installation",
            message: 'The service that keeps you signed in is not set up here. Ask the person who runs this WorkFort installation.',
          };
    }
    if (!signInBridge(SIGN_IN_PROVIDER)) {
      return {
        title: 'Signing in needs the WorkFort desktop app',
        message: 'It does not work in a normal browser yet. Open this page in the desktop app to add ChatGPT.',
      };
    }
    return undefined;
  };
  /** An account for an existing credential or keeper can be saved without signing in. */
  const saveOnly = () => !!blocked() && !!(form.credential_ref.trim() || form.keeper?.trim());
  const continues = () => creatingSignIn() && !saveOnly();
  const input = (): ProviderAccountInput => {
    const { keeper, ...rest } = form;
    return {
      ...rest,
      ...(fixed() ? { runtime: '', harness: '', provider: '' } : {}),
      base_url: hidesBaseURL() ? '' : form.base_url.trim(),
      credential_ref: here() || entersKey() ? '' : form.credential_ref.trim(),
      // The form shows a keeper field only for sign-in accounts. Other accounts keep theirs
      // (omitted = unchanged), unless the kind changed away from sign-in: then clear it.
      ...(here()
        ? { keeper: loginKeeper() }
        : entersKey()
        ? { keeper: defaultKeeper() }
        : signsIn()
        ? { keeper: (keeper ?? '').trim() }
        : account?.keeper && account.kind !== form.kind
          ? { keeper: '' }
          : {}),
    };
  };
  const errors = (): Errors => {
    if (!submitted()) return {};
    const found = validateAccount(name(), input(), account);
    // The sign-in names its own login.
    if (here() || entersKey()) delete found.credential_ref;
    if (!found.name && (signsIn() || here() || entersKey()) && takenName() === name()) found.name = 'This name is already in use. Choose another name.';
    return found;
  };

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    // Whether to sign in here depends on the installation's settings: a short, finite wait.
    for (let i = 0; i < 100 && (program() || keyKind()) && settings.loading(); i++) await new Promise((r) => setTimeout(r, 50));
    if (!isEmpty(errors())) return;
    const sent = name();
    const names = (creatingSignIn() || here() || entersKey()) && !input().credential_ref;
    setBusy(true);
    try {
      if (account) await store.client().updateAccount(account.name, input());
      else {
        const signIn = continues() || here();
        const key = entersKey();
        const created = await store.client().createAccount(sent, input());
        if (key) {
          void store.load();
          props.onEnterKey(created);
          return;
        }
        if (signIn) {
          void store.load();
          props.onSignIn(created);
          return;
        }
        toast({ color: 'success', description: `Account ${sent} saved.` });
        props.onCreated(created);
        return;
      }
      toast({ color: 'success', description: `Account ${sent} saved.` });
      void store.load();
      props.onClose();
    } catch (err) {
      // Without a credential of its own, only the name can clash.
      if (names && err instanceof APIError && err.status === 409) {
        setTypedName(sent);
        setTakenName(sent);
      } else setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const credential = () => (
    <CredentialPicker
      store={store}
      sharedLogin={usesSharedLogin(form)}
      required={!!known()?.credentialRequired && !namesCredential()}
      emptyLabel={namesCredential() ? 'Named after the account' : undefined}
      value={form.credential_ref}
      error={errors().credential_ref}
      onChange={(v) => setField('credential_ref', v)}
    />
  );

  return (
    <FormDrawer
      title={account ? `Edit ${account.name}` : 'Add provider account'}
      description={
        account
          ? 'Agents on this account pick up compatible same-runtime changes at their next turn; a different runtime or ACP harness, or a credential their VM does not mount, needs a replacement.'
          : 'An account is a subscription or endpoint that agents can run on.'
      }
      busy={busy()}
      submitLabel={account ? 'Save' : continues() ? 'Continue with ChatGPT' : here() ? `Sign in to ${program()!.provider}` : entersKey() ? 'Continue to the key' : 'Add account'}
      submitDisabled={(continues() && (settings.loading() || credentials.loading() || !!blocked())) || (!!program() && !!blocked()) || (entersKey() && (!!blocked() || settings.loading()))}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Show when={blocked()}>
        {(b) => (
          <void-alert color="warning" data-signin-blocked>
            <void-alert-title>{b().title}</void-alert-title>
            <void-alert-description>{b().message}</void-alert-description>
          </void-alert>
        )}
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
          const kind = v === CUSTOM_KIND ? '' : v;
          setForm((f) => {
            // A credential or keeper chosen for another way to sign in does not carry over.
            if (kind === account?.kind) {
              f.credential_ref = account.credential_ref ?? '';
              f.keeper = account.keeper ?? '';
            } else if (kind === SIGN_IN_PROVIDER || f.kind === SIGN_IN_PROVIDER) {
              f.credential_ref = '';
              f.keeper = '';
            }
            f.kind = kind;
            f.runtime = '';
            f.harness = '';
            f.provider = '';
          });
        }}
      />
      <Show when={program() && !settings.loading()}>
        <Show
          when={loginKeeper()}
          fallback={
            <p data-signin-hint>
              {settings.error()
                ? 'Hive could not check whether you can sign in from here. Close this form and open it again to retry.'
                : 'Signing in from here is not set up on this installation.'}{' '}
              You can still add an account that uses a sign-in that already exists.
            </p>
          }
        >
          <Choice
            label={`How do you want to sign in to ${program()!.provider}?`}
            value={how()}
            helper={
              how() === 'here'
                ? `You sign in on ${program()!.provider}'s own page. Hive never sees your sign-in.`
                : 'The account uses a sign-in that was set up elsewhere.'
            }
            groups={[
              {
                options: [
                  { value: 'here', label: 'Sign in here' },
                  { value: 'existing', label: 'Use an existing sign-in' },
                ],
              },
            ]}
            onChange={(v) => setHow(v === 'existing' ? 'existing' : 'here')}
          />
        </Show>
      </Show>
      <Show when={keyKind() && !settings.loading() && defaultKeeper()}>
        <Choice
          label="How does this account get its key?"
          value={keyHow()}
          helper={
            keyHow() === 'enter'
              ? 'You enter the key in the next step. It is encrypted on this device for the service that stores it; Hive never sees it.'
              : 'The key is already stored as a secret on the runtime, under the credential name you choose.'
          }
          groups={[
            {
              options: [
                { value: 'enter', label: 'Enter a key' },
                { value: 'existing', label: 'Use an existing credential' },
              ],
            },
          ]}
          onChange={(v) => setKeyHow(v === 'existing' ? 'existing' : 'enter')}
        />
      </Show>
      <Show when={customKind()}>
        <Text label="Custom kind" required value={form.kind} error={errors().kind} placeholder="mistral-api" onChange={(v) => setField('kind', v)} />
      </Show>
      <Show when={!account}>
        <Text
          label="Name"
          required
          value={name()}
          error={errors().name}
          helper="Cannot be changed later."
          placeholder="claude-work"
          onChange={setTypedName}
        />
      </Show>
      <Show when={!hidesBaseURL()}>
        <Text
          label="Base URL"
          required={!!known()?.baseURLRequired}
          value={form.base_url}
          error={errors().base_url}
          helper={known()?.baseURLRequired ? 'Any http:// or https:// address.' : 'Leave empty for the provider default.'}
          placeholder="http://host:8000/v1"
          onChange={(v) => setField('base_url', v)}
        />
      </Show>
      <Show when={!signsIn() && !here() && !entersKey() && !(keyKind() && settings.loading())}>{credential()}</Show>
      <Show when={!known() || input().runtime || input().harness || input().provider}>
        <Text label="Runtime" required={!known()} value={form.runtime} error={errors().runtime} placeholder="adjutant-native" onChange={(v) => setField('runtime', v)} />
        <Text label="Harness" required={!known()} value={form.harness} error={errors().harness} placeholder="openai-loop" onChange={(v) => setField('harness', v)} />
        <Text label="Provider" required={!known()} value={form.provider} error={errors().provider} placeholder="openai-compatible" onChange={(v) => setField('provider', v)} />
      </Show>
      <Text label="Description" value={form.description} onChange={(v) => setField('description', v)} />
      <Show when={signsIn()}>
        <void-collapsible open={!!(errors().credential_ref || errors().keeper)}>
          <void-collapsible-trigger>Advanced</void-collapsible-trigger>
          <void-collapsible-content>
            <void-stack gap="stack">
              {credential()}
              <Text
                label="Keeper"
                value={form.keeper ?? ''}
                error={errors().keeper}
                helper={`The one Hive identity that may keep this account's sign-in. ${account ? 'Changing it signs the account out.' : "Empty uses this installation's default."}`}
                placeholder={settings.value()?.default_keeper || 'adjutant-keeper'}
                onChange={(v) => setField('keeper', v)}
              />
            </void-stack>
          </void-collapsible-content>
        </void-collapsible>
      </Show>
    </FormDrawer>
  );
}

/** Picks a credential name that Hive knows, or takes any other as free text. */
function CredentialPicker(props: {
  store: ProfilesStore;
  /** Lists shared logins before secrets. */
  sharedLogin: boolean;
  required: boolean;
  /** What an empty name means, if not "None". */
  emptyLabel?: string;
  value: string;
  error?: string;
  onChange: (value: string) => void;
}) {
  const catalog = createLoad(() =>
    props.store
      .client()
      .listCredentials()
      .then((credentials) => ({ credentials, error: '' }))
      .catch((err: unknown) => ({ credentials: [] as Credential[], error: errorText(err) })),
  );
  // Stays set while typing, so a name that matches a known one keeps the input.
  const [typing, setTyping] = createSignal(false);

  const known = () => catalog.value()?.credentials ?? [];
  const pickable = () => catalog.loading() || known().length > 0;
  const custom = () =>
    !pickable() || typing() || (!catalog.loading() && props.value !== '' && !known().some((c) => c.ref === props.value));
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
          helper={catalog.loading() ? 'Loading credentials...' : `Names that Hive knows; the keys stay on the runtime.${optional()}`}
          groups={[
            {
              options: [
                { value: '', label: props.emptyLabel ?? (props.required ? 'Choose a credential' : 'None') },
                // Keeps the saved name selected until the list arrives.
                ...(catalog.loading() && props.value ? [{ value: props.value, label: props.value }] : []),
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
            catalog.value()?.error
              ? `Known credentials are unavailable: ${catalog.value()!.error}`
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
  const catalog = createLoad(() => store.client().listModels(account.name));
  const [id, setID] = createSignal('');
  const [contextWindow, setContextWindow] = createSignal<number | null>(null);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const models = () => (catalog.error() ? [] : (catalog.value()?.models ?? []));

  const add = async () => {
    setSubmitted(true);
    setFailure('');
    if (validateModelID(id().trim())) return;
    setBusy(true);
    try {
      const window = contextWindow();
      catalog.mutate(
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
      <ErrorAlert title="Models could not be loaded" message={catalog.error() ? errorText(catalog.error()) : ''} />
      <ErrorAlert title="Not added" message={failure()} />
      <Show
        when={models().length > 0}
        fallback={<p>{catalog.loading() ? 'Loading models...' : 'No models discovered yet.'}</p>}
      >
        <void-table compact scrollable max-height="20rem" aria-label={`Models on ${account.name}`}>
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
      <void-field label="Context window">
        <void-number-input
          value={contextWindow()}
          min={1}
          step={1000}
          precision={0}
          controls="right"
          ref={on('void-number-input', {
            'void-input': (ev) => setContextWindow(ev.detail.value),
            'void-change': (ev) => setContextWindow(ev.detail.value),
          })}
        />
        <void-field-helper>Tokens. Optional.</void-field-helper>
      </void-field>
    </FormDrawer>
  );
}
