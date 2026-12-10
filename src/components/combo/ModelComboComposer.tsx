import { useEffect, useMemo, useRef, useState } from 'react';
import { DndContext, PointerSensor, pointerWithin, useDraggable, useDroppable, useSensor, useSensors } from '@dnd-kit/core';
import { ArrowDown, ArrowUp, GripVertical, Plus, Search, Trash2, X } from 'lucide-react';
import { useI18n } from '../../i18n';
import { modelComboText, type ModelComboMessage } from '../../i18n/modelCombo';
import {
  COMBO_PLUGIN_ID, newComboName, parseComboConfig, serializeComboConfig, validateComboEntry,
  type ComboConfig, type ComboEntry, type ProviderModelCandidate,
} from '../../services/modelCombos';
import { pluginsApi } from '../../services/plugins';
import { Notice } from '../Notice';
import './ModelComboComposer.css';

export function isComboPlugin(id: string): boolean {
  return id.trim() === COMBO_PLUGIN_ID;
}

type ComposerProps = {
  initial: unknown;
  candidates: ProviderModelCandidate[];
  candidatesLoading: boolean;
  candidatesError: string;
  onRetryCandidates: () => void;
  onDirty: (dirty: boolean) => void;
  registerSave: (save: () => Promise<{ ok: boolean; error: string }>) => void;
};

function providerBadge(provider: string): string {
  return provider.replace(/^openai-compatible-/, '');
}

