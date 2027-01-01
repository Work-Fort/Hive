import { Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import type { Project, Team, ToolSet } from '../api';
import { Picker } from '../picker';
import { createReload } from '../reactive';
import { Choice, ErrorAlert, FormDrawer, Text } from './shared';
import { ProfilesStore, errorText } from './store';

const NONE = { value: '', label: '—' };

/** Creates an agent in one of the teams given: those the user may add agents to. */
export function CreateAgentDrawer(props: { store: ProfilesStore; teams: Team[]; onSaved: () => void; onClose: () => void }) {
  const { store } = props;
  const [id, setID] = createSignal('');
  const [name, setName] = createSignal('');
  const [team, setTeam] = createSignal(props.teams.length === 1 ? props.teams[0].ID : '');
  const [model, setModel] = createSignal('');
  const [runtime, setRuntime] = createSignal('');
  const [lead, setLead] = createSignal('');
  const [project, setProject] = createSignal('');
  const [vm, setVM] = createSignal('');
  const [toolSet, setToolSet] = createSignal('');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  // Only choices: without them the agent is created without a project or tool set.
  const projects = createReload(
    () => store.client(),
    async () => (await store.client().listProjects().catch(() => undefined)) ?? [],
    [] as Project[],
  );
  const toolSets = createReload(
    () => [store.client(), store.state.catalogAdmin],
    async () => (store.state.catalogAdmin ? store.client().listToolSets().catch(() => []) : []),
    [] as ToolSet[],
  );
  const required = (value: string) => (submitted() && !value.trim() ? 'Required.' : '');

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const needed = { id: id().trim(), name: name().trim(), team_id: team() };
    if (Object.values(needed).some((v) => !v)) return;
    const optional = {
      model: model().trim(), runtime: runtime().trim(), lead_id: lead().trim(), project: project(), nexus_vm_id: vm().trim(), tool_set: toolSet(),
    };
    setBusy(true);
    try {
      await store.client().createAgent({ ...needed, ...Object.fromEntries(Object.entries(optional).filter(([, v]) => v)) });
      toast({ color: 'success', description: `${needed.name} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer title="New agent" busy={busy()} submitLabel="Create agent" onSubmit={() => void save()} onClose={props.onClose}>
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Agent ID" required value={id()} error={required(id())} onChange={setID} />
      <Text label="Name" required value={name()} error={required(name())} onChange={setName} />
      <Choice
        label="Team"
        required
        value={team()}
        error={required(team())}
        groups={[{ options: [NONE, ...props.teams.map((t) => ({ value: t.ID, label: t.Name }))] }]}
        onChange={(v) => {
          setTeam(v);
          setProject('');
        }}
      />
      <Choice
        label="Project"
        value={project()}
        groups={[{ options: [NONE, ...projects.value().filter((p) => p.TeamID === team()).map((p) => ({ value: p.Name, label: p.Name }))] }]}
        onChange={setProject}
      />
      <Picker
        label="Lead"
        value={lead()}
        options={store.state.agents.map((r) => ({ value: r.agent.ID, label: r.agent.Name }))}
        onChange={setLead}
      />
      <Text label="Model" value={model()} onChange={setModel} />
      <Text label="Runtime" value={runtime()} onChange={setRuntime} />
      {/* Both decide what Hive runs in a VM, which takes agent:manage on all teams. */}
      <Show when={store.state.catalogAdmin}>
        <Text label="Compute VM" value={vm()} onChange={setVM} />
        <Choice
          label="Tool set"
          value={toolSet()}
          groups={[{ options: [NONE, ...toolSets.value().map((t) => ({ value: t.name, label: t.name }))] }]}
          onChange={setToolSet}
        />
      </Show>
    </FormDrawer>
  );
}
