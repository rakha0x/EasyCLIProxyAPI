import { isRecord, readString } from './managementApi';

export interface ComboModelTarget {
  provider: string;
  model: string;
}

export interface ComboEntry {
  name: string;
  strategy: 'fallback' | 'round-robin';
  sticky_limit: number;
  models: ComboModelTarget[];
}

export interface ComboFallbackPolicy {
  enabled: boolean;
  cooldown_seconds: number;
  fallback_on_status: number[];
  no_fallback_on_status: number[];
  timeout_seconds: number;
}

export interface ComboConfig {
  combos: ComboEntry[];
  fallback: ComboFallbackPolicy;
}

export const COMBO_PLUGIN_ID = 'model-combo-router';

export const DEFAULT_FALLBACK: ComboFallbackPolicy = {
  enabled: true,
  cooldown_seconds: 60,
  fallback_on_status: [401, 403, 408, 409, 429, 499, 500, 502, 503, 504],
  no_fallback_on_status: [400, 404, 422],
  timeout_seconds: 60,
};

const asArray = (v: unknown): unknown[] => Array.isArray(v) ? v : [];

export function parseComboConfig(raw: unknown): ComboConfig {
  const src = isRecord(raw) ? raw : {};
  const combos = asArray(src.combos).filter(isRecord).map((c) => ({
    name: readString(c, 'name'),
    strategy: readString(c, 'strategy').toLowerCase() === 'round-robin' ? 'round-robin' as const : 'fallback' as const,
    sticky_limit: Number.isSafeInteger(c['sticky_limit']) && (c['sticky_limit'] as number) > 0 ? c['sticky_limit'] as number : 1,
    models: asArray(c['models']).filter(isRecord).map((m) => ({
      provider: readString(m, 'provider'),
      model: readString(m, 'model'),
    })).filter((m) => m.provider && m.model),
  }));
  const fb = isRecord(src.fallback) ? src.fallback : {};
  // Absent lists (e.g. older saves) mean "defaults", never "disable fallback":
  // serializing [] back would permanently override the Go defaults with nothing.
  const fallbackOn = asArray(fb['fallback_on_status']).map(Number).filter((n) => Number.isInteger(n));
  const noFallbackOn = asArray(fb['no_fallback_on_status']).map(Number).filter((n) => Number.isInteger(n));
  return {
    combos,
    fallback: {
      enabled: typeof fb['enabled'] === 'boolean' ? fb['enabled'] as boolean : DEFAULT_FALLBACK.enabled,
      cooldown_seconds: Number.isSafeInteger(fb['cooldown_seconds']) ? fb['cooldown_seconds'] as number : DEFAULT_FALLBACK.cooldown_seconds,
      fallback_on_status: fallbackOn.length ? fallbackOn : [...DEFAULT_FALLBACK.fallback_on_status],
      no_fallback_on_status: noFallbackOn.length ? noFallbackOn : [...DEFAULT_FALLBACK.no_fallback_on_status],
      timeout_seconds: Number.isSafeInteger(fb['timeout_seconds']) && (fb['timeout_seconds'] as number) >= 0 ? fb['timeout_seconds'] as number : DEFAULT_FALLBACK.timeout_seconds,
    },
  };
}

export function serializeComboConfig(config: ComboConfig): Record<string, unknown> {
  return {
    combos: config.combos.map((c) => ({
      name: c.name,
      strategy: c.strategy,
      sticky_limit: c.sticky_limit,
      models: c.models.map((m) => ({ provider: m.provider, model: m.model })),
    })),
    fallback: {
      enabled: config.fallback.enabled,
      cooldown_seconds: config.fallback.cooldown_seconds,
      fallback_on_status: config.fallback.fallback_on_status,
      no_fallback_on_status: config.fallback.no_fallback_on_status,
      timeout_seconds: config.fallback.timeout_seconds,
    },
  };
}

export type ComboDraft = ComboConfig & { touched: boolean };

export function validateComboEntry(entry: ComboEntry, taken: Set<string>): string {
  const name = entry.name.trim();
  if (!name || name.length > 128) return 'name';
  if (name.toLowerCase() === 'auto') return 'reserved';
  if (name !== entry.name) return 'name';
  if (taken.has(name.toLowerCase())) return 'duplicate';
  if (entry.models.length === 0) return 'empty';
  const seen = new Set<string>();
  for (const m of entry.models) {
    if (!m.provider.trim() || !m.model.trim()) return 'target';
    if (m.model.toLowerCase() === name.toLowerCase()) return 'recursive';
    const key = `${m.provider.toLowerCase()}/${m.model.toLowerCase()}`;
    if (seen.has(key)) return 'duplicate-target';
    seen.add(key);
  }
  return '';
}

