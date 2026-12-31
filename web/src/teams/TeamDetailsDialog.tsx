import { Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { HiveClient, Team, TeamUpdate } from '../api';
import { useBusy } from '../busy';
import { ErrorAlert, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { TeamMembers } from './TeamMembers';

/** The name a team is shown by: its display name, or its name without one. */
export const teamLabel = (t: Pick<Team, 'Name' | 'DisplayName'>) => t.DisplayName?.trim() || t.Name;

/**
 * The fields of the form that differ from the team, trimmed. A handle is sent
 * without a leading @; an empty one clears it.
 */
export function teamChanges(t: Team, form: { name: string; display: string; handle: string }): TeamUpdate {
  const out: TeamUpdate = {};
  const name = form.name.trim();
  const display = form.display.trim();
  const handle = form.handle.trim().replace(/^@/, '');
  if (name !== t.Name) out.name = name;
  if (display !== (t.DisplayName ?? '')) out.display_name = display;
  if (handle !== (t.SharkfinHandle ?? '')) out.sharkfin_handle = handle;
  return out;
}

/**
 * Edits a team's name, display name, Sharkfin handle and members. The slug
 * stays. Those who may not manage the team only see its members.
 */
export function TeamDetailsDialog(props: { client: HiveClient; team: Team; mayManage: boolean; onSaved: () => void; onClose: () => void }) {
  useBusy();
  const [name, setName] = createSignal(props.team.Name);
  const [display, setDisplay] = createSignal(props.team.DisplayName ?? '');
  const [handle, setHandle] = createSignal(props.team.SharkfinHandle ?? '');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const changes = () => teamChanges(props.team, { name: name(), display: display(), handle: handle() });
  const nameProblem = () => (name().trim() ? '' : 'Enter a name.');
  const changed = () => Object.keys(changes()).length > 0;

  const title = () => (props.mayManage ? `Edit ${props.team.Name}` : props.team.Name);

  const save = async () => {
    if (nameProblem() || !changed()) return;
    setBusy(true);
    setError('');
    try {
      const saved = await props.client.updateTeam(props.team.ID, changes());
      toast({ color: 'success', description: `${saved?.Name || name().trim()} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <void-dialog
      open
      size="md"
      aria-label={title()}
      ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}
    >
      <void-dialog-title>{title()}</void-dialog-title>
      <Show when={props.mayManage}>
        <void-dialog-description>Rename the team or change how Sharkfin and Scope show it.</void-dialog-description>
      </Show>
      <void-dialog-body>
        <void-stack gap="inside">
          <Show when={props.mayManage}>
            <ErrorAlert title="Nothing was changed" message={error()} />
            <Text label="Name" value={name()} required error={nameProblem()} onChange={setName} />
            <Text
              label="Display name"
              value={display()}
              placeholder={name().trim()}
              helper="Shown as the team's section label in Sharkfin and Scope. Empty uses the name."
              onChange={setDisplay}
            />
            <Text
              label="Sharkfin handle"
              value={handle()}
              placeholder="team-handle"
              helper="Mention handle, without the @. Optional; empty removes it."
              onChange={setHandle}
            />
            <Show when={props.team.Slug}>
              <void-field label="Slug">
                <span data-void-type="code" data-team-slug="">
                  {props.team.Slug}
                </span>
                <void-field-helper>The slug never changes, so references to the team in other services keep working.</void-field-helper>
              </void-field>
            </Show>
          </Show>
          <TeamMembers client={props.client} team={props.team} mayManage={props.mayManage} />
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          {/* Member changes are already saved: there is only something to cancel in the fields. */}
          {changed() ? 'Cancel' : 'Close'}
        </void-button>
        <Show when={props.mayManage}>
          <void-button
            variant="filled"
            disabled={busy() || !!nameProblem() || !changed()}
            ref={on('void-button', { 'void-click': () => void save() })}
          >
            Save
          </void-button>
        </Show>
      </void-dialog-actions>
    </void-dialog>
  );
}
