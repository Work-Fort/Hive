import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { DirectoryPrincipal, HiveClient, Team, TeamMember } from '../api';
import { Picker, principalOption } from '../picker';
import { Choice, ConfirmDialog, ErrorAlert, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createReload } from '../reactive';

/** The most members shown at once; the search finds the others. */
const MAX_ROWS = 50;

const memberKey = (m: Pick<TeamMember, 'kind' | 'principal'>) => `${m.kind}:${m.principal}`;

/** The members of a team; those who may manage it add and remove them. Each change is saved at once. */
export function TeamMembers(props: { client: HiveClient; team: Team; mayManage: boolean }) {
  const members = createReload(
    () => [props.client, props.team.ID],
    async () => (await props.client.listTeamMembers(props.team.ID)) ?? [],
    [] as TeamMember[],
  );
  const directory = createReload(
    () => props.client,
    async () => {
      // Only suggestions: an ID can always be typed.
      const none = () => [] as DirectoryPrincipal[];
      const [agent, user] = await Promise.all([
        props.client.listDirectoryAgents().catch(none),
        props.client.listDirectoryUsers().catch(none),
      ]);
      return { agent, user };
    },
    { agent: [], user: [] } as Record<TeamMember['kind'], DirectoryPrincipal[]>,
  );
  const [query, setQuery] = createSignal('');
  const [kind, setKind] = createSignal<TeamMember['kind']>('agent');
  const [principal, setPrincipal] = createSignal('');
  const [username, setUsername] = createSignal('');
  const [holder, setHolder] = createSignal(false);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [removing, setRemoving] = createSignal<TeamMember>();

  const names = createMemo(
    () =>
      new Map(
        [...directory.value().agent, ...directory.value().user]
          .filter((p) => p.display_name)
          .map((p) => [memberKey(p), p.display_name]),
      ),
  );
  const nameOf = (m: TeamMember) => names().get(memberKey(m)) || m.username || m.principal;
  const found = createMemo(() => {
    const q = query().trim().toLowerCase();
    return members.value().filter((m) => !q || [nameOf(m), m.username, m.principal].some((t) => t.toLowerCase().includes(q)));
  });
  const missing = (value: string) => (submitted() && !value.trim() ? 'Required.' : '');

  const choosePrincipal = (id: string) => {
    setPrincipal(id);
    if (kind() !== 'user') return;
    const known = directory.value().user.find((p) => p.principal === id)?.username;
    if (known) setUsername(known);
  };

  const add = async () => {
    setSubmitted(true);
    setError('');
    const id = principal().trim();
    const user = kind() === 'user';
    if (!id || (user && !username().trim())) return;
    setBusy(true);
    try {
      await props.client.putTeamMember(props.team.ID, {
        kind: kind(),
        principal: id,
        ...(user ? { username: username().trim() } : {}),
        can_hold_handle: holder(),
      });
      toast({ color: 'success', description: `${id} added.` });
      setPrincipal('');
      setUsername('');
      setHolder(false);
      setSubmitted(false);
      void members.reload();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (m: TeamMember) => {
    await props.client.removeTeamMember(props.team.ID, m.kind, m.principal);
    toast({ color: 'success', description: `${nameOf(m)} removed.` });
    void members.reload();
  };

  return (
    <void-stack gap="inside" role="group" aria-label="Members">
      <h3>Members</h3>
      <ErrorAlert title="Members could not be loaded" message={members.error() ? errorText(members.error()) : ''} />
      <Show when={members.value().length > 10}>
        <void-input
          type="search"
          aria-label="Search members"
          placeholder="Search members"
          autocomplete="off"
          value={query()}
          ref={on('void-input', { 'void-input': (ev) => setQuery(ev.detail.value) })}
        />
      </Show>
      <Show
        when={found().length > 0}
        fallback={
          <Show when={!members.error()}>
            <p data-void-type="caption">{members.loading() ? 'Loading members...' : 'No members found.'}</p>
          </Show>
        }
      >
        <void-rows>
          <For each={found().slice(0, MAX_ROWS)}>
            {(m) => (
              <void-row data-member={memberKey(m)}>
                <void-row-text>
                  <span>{nameOf(m)}</span>
                  <span data-void-type="caption">
                    {m.kind === 'user' ? 'User' : 'Agent'} · {m.principal}
                    {m.can_hold_handle ? ' · Sharkfin handle' : ''}
                    {m.explicit ? '' : ' · Primary team'}
                  </span>
                </void-row-text>
                {/* An agent stays a member of its primary team. */}
                <Show when={props.mayManage && m.explicit}>
                  <void-button
                    size="sm"
                    variant="outline"
                    aria-label={`Remove member ${nameOf(m)}`}
                    ref={on('void-button', { 'void-click': () => setRemoving(m) })}
                  >
                    Remove member
                  </void-button>
                </Show>
              </void-row>
            )}
          </For>
        </void-rows>
        <Show when={found().length > MAX_ROWS}>
          <p data-void-type="caption">
            {MAX_ROWS} of {found().length} shown
          </p>
        </Show>
      </Show>
      <Show when={props.mayManage}>
        <ErrorAlert title="Nothing was changed" message={error()} />
        <Choice
          label="Kind"
          value={kind()}
          groups={[{ options: [{ value: 'agent', label: 'Agent' }, { value: 'user', label: 'User' }] }]}
          onChange={(v) => {
            setKind(v as TeamMember['kind']);
            setPrincipal('');
            setUsername('');
          }}
        />
        <Picker
          label={kind() === 'user' ? 'User' : 'Agent'}
          required
          value={principal()}
          options={directory.value()[kind()].map(principalOption)}
          error={missing(principal())}
          helper={kind() === 'user' ? "The user's OIDC sub" : 'Agent ID'}
          onChange={choosePrincipal}
        />
        <Show when={kind() === 'user'}>
          <Text label="Username" required value={username()} error={missing(username())} helper="Exact Sharkfin username" onChange={setUsername} />
        </Show>
        <void-checkbox checked={holder()} ref={on('void-checkbox', { 'void-change': (ev) => setHolder(ev.detail.checked) })}>
          Allow the member to hold the team's Sharkfin handle
        </void-checkbox>
        <void-actions>
          <void-button size="sm" variant="outline" disabled={busy()} ref={on('void-button', { 'void-click': () => void add() })}>
            Add member
          </void-button>
        </void-actions>
      </Show>
      <Show when={removing()} keyed>
        {(m) => (
          <ConfirmDialog
            title="Remove member"
            description={`${nameOf(m)} (${m.principal})`}
            action="Remove member"
            onConfirm={() => remove(m)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-stack>
  );
}