function CandidateCard({ id, name, sub, index, total, onUp, onDown, onRemove, label }: {
  id: string; name: string; sub: string; index: number; total: number;
  onUp: () => void; onDown: () => void; onRemove: () => void; label: string;
}) {
  const { attributes, listeners, setNodeRef, isDragging, transform } = useDraggable({ id });
  return <article ref={setNodeRef} className={`combo-candidate${isDragging ? ' dragging' : ''}`}
    style={transform ? { transform: `translate3d(${transform.x}px, ${transform.y}px, 0)` } : undefined}>
    <button type="button" className="icon-button quiet tiny-button combo-grip" {...attributes} {...listeners} aria-label={label}>
      <GripVertical size={15} />
    </button>
    <div className="combo-candidate-text">
      <strong title={name}>{name}</strong>
      <span>{sub}</span>
    </div>
    <div className="combo-candidate-actions" onPointerDown={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
      {index === 0 ? <span className="combo-first-badge">1st</span> : null}
      <button type="button" className="icon-button quiet tiny-button" disabled={index === 0} onClick={onUp} aria-label="up"><ArrowUp size={13} /></button>
      <button type="button" className="icon-button quiet tiny-button" disabled={index >= total - 1} onClick={onDown} aria-label="down"><ArrowDown size={13} /></button>
      <button type="button" className="icon-button quiet tiny-button" onClick={onRemove} aria-label="remove"><X size={13} /></button>
    </div>
  </article>;
}

export function ModelComboComposer({ initial, candidates, candidatesLoading, candidatesError, onRetryCandidates, onDirty, registerSave }: ComposerProps) {
  const { locale } = useI18n();
  const t = (key: ModelComboMessage, vars?: Record<string, string | number>) => modelComboText(key, locale, vars);
  const [combos, setCombos] = useState<ComboEntry[]>(() => parseComboConfig(initial).combos);
  const [selected, setSelected] = useState(0);
  const [search, setSearch] = useState('');
  const [error, setError] = useState('');
  const sensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 6 } }));
  const active = combos[selected] ?? null;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    const inCombo = new Set((active?.models ?? []).map((m) => `${m.provider.toLowerCase()}/${m.model.toLowerCase()}`));
    return candidates.filter((c) => !inCombo.has(c.key.toLowerCase()) && (!q || `${c.provider}/${c.model} ${c.displayName}`.toLowerCase().includes(q))).slice(0, 200);
  }, [candidates, search, active]);

  const commit = (next: ComboEntry[]) => {
    setCombos(next);
    onDirty(true);
    setError('');
  };

  const updateActive = (patch: Partial<ComboEntry>) => {
    if (!active) return;
    const next = combos.map((c, i) => (i === selected ? { ...c, ...patch } : c));
    commit(next);
  };

  const move = (from: number, to: number) => {
    if (!active || to < 0 || to >= active.models.length) return;
    const models = [...active.models];
    const [item] = models.splice(from, 1);
    models.splice(to, 0, item);
    updateActive({ models });
  };

  const saveRef = useRef<(() => Promise<{ ok: boolean; error: string }>) | null>(null);
  saveRef.current = async () => {
    const taken = new Set<string>();
    for (const c of combos) {
      const err = validateComboEntry(c, taken);
      if (err) {
        setSelected(combos.indexOf(c));
        setError(t('nameError'));
        return { ok: false, error: t('nameError') };
      }
      taken.add(c.name.trim().toLowerCase());
    }
    try {
      const payload = serializeComboConfig({ combos, fallback: parseComboConfig(initial).fallback });
      await pluginsApi.patchConfig(COMBO_PLUGIN_ID, payload, { nullMeansDelete: false });
      onDirty(false);
      return { ok: true, error: '' };
    } catch (e) {
      const message = e instanceof Error ? e.message : String(e);
      setError(message);
      return { ok: false, error: message };
    }
  };
  const registered = useRef(false);
  useEffect(() => {
    if (!registered.current) {
      registered.current = true;
      registerSave(() => saveRef.current!());
    }
  }, [registerSave]);

  return <div className="combo-composer">
    <div className="combo-composer-head">
      <div>
        <h3>{t('title')}</h3>
        <p>{t('description')}</p>
      </div>
      <button type="button" className="secondary-button compact-button" onClick={() => {
        const next = [...combos, { name: newComboName(combos), strategy: 'fallback' as const, sticky_limit: 1, models: [] }];
        commit(next);
        setSelected(next.length - 1);
      }}><Plus size={14} />{t('add')}</button>
    </div>
    {error ? <Notice tone="error" variant="text">{error}</Notice> : null}
    {combos.length === 0 ? <p className="combo-empty">{t('empty')}</p> : (
      <div className="combo-workspace">
        <div className="combo-list" role="tablist" aria-label={t('title')}>
          {combos.map((c, i) => (
            <button key={c.name || i} type="button" role="tab" aria-selected={i === selected}
              className={`combo-tab${i === selected ? ' active' : ''}`} onClick={() => setSelected(i)}>
              <span>{c.name || `combo-${i + 1}`}</span>
              <small>{c.strategy === 'round-robin' ? t('strategyRoundRobin') : t('strategyFallback')} · {c.models.length}</small>
            </button>
          ))}
        </div>
        {active ? (
          <div className="combo-detail">
            <label className="combo-field">
              <span>{t('comboName')}</span>
              <input value={active.name} placeholder={t('comboNamePlaceholder')} autoComplete="off" spellCheck={false} maxLength={128}
                onChange={(e) => updateActive({ name: e.currentTarget.value })} />
            </label>
            <div className="combo-strategy" role="radiogroup" aria-label={t('strategy')}>
              {(['fallback', 'round-robin'] as const).map((s) => (
                <label key={s} className={`combo-strategy-option${active.strategy === s ? ' active' : ''}`}>
                  <input type="radio" name={`combo-strategy-${selected}`} checked={active.strategy === s} onChange={() => updateActive({ strategy: s })} />
                  <span><strong>{t(s === 'fallback' ? 'strategyFallback' : 'strategyRoundRobin')}</strong>
                    <small>{t(s === 'fallback' ? 'strategyFallbackHint' : 'strategyRoundRobinHint')}</small></span>
                </label>
              ))}
            </div>
            {active.strategy === 'round-robin' ? (
              <label className="combo-field combo-sticky">
                <span>{t('stickyLimit')}<small>{t('stickyLimitHint')}</small></span>
                <input type="number" min={1} max={1000} value={active.sticky_limit}
                  onChange={(e) => updateActive({ sticky_limit: Math.max(1, Math.floor(e.currentTarget.valueAsNumber || 1)) })} />
              </label>
            ) : null}
            <p className="combo-hint">{t('orderHint')} {t('usage')}</p>
            <DndContext sensors={sensors} collisionDetection={pointerWithin}
              onDragEnd={({ active: drag, over }) => {
                if (!active || !over || drag.id === over.id) return;
                const idOf = (m: { provider: string; model: string }, i: number) => `${selected}:${i}:${m.provider}/${m.model}`;
                const from = active.models.findIndex((m, i) => idOf(m, i) === String(drag.id));
                const to = active.models.findIndex((m, i) => idOf(m, i) === String(over.id));
                if (from >= 0 && to >= 0) move(from, to);
              }}>
              <div className="combo-columns">
                <div className="combo-dropzone">
                  {active.models.length === 0 ? <p className="combo-empty">{t('candidateEmpty')}</p> : active.models.map((m, i) => (
                    <DropSlot key={`${selected}:${i}:${m.provider}/${m.model}`} id={`${selected}:${i}:${m.provider}/${m.model}`}>
                      <CandidateCard id={`${selected}:${i}:${m.provider}/${m.model}`}
                        name={m.model} sub={`${providerBadge(m.provider)} · #${i + 1}`} index={i} total={active.models.length}
                        label={m.model} onUp={() => move(i, i - 1)} onDown={() => move(i, i + 1)}
                        onRemove={() => updateActive({ models: active.models.filter((_, j) => j !== i) })} />
                    </DropSlot>
                  ))}
                  {active.models.length > 0 ? <DropSlot id={`${selected}:end`} end /> : null}
                </div>
                <aside className="combo-palette">
                  <label className="combo-search"><Search size={14} /><input value={search} placeholder={t('search')} onChange={(e) => setSearch(e.currentTarget.value)} /></label>
                  <p className="combo-hint">{t('availableHint')}</p>
                  {candidatesLoading ? <p className="combo-empty">{t('loadingModels')}</p>
                    : candidatesError ? <p className="combo-empty">{candidatesError} <button type="button" className="secondary-button compact-button" onClick={onRetryCandidates}>retry</button></p>
                      : filtered.length === 0 ? <p className="combo-empty">—</p>
                        : filtered.map((c) => (
                          <button key={c.key} type="button" className="combo-palette-item"
                            onClick={() => updateActive({ models: [...active.models, { provider: c.provider, model: c.model }] })}>
                            <strong title={c.model}>{c.displayName}</strong><span>{providerBadge(c.provider)}</span>
                          </button>
                        ))}
                </aside>
              </div>
            </DndContext>
            <div className="combo-detail-actions">
              <button type="button" className="secondary-button compact-button" onClick={() => {
                if (!window.confirm(t('removeCombo', { name: active.name }))) return;
                const next = combos.filter((_, i) => i !== selected);
                commit(next);
                setSelected(Math.max(0, selected - 1));
              }}><Trash2 size={14} />{t('removeCombo')}</button>
            </div>
          </div>
        ) : null}
      </div>
    )}
  </div>;
}

function DropSlot({ id, children, end }: { id: string; children?: React.ReactNode; end?: boolean }) {
  const { setNodeRef, isOver } = useDroppable({ id });
  return <div ref={setNodeRef} className={`combo-slot${isOver ? ' over' : ''}${end ? ' end' : ''}`}>{children}</div>;
}