export function newComboName(existing: ComboEntry[]): string {
  const taken = new Set(existing.map((c) => c.name.toLowerCase()));
  let n = existing.length + 1;
  while (taken.has(`combo-${n}`)) n += 1;
  return `combo-${n}`;
}
export type ProviderModelCandidate = {
  key: string;
  provider: string;
  model: string;
  displayName: string;
  section: string;
  source: 'config' | 'credential';
};

export type CredentialCatalogEntry = { name: string; provider: string; models: { id: string; displayName: string }[] };

export function candidatesFromCredentials(files: CredentialCatalogEntry[]): ProviderModelCandidate[] {
  const out: ProviderModelCandidate[] = [];
  const seen = new Set<string>();
  for (const file of files) {
    const provider = file.provider.trim().toLowerCase();
    if (!provider) continue;
    for (const model of file.models) {
      const id = model.id.trim();
      if (!id) continue;
      const key = `${provider}/${id}`.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      out.push({ key, provider, model: id, displayName: model.displayName || `${id} · ${file.name}`, section: 'credential', source: 'credential' });
    }
  }
  return out.sort((a, b) => a.provider.localeCompare(b.provider) || a.model.localeCompare(b.model));
}

export function mergeCandidates(lists: ProviderModelCandidate[][]): ProviderModelCandidate[] {
  const seen = new Set<string>();
  const out: ProviderModelCandidate[] = [];
  for (const list of lists) {
    for (const c of list) {
      if (seen.has(c.key)) continue;
      seen.add(c.key);
      out.push(c);
    }
  }
  return out.sort((a, b) => a.provider.localeCompare(b.provider) || a.model.localeCompare(b.model));
}

export function candidatesFromApiKeys(payload: unknown): ProviderModelCandidate[] {
  if (!isRecord(payload)) return [];
  const out: ProviderModelCandidate[] = [];
  const seen = new Set<string>();
  const addCandidate = (provider: string, model: string, displayName: string, section: string, source: 'config' | 'credential') => {
    const key = `${provider}/${model}`.toLowerCase();
    if (seen.has(key)) return;
    seen.add(key);
    out.push({ key, provider, model, displayName: displayName || model, section, source });
  };
  const pushModels = (routingProvider: string, section: string, groupName: string, models: unknown) => {
    if (!Array.isArray(models)) return;
    for (const m of models) {
      if (typeof m === 'string') {
        const name = m.trim();
        if (name) addCandidate(routingProvider, name, '', section, 'config');
      } else if (isRecord(m)) {
        const name = readString(m, 'name');
        const alias = readString(m, 'alias');
        if (name) addCandidate(routingProvider, name, readString(m, 'display-name', 'display_name', 'displayName'), section, 'config');
        if (alias && alias.toLowerCase() !== name.toLowerCase()) {
          addCandidate(routingProvider, alias, `${alias} (${name})${groupName ? ` · ${groupName}` : ''}`, section, 'config');
        }
      }
    }
  };
  for (const [section, groups] of Object.entries(payload)) {
    if (!Array.isArray(groups)) continue;
    const normalized = section.replace(/-api-key$/, '');
    const isOpenAI = normalized === 'openai-compatibility' || normalized === 'openai-compatible';
    for (const group of groups.filter(isRecord)) {
      if (group.disabled === true) continue;
      const groupName = readString(group, 'name');
      const routingProvider = isOpenAI
        ? (groupName ? `openai-compatible-${groupName.toLowerCase().replace(/[^a-z0-9]+/g, '-')}` : 'openai-compatible')
        : normalized;
      const groupModels = Array.isArray(group.models) ? group.models : [];
      const keys = Array.isArray(group.keys) ? group.keys.filter(isRecord) : [];
      if (isOpenAI) {
        if (groupModels.length > 0) pushModels(routingProvider, section, groupName, groupModels);
        else for (const key of keys) {
          if (key.disabled === true) continue;
          pushModels(routingProvider, section, groupName, key.models);
        }
        continue;
      }
      if (keys.length === 0) {
        pushModels(routingProvider, section, groupName, groupModels);
        continue;
      }
      for (const key of keys) {
        if (key.disabled === true) continue;
        const keyModels = Array.isArray(key.models) && key.models.length > 0 ? key.models : groupModels;
        pushModels(routingProvider, section, groupName, keyModels);
      }
    }
  }
  return out.sort((a, b) => a.provider.localeCompare(b.provider) || a.model.localeCompare(b.model));
}
