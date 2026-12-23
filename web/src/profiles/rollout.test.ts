import { describe, expect, it } from 'vitest';
import type { Rollout } from '../api';
import { isActive, isRollout, pendingFor, rolloutRequest, rolloutSummary, statusLabel } from './rollout';

describe('rollout helpers', () => {
  const form = { agents: ['a1', 'a2'], account: 'new', model: '', preset: '', exclude: [] };

  it('builds a preview request with only what was chosen', () => {
    expect(rolloutRequest(form, { dryRun: true })).toEqual({ agents: ['a1', 'a2'], account: 'new', dry_run: true });
    expect(
      rolloutRequest({ ...form, model: ' big ', preset: 'p', exclude: ['a2', 'a2'] }, { dryRun: true, confirmAllAgents: true }),
    ).toEqual({ agents: ['a1', 'a2'], account: 'new', model: 'big', preset: 'p', exclude: ['a2'], dry_run: true });
  });

  it('confirms all agents only when starting and asked to', () => {
    expect(rolloutRequest(form, { dryRun: false })).toEqual({ agents: ['a1', 'a2'], account: 'new' });
    expect(rolloutRequest(form, { dryRun: false, confirmAllAgents: true })).toEqual({
      agents: ['a1', 'a2'],
      account: 'new',
      confirm_all_agents: true,
    });
  });

  it('labels states and statuses', () => {
    expect(['running', 'paused', 'cancelling'].every((s) => isActive(s as Rollout['state']))).toBe(true);
    expect(['done', 'cancelled', 'failed'].some((s) => isActive(s as Rollout['state']))).toBe(false);
    expect(statusLabel('draining')).toBe('Finishing its turn');
    expect(statusLabel('updated')).toBe('Profile updated (applies at next start)');
    expect(statusLabel('new-one')).toBe('new-one');
    expect(isRollout([])).toBe(false);
    expect(isRollout({ id: 'r1' })).toBe(true);
  });

  it('summarizes how a rollout ended', () => {
    const agent = (status: string) => ({ status }) as NonNullable<Rollout['agents']>[number];
    const r = {
      switched: 2,
      total: 4,
      agents: [agent('switched'), agent('updated'), agent('failed'), agent('cancelled'), agent('skipped')],
    } as Rollout;
    expect(rolloutSummary(r)).toBe('2 of 4 agents switched, 1 failed, 1 skipped, 1 left unchanged');
  });

  it('counts agents pending their next turn', () => {
    const r = {
      switched: 1,
      total: 2,
      agents: [{ status: 'switched' }, { status: 'pending' }],
    } as unknown as Rollout;
    expect(rolloutSummary(r)).toBe('1 of 2 agents switched, 1 pending their next turn');
  });

  it('says how long an agent has been pending', () => {
    const since = '2026-12-23T10:00:00Z';
    const at = (mins: number) => Date.parse(since) + mins * 60000;
    expect(pendingFor(undefined)).toBe('');
    expect(pendingFor('nope')).toBe('');
    expect(pendingFor(since, at(0))).toBe('less than a minute');
    expect(pendingFor(since, at(5))).toBe('5m');
    expect(pendingFor(since, at(130))).toBe('2h 10m');
    expect(pendingFor(since, at(60))).toBe('1h');
    expect(pendingFor(since, at(1440 + 180))).toBe('1d 3h');
  });
});
