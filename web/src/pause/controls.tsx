import { Show, createMemo } from 'solid-js';
import type { Agent, Team } from '../api';
import { on } from '../events';
import { FleetIcon } from '../icons';
import { ConfirmDialog } from '../profiles/shared';
import { isStop, summarize, type StopRequest } from './model';
import type { PauseStore } from './store';

/** What is paused or stopped, in one bar, with the button that resumes it. */
export function PauseBar(props: { pauses: PauseStore; teams: Team[]; agents: Agent[] }) {
  const summary = createMemo(() => {
    const teams = new Map(props.teams.map((t) => [t.ID, t.Name]));
    const agents = new Map(props.agents.map((a) => [a.ID, a.Name]));
    return summarize(
      props.pauses.snapshot(),
      { team: (id) => teams.get(id) ?? id, agent: (id) => agents.get(id) ?? id },
      props.pauses.mayResumeAll(),
    );
  });
  return (
    <Show when={summary()}>
      {(s) => (
        <void-alert color={s().stop ? 'error' : 'default'} hide-icon data-fleet-pause={s().stop ? 'stop' : 'pause'}>
          <void-alert-title>
            <FleetIcon name={s().stop ? 'stop' : 'pause'} size={24} />
            {s().title}
          </void-alert-title>
          <void-alert-description>{s().text}</void-alert-description>
          <Show when={props.pauses.mayResumeAll()}>
            <void-alert-actions>
              <void-button variant="filled" size="lg" disabled={props.pauses.busy()} ref={on('void-button', { 'void-click': () => void props.pauses.resumeAll() })}>
                <FleetIcon name="resume" />
                {s().resume}
              </void-button>
            </void-alert-actions>
          </Show>
        </void-alert>
      )}
    </Show>
  );
}

/** Pauses or stops the whole Fort, whatever is filtered or selected. */
export function FortActions(props: { pauses: PauseStore; onStop: () => void }) {
  const fort = () => props.pauses.snapshot().fort;
  return (
    <Show when={props.pauses.mayAll() && !isStop(fort())}>
      <void-actions data-fleet-actions="">
        <Show when={!fort().paused}>
          <void-button variant="outline" size="lg" disabled={props.pauses.busy()} ref={on('void-button', { 'void-click': () => void props.pauses.pause({ all: true }) })}>
            <FleetIcon name="pause" />
            Pause all
          </void-button>
        </Show>
        <void-button variant="filled" color="error" size="lg" ref={on('void-button', { 'void-click': () => props.onStop() })}>
          <FleetIcon name="stop" />
          Emergency stop
        </void-button>
      </void-actions>
    </Show>
  );
}

/** Asks before an emergency stop, since it throws away running work. */
export function StopDialog(props: { pauses: PauseStore; request: StopRequest; onStopped?: () => void; onClose: () => void }) {
  const one = () => !!props.request.one;
  return (
    <ConfirmDialog
      title={`Stop ${props.request.name}?`}
      description={`${props.request.who} ${one() ? 'stops' : 'stop'} right away, even in the middle of a task. ${one() ? 'It stays' : 'They stay'} stopped until you press Resume.`}
      action={`Stop ${props.request.name}`}
      onConfirm={async () => {
        await props.pauses.stop(props.request.targets);
        props.onStopped?.();
      }}
      onClose={() => props.onClose()}
    >
      <div data-stop-warning="">
        <FleetIcon name="warning" size={20} />
        <p>
          This wastes resources. Unfinished work is cancelled, and the tokens already spent on it are lost. To avoid that, use{' '}
          {props.request.targets.all ? 'Pause all' : 'Pause instead'}: agents finish their current turn first.
        </p>
      </div>
    </ConfirmDialog>
  );
}
