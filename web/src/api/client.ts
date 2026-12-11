import type {
  AgentAPIType,
  AgentRole,
  AuthState,
  CandidateOperation,
  ChatMode,
  ChatTurn,
  DraftProposal,
  FetchedFXRate,
  LLMStatus,
  LLMTestResult,
  OverviewResponse,
  PivotRequest,
  PivotResult,
  PlanCalculation,
  PlanScenario,
  RoleMessage,
  TeamStreamEvent,
  YearDetailResponse,
} from '../types';

const CSRF_HEADER = { 'X-LazyFin-Requested-With': 'fetch' };

export interface ApiTransport {
  fetch: (path: string, init?: RequestInit) => Promise<Response>;
}

let activeTransport: ApiTransport = {
  fetch: (path, init) => fetch(path, init),
};

let unauthorizedHandler: (() => void) | null = null;

/** Allow future desktop/MyGo WebView wrappers to plug in a native transport without modifying UI components. */
export function setApiTransport(transport: ApiTransport): void {
  activeTransport = transport;
}

/** Register a global 401 callback so expired sessions always transition cleanly back to the login screen. */
export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

function handleAuthStatus(path: string, status: number): void {
  if (status === 401 && !path.startsWith('/api/auth/')) {
    unauthorizedHandler?.();
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const method = (init?.method || 'GET').toUpperCase();
  const isWrite = method !== 'GET' && method !== 'HEAD';
  const headers: Record<string, string> = {
    ...(isWrite ? CSRF_HEADER : {}),
    ...(init?.body && !(init.body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
    ...((init?.headers as Record<string, string>) || {}),
  };

  const res = await activeTransport.fetch(path, {
    ...init,
    headers,
    credentials: 'same-origin',
  });

  if (!res.ok) {
    handleAuthStatus(path, res.status);
    let msg = `请求失败 (${res.status})`;
    try {
      const data = await res.json();
      if (data?.error) msg = data.error;
    } catch {
      // ignore parse failure
    }
    throw new Error(msg);
  }

  return res.json() as Promise<T>;
}

async function downloadBlob(path: string, filenameFallback: string, init?: RequestInit): Promise<void> {
  const method = (init?.method || 'GET').toUpperCase();
  const isWrite = method !== 'GET' && method !== 'HEAD';
  const headers: Record<string, string> = {
    ...(isWrite ? CSRF_HEADER : {}),
    ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
    ...((init?.headers as Record<string, string>) || {}),
  };

  const res = await activeTransport.fetch(path, { ...init, headers, credentials: 'same-origin' });
  if (!res.ok) {
    handleAuthStatus(path, res.status);
    let msg = `导出失败 (${res.status})`;
    try {
      const data = await res.json();
      if (data?.error) msg = data.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }

  const blob = await res.blob();
  const disp = res.headers.get('Content-Disposition') || '';
  const match = disp.match(/filename="?([^"]+)"?/);
  const filename = match?.[1] || filenameFallback;

  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export const api = {
  getAuthMe: () => request<AuthState>('/api/auth/me'),

  setupAuth: (username: string, password: string) =>
    request<AuthState>('/api/auth/setup', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),

  login: (username: string, password: string) =>
    request<AuthState>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),

  logout: () => request<{ logged_out: boolean }>('/api/auth/logout', { method: 'POST' }),

  changePassword: (current_password: string, new_password: string) =>
    request<{ updated: boolean }>('/api/auth/password', {
      method: 'PUT',
      body: JSON.stringify({ current_password, new_password }),
    }),

  getLLMSettings: () => request<LLMStatus>('/api/settings/llm'),

  saveLLMSettings: (payload: {
    pro?: {
      api_type: AgentAPIType;
      endpoint: string;
      api_key?: string;
      clear_api_key?: boolean;
      model: string;
      system_prompt?: string;
    };
    con?: {
      api_type: AgentAPIType;
      endpoint: string;
      api_key?: string;
      clear_api_key?: boolean;
      model: string;
      system_prompt?: string;
    };
    decision?: {
      api_type: AgentAPIType;
      endpoint: string;
      api_key?: string;
      clear_api_key?: boolean;
      model: string;
      system_prompt?: string;
    };
    timeout_seconds: number;
  }) =>
    request<LLMStatus>('/api/settings/llm', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  testLLMConnection: (role: AgentRole = 'decision') =>
    request<LLMTestResult>('/api/settings/llm/test', {
      method: 'POST',
      body: JSON.stringify({ role }),
    }),

  getOverview: () => request<OverviewResponse>('/api/overview'),

  ackCloudConsent: () =>
    request<{ acknowledged: boolean }>('/api/settings/cloud-consent', { method: 'POST' }),

  createYear: (year: number, report_currency = 'CNY') =>
    request<YearDetailResponse>('/api/years', {
      method: 'POST',
      body: JSON.stringify({ year, report_currency }),
    }),

  getYear: (year: number, versionId?: string) => {
    const q = versionId ? `?version_id=${encodeURIComponent(versionId)}` : '';
    return request<YearDetailResponse>(`/api/years/${year}${q}`);
  },

  archiveYear: (year: number) =>
    request<YearDetailResponse>(`/api/years/${year}/archive`, { method: 'POST' }),

  unarchiveYear: (year: number) =>
    request<YearDetailResponse>(`/api/years/${year}/unarchive`, { method: 'POST' }),

  deleteYear: (year: number) =>
    request<{ deleted: boolean; year: number }>(`/api/years/${year}`, { method: 'DELETE' }),

  updateYearCurrency: (year: number, report_currency: string) =>
    request<YearDetailResponse>(`/api/years/${year}/currency`, {
      method: 'PUT',
      body: JSON.stringify({ report_currency }),
    }),

  discardDraft: (year: number) =>
    request<YearDetailResponse>(`/api/years/${year}/discard-draft`, { method: 'POST' }),

  updateNotes: (year: number, notes: string) =>
    request<YearDetailResponse>(`/api/years/${year}/notes`, {
      method: 'PUT',
      body: JSON.stringify({ notes }),
    }),

  updateSavings: (
    year: number,
    payload: { clear?: boolean; amount?: string; currency?: string; is_estimated?: boolean; source_quote?: string }
  ) =>
    request<YearDetailResponse>(`/api/years/${year}/savings`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  upsertBalance: (
    year: number,
    payload: {
      id?: string;
      account_id?: string;
      parent_item_id?: string | null;
      display_name: string;
      platform: string;
      item_type: 'asset' | 'liability';
      category: string;
      market: string;
      amount: string;
      currency: string;
      valuation_date: string;
      is_estimated: boolean;
      include_in_total?: boolean;
      source_type?: string;
      source_quote?: string;
      note?: string;
      confirmed?: boolean;
    }
  ) =>
    request<YearDetailResponse>(`/api/years/${year}/balances`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  updateBalanceNote: (year: number, id: string, note: string) =>
    request<YearDetailResponse>(`/api/years/${year}/balances/${encodeURIComponent(id)}/note`, {
      method: 'PUT',
      body: JSON.stringify({ note }),
    }),

  deleteBalance: (year: number, id: string) =>
    request<YearDetailResponse>(`/api/years/${year}/balances/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  confirmCarryOver: (year: number, itemIds?: string[]) =>
    request<YearDetailResponse>(`/api/years/${year}/balances/confirm-carry-over`, {
      method: 'POST',
      body: JSON.stringify({ item_ids: itemIds || [] }),
    }),

  upsertCashflow: (
    year: number,
    payload: {
      id?: string;
      direction: 'income' | 'expense' | 'allocation';
      category: string;
      name: string;
      parent_item_id?: string | null;
      monthly_amount?: string;
      months_covered?: number;
      amount?: string;
      currency: string;
      is_estimated: boolean;
      include_in_total?: boolean;
      source_quote?: string;
    }
  ) =>
    request<YearDetailResponse>(`/api/years/${year}/cashflows`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  copyPriorCashflows: (year: number) =>
    request<{ detail: YearDetailResponse; copied: number }>(`/api/years/${year}/cashflows/copy-prior`, {
      method: 'POST',
    }),

  deleteCashflow: (year: number, id: string) =>
    request<YearDetailResponse>(`/api/years/${year}/cashflows/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  upsertFX: (
    year: number,
    payload: { from_currency: string; to_currency?: string; rate: string; rate_date?: string; source?: string }
  ) =>
    request<YearDetailResponse>(`/api/years/${year}/fx`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  syncLiveFX: (year: number, currencies?: string[], opts?: { date?: string; mode?: 'auto' | 'latest' }) =>
    request<{ detail: YearDetailResponse; updated: FetchedFXRate[]; missing?: string[]; historical?: boolean }>(
      `/api/years/${year}/fx/sync`,
      {
        method: 'POST',
        body: JSON.stringify({
          currencies: currencies || [],
          ...(opts?.date ? { date: opts.date } : {}),
          ...(opts?.mode ? { mode: opts.mode } : {}),
        }),
      }
    ),

  deleteFX: (year: number, currency: string) =>
    request<YearDetailResponse>(`/api/years/${year}/fx/${encodeURIComponent(currency)}`, {
      method: 'DELETE',
    }),

  listChat: (year: number) =>
    request<{ turns: ChatTurn[]; llm: LLMStatus }>(`/api/years/${year}/chat`),

  extractChat: (year: number, message: string, mode: ChatMode = 'team') =>
    request<{ turn: ChatTurn; proposal: DraftProposal }>(`/api/years/${year}/chat/extract`, {
      method: 'POST',
      body: JSON.stringify({ message, mode }),
    }),

  streamChat: async (
    year: number,
    message: string,
    callbacks: {
      onRoleStart?: (ev: TeamStreamEvent) => void;
      onRoleMessage?: (msg: RoleMessage) => void;
    },
    opts?: {
      mode?: ChatMode;
      signal?: AbortSignal;
    }
  ): Promise<{ turn: ChatTurn; proposal: DraftProposal }> => {
    const path = `/api/years/${year}/chat/stream`;
    const res = await activeTransport.fetch(path, {
      method: 'POST',
      headers: {
        ...CSRF_HEADER,
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
      },
      credentials: 'same-origin',
      signal: opts?.signal,
      body: JSON.stringify({ message, mode: opts?.mode || 'team' }),
    });

    if (!res.ok) {
      handleAuthStatus(path, res.status);
      let msg = `请求失败 (${res.status})`;
      try {
        const data = await res.json();
        if (data?.error) msg = data.error;
      } catch {
        // ignore
      }
      throw new Error(msg);
    }

    if (!res.body) {
      throw new Error('浏览器不支持流式响应读取');
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder('utf-8');
    let buffer = '';
    let finalResult: { turn: ChatTurn; proposal: DraftProposal } | null = null;

    const processBlock = (block: string) => {
      const lines = block.split(/\r?\n/);
      let eventName = 'message';
      const dataLines: string[] = [];
      for (const line of lines) {
        if (line.startsWith('event:')) {
          eventName = line.slice(6).trim();
        } else if (line.startsWith('data:')) {
          dataLines.push(line.slice(5).trim());
        }
      }
      if (dataLines.length === 0) return;
      const rawData = dataLines.join('\n');
      let parsed: any;
      try {
        parsed = JSON.parse(rawData);
      } catch {
        return;
      }

      if (eventName === 'role_start') {
        callbacks.onRoleStart?.(parsed as TeamStreamEvent);
      } else if (eventName === 'role_message' && parsed?.message) {
        callbacks.onRoleMessage?.(parsed.message as RoleMessage);
      } else if (eventName === 'done') {
        finalResult = parsed as { turn: ChatTurn; proposal: DraftProposal };
      } else if (eventName === 'error') {
        throw new Error(parsed?.error || 'Agent 团队讨论失败');
      }
    };

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let sepIdx = buffer.indexOf('\n\n');
      while (sepIdx !== -1) {
        const block = buffer.slice(0, sepIdx).trim();
        buffer = buffer.slice(sepIdx + 2);
        if (block) processBlock(block);
        sepIdx = buffer.indexOf('\n\n');
      }
    }
    if (buffer.trim()) {
      processBlock(buffer.trim());
    }

    if (!finalResult) {
      throw new Error('未收到决策角色的最终总结，请重试');
    }
    return finalResult;
  },

  dismissChatTurn: (year: number, turnId: string) =>
    request<{ dismissed: boolean }>(`/api/years/${year}/chat/${encodeURIComponent(turnId)}/dismiss`, {
      method: 'POST',
    }),

  confirmProposal: (
    year: number,
    payload: {
      version_id: string;
      expected_revision: number;
      idempotency_key: string;
      turn_id?: string;
      operations: CandidateOperation[];
    }
  ) =>
    request<{ applied_count: number; duplicate: boolean; detail: YearDetailResponse }>(
      `/api/years/${year}/confirm`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      }
    ),

  queryPivot: (req: PivotRequest) =>
    request<PivotResult>('/api/pivot', {
      method: 'POST',
      body: JSON.stringify(req),
    }),

  getPlan: (year: number) => request<PlanCalculation>(`/api/years/${year}/plan`),

  updatePlan: (
    year: number,
    payload: {
      opening_cash_minor?: number;
      opening_cash_overridden?: boolean;
      expected_income_minor?: number;
      clear_expected_income?: boolean;
      living_and_insurance_minor?: number;
      clear_living_expense?: boolean;
      regular_debt_service_minor?: number;
      one_off_expense_minor?: number;
      income_stress_drop_minor?: number;
      selected_scenario_id?: string;
      clear_selected_scenario?: boolean;
      decision_reason?: string;
      mark_saved?: boolean;
      sync_opening_cash_from_base?: boolean;
      scenarios?: PlanScenario[];
    }
  ) =>
    request<PlanCalculation>(`/api/years/${year}/plan`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  exportLedgerCSV: (years?: number[]) => {
    const q = years && years.length > 0 ? `?years=${years.join(',')}` : '';
    return downloadBlob(`/api/export/ledger.csv${q}`, 'lazyfin-ledger.csv');
  },

  exportPivotCSV: (req: PivotRequest) =>
    downloadBlob('/api/export/pivot.csv', 'lazyfin-pivot.csv', {
      method: 'POST',
      body: JSON.stringify(req),
    }),

  exportBackup: () =>
    downloadBlob('/api/backup/export', 'lazyfin-backup.db', { method: 'POST' }),

  restoreBackup: (file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return request<{ restored: boolean; auth?: AuthState }>('/api/backup/restore', {
      method: 'POST',
      body: fd,
    });
  },
};
