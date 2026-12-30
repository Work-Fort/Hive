import { Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { HiveClient, Team, TeamUpdate } from '../api';
import { useBusy } from '../busy';
import { ErrorAlert, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';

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

/** Edits a team's name, display name and Sharkfin handle. The slug stays. */
export function TeamDetailsDialog(props: { client: HiveClient; team: Team; onSaved: () => void; onClose: () => void }) {
  useBusy();
  const [name, setName] = createSignal(props.team.Name);
  const [display, setDisplay] = createSignal(props.team.DisplayName ?? '');
  const [handle, setHandle] = createSignal(props.team.SharkfinHandle ?? '');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const changes = () => teamChanges(props.team, { name: name(), display: display(), handle: handle() });
  const nameProblem = () => (name().trim() ? '' : 'Enter a name.');
  const changed = () => Object.keys(changes()).length > 0;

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
      aria-label={`Edit ${props.team.Name}`}
      ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}
    >
      <void-dialog-title>Edit {props.team.Name}</void-dialog-title>
      <void-dialog-description>Rename the team or change how Sharkfin and Scope show it.</void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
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
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Cancel
        </void-button>
        <void-button
          variant="filled"
          disabled={busy() || !!nameProblem() || !changed()}
          ref={on('void-button', { 'void-click': () => void save() })}
        >
          Save
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
