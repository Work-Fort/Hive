import { createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import type { HiveClient } from '../api';
import { ErrorAlert, FormDrawer, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';

/** Creates a team; only its name is needed. */
export function CreateTeamDrawer(props: { client: HiveClient; onSaved: () => void; onClose: () => void }) {
  const [name, setName] = createSignal('');
  const [slug, setSlug] = createSignal('');
  const [display, setDisplay] = createSignal('');
  const [handle, setHandle] = createSignal('');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const n = name().trim();
    if (!n) return;
    const optional = { slug: slug().trim(), display_name: display().trim(), sharkfin_handle: handle().trim().replace(/^@/, '') };
    setBusy(true);
    try {
      await props.client.createTeam({ name: n, ...Object.fromEntries(Object.entries(optional).filter(([, v]) => v)) });
      toast({ color: 'success', description: `${n} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer title="New team" busy={busy()} submitLabel="Create team" onSubmit={() => void save()} onClose={props.onClose}>
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Team name" required value={name()} error={submitted() && !name().trim() ? 'Enter a name.' : ''} onChange={setName} />
      <Text label="Slug" value={slug()} helper="Immutable cross-service identifier (default: derived from the name)" onChange={setSlug} />
      <Text
        label="Display name"
        value={display()}
        placeholder={name().trim()}
        helper="Shown as the team's section label in Sharkfin and Scope. Empty uses the name."
        onChange={setDisplay}
      />
      <Text label="Sharkfin handle" value={handle()} placeholder="team-handle" helper="Sharkfin mention handle, without the @" onChange={setHandle} />
    </FormDrawer>
  );
}
