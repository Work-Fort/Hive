export interface HealthCheckResult {
  name: string;
  severity: string;
  message?: string;
}

export interface HealthReport {
  status: string;
  checks: HealthCheckResult[];
}

export interface Team {
  ID: string;
  Name: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface Role {
  ID: string;
  Name: string;
  ParentID: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface Document {
  ID: string;
  Kind: string;
  Title: string;
  Content: string;
  RoleID: string;
  AgentID: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface Agent {
  ID: string;
  Name: string;
  TeamID: string;
  Model?: string;
  Runtime?: string;
  LeadID?: string;
  AssignedRole?: string;
  CurrentProject?: string;
  CurrentWorkflowID?: string;
  LeaseExpiresAt?: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface Task {
  ID: string;
  TeamID: string;
  AgentID: string;
  Title: string;
  Description: string;
  Status: string;
  FlowTaskRef?: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export class APIError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

export class HiveClient {
  private readonly base: string;

  constructor(apiBase: string) {
    this.base = apiBase.replace(/\/+$/, '');
  }

  private async get<T>(path: string): Promise<T> {
    const resp = await fetch(`${this.base}${path}`, {
      credentials: 'include',
      headers: { Accept: 'application/json' },
    });
    if (!resp.ok) {
      let detail = `HTTP ${resp.status}`;
      try {
        const body = (await resp.json()) as { detail?: string; error?: string; title?: string };
        detail = body.detail ?? body.error ?? body.title ?? detail;
      } catch {
        // leave default HTTP status message
      }
      throw new APIError(resp.status, detail);
    }
    return (await resp.json()) as T;
  }

  health(): Promise<HealthReport> {
    return this.get<HealthReport>('/v1/health');
  }

  listTeams(): Promise<Team[]> {
    return this.get<Team[]>('/v1/teams');
  }

  listRoles(): Promise<Role[]> {
    return this.get<Role[]>('/v1/roles');
  }

  listRoleDocuments(roleID: string): Promise<Document[]> {
    return this.get<Document[]>(`/v1/roles/${encodeURIComponent(roleID)}/documents`);
  }

  listAgents(): Promise<Agent[]> {
    return this.get<Agent[]>('/v1/agents');
  }

  listAgentMemory(agentID: string): Promise<Document[]> {
    return this.get<Document[]>(`/v1/agents/${encodeURIComponent(agentID)}/memory`);
  }

  listTeamTasks(teamID: string): Promise<Task[]> {
    return this.get<Task[]>(`/v1/teams/${encodeURIComponent(teamID)}/tasks`);
  }
}
