import { describe, expect, it } from 'bun:test';
import {
  candidatesFromApiKeys,
  candidatesFromCredentials,
  mergeCandidates,
  newComboName,
  parseComboConfig,
  serializeComboConfig,
  validateComboEntry,
} from '../src/services/modelCombos';

describe('model combo config', () => {
  it('parses combos with strategy defaults and drops empty targets', () => {
    const config = parseComboConfig({
      combos: [{
        name: ' premium-coding ', strategy: 'ROUND-ROBIN', sticky_limit: 0,
        models: [{ provider: ' codex ', model: ' gpt-5.2 ' }, { provider: '', model: 'x' }],
      }],
      fallback: { enabled: false, cooldown_seconds: 10 },
    });
    expect(config.combos).toHaveLength(1);
    expect(config.combos[0].strategy).toBe('round-robin');
    expect(config.combos[0].sticky_limit).toBe(1);
    expect(config.combos[0].models).toEqual([{ provider: 'codex', model: 'gpt-5.2' }]);
    expect(config.fallback.enabled).toBe(false);
    expect(config.fallback.cooldown_seconds).toBe(10);
  });

  it('rejects reserved, duplicate, recursive, and duplicate-target combos', () => {
    const taken = new Set<string>();
    expect(validateComboEntry({ name: 'auto', strategy: 'fallback', sticky_limit: 1, models: [{ provider: 'a', model: 'b' }] }, taken)).not.toBe('');
    expect(validateComboEntry({ name: 'x', strategy: 'fallback', sticky_limit: 1, models: [] }, taken)).toBe('empty');
    taken.add('x');
    expect(validateComboEntry({ name: 'X', strategy: 'fallback', sticky_limit: 1, models: [{ provider: 'a', model: 'b' }] }, taken)).toBe('duplicate');
    expect(validateComboEntry({ name: 'y', strategy: 'fallback', sticky_limit: 1, models: [{ provider: 'a', model: 'y' }] }, new Set())).toBe('recursive');
    expect(validateComboEntry({ name: 'z', strategy: 'fallback', sticky_limit: 1, models: [{ provider: 'a', model: 'b' }, { provider: 'A', model: 'B' }] }, new Set())).toBe('duplicate-target');
    expect(validateComboEntry({ name: 'ok', strategy: 'fallback', sticky_limit: 1, models: [{ provider: 'a', model: 'b' }] }, new Set())).toBe('');
  });

  it('round-trips serialize/parse and generates fresh names', () => {
    const combos = [{ name: 'a', strategy: 'fallback' as const, sticky_limit: 1, models: [{ provider: 'codex', model: 'm' }] }];
    const parsed = parseComboConfig(serializeComboConfig({ combos, fallback: parseComboConfig({}).fallback }));
    expect(parsed.combos).toEqual(combos);
    expect(newComboName(combos)).toBe('combo-2');
  });

  it('derives host routing providers from api-keys config payload', () => {
    const candidates = candidatesFromApiKeys({
      'codex-api-key': [{ name: 'main', keys: [{ 'api-key': 'k', models: [{ name: 'gpt-5.2' }, { name: 'gpt-5.2', alias: 'fast' }] }] }],
      'openai-compatibility': [{ name: 'GLM Pool', keys: [{ 'api-key': 'k', models: [{ name: 'glm-4.7' }] }] }],
    });
    const keys = new Map(candidates.map((c) => [c.key, c.provider]));
    expect(keys.get('codex/gpt-5.2')).toBe('codex');
    expect(keys.get('codex/fast')).toBe('codex');
    expect(keys.get('openai-compatible-glm-pool/glm-4.7')).toBe('openai-compatible-glm-pool');
  });

  it('inherits group-level models for key entries without their own models', () => {
    const candidates = candidatesFromApiKeys({
      meta: [{ name: 'meta-1', keys: [{ 'api-key': 'k', models: [{ name: 'muse-spark-1.3-contributor', alias: 'deepseek/deepseek-v4.1-flash' }] }] }],
      'openai-compatibility': [
        { name: 'agnes-ai', keys: [{ 'api-key': 'k1' }, { 'api-key': 'k2' }], models: [{ name: 'agnes-3.0-flash', alias: 'agnes/agnes-3.0-flash' }] },
        { name: 'venice-ai', disabled: true, keys: [{ 'api-key': 'k' }], models: [{ name: 'should-be-skipped' }] },
      ],
    });
    const keys = new Map(candidates.map((c) => [c.key, c.provider]));
    expect(keys.get('meta/muse-spark-1.3-contributor')).toBe('meta');
    expect(keys.get('meta/deepseek/deepseek-v4.1-flash')).toBe('meta');
    expect(keys.get('openai-compatible-agnes-ai/agnes-3.0-flash')).toBe('openai-compatible-agnes-ai');
    expect(keys.get('openai-compatible-agnes-ai/agnes/agnes-3.0-flash')).toBe('openai-compatible-agnes-ai');
    expect([...keys.keys()].some((k) => k.includes('should-be-skipped') || k.includes('venice'))).toBe(false);
  });

  it('merges credential catalogs without duplicates', () => {
    const merged = mergeCandidates([
      [{ key: 'codex/m', provider: 'codex', model: 'm', displayName: 'm', section: 's', source: 'config' }],
      candidatesFromCredentials([{ name: 'cred', provider: 'codex', models: [{ id: 'm', displayName: '' }, { id: 'n', displayName: 'N' }] }]),
    ]);
    expect(merged.map((c) => c.key)).toEqual(['codex/m', 'codex/n']);
  });
});
