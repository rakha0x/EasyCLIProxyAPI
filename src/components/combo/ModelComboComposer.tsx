import { useEffect, useMemo, useRef, useState } from 'react';
import {
  closestCenter, DndContext, DragOverlay, KeyboardSensor, PointerSensor, useSensor, useSensors,
  type DragEndEvent, type DragStartEvent,
} from '@dnd-kit/core';
import { arrayMove, SortableContext, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy } from '@dnd-kit/sortable';
import { CSS as DndCss } from '@dnd-kit/utilities';
import { ArrowDown, ArrowUp, GripVertical, Plus, Search, Trash2, X } from 'lucide-react';
import { useI18n } from '../../i18n';
import { modelComboText, type ModelComboMessage } from '../../i18n/modelCombo';
import {
  COMBO_PLUGIN_ID, newComboName, parseComboConfig, serializeComboConfig, validateComboEntry,
  type ComboEntry, type ProviderModelCandidate,
} from '../../services/modelCombos';
import { pluginsApi } from '../../services/plugins';
import { SelectMenu } from '../SelectMenu';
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

function modelKey(m: { provider: string; model: string }, index: number): string {
  return `${index}:${m.provider}/${m.model}`;
}

function SortableCandidate({ id, index, total, name, sub, onUp, onDown, onRemove }: {
  id: string; index: number; total: number; name: string; sub: string;
  onUp: () => void; onDown: () => void; onRemove: () => void;
}) {
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id });
  return <article ref={setNodeRef}
    style={{ transform: DndCss.Transform.toString(transform), transition: isDragging ? undefined : transition }}
    className={`combo-candidate${isDragging ? ' dragging' : ''}`}>
    <button type="button" className="icon-button quiet tiny-button combo-grip" {...attributes} {...listeners} aria-label={name}>
      <GripVertical size={15} />
    </button>
    <span className="combo-rank" aria-hidden="true">{index + 1}</span>
    <div className="combo-candidate-text">
      <strong title={name}>{name}</strong>
      <span>{sub}</span>
    </div>
    <div className="combo-candidate-actions" onPointerDown={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
      <button type="button" className="icon-button quiet tiny-button" disabled={index === 0} onClick={onUp} title="up" aria-label="up"><ArrowUp size={13} /></button>
      <button type="button" className="icon-button quiet tiny-button" disabled={index >= total - 1} onClick={onDown} title="down" aria-label="down"><ArrowDown size={13} /></button>
      <button type="button" className="icon-button quiet tiny-button" onClick={onRemove} title="remove" aria-label="remove"><X size={13} /></button>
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
  const [activeDragId, setActiveDragId] = useState<string | null>(null);
  const [pendingDelete, setPendingDelete] = useState<number | null>(null);
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const active = combos[selected] ?? null;
  const byKey = useMemo(() => new Map(candidates.map((c) => [c.key.toLowerCase(), c])), [candidates]);

  const available = useMemo(() => {
    const q = search.trim().toLowerCase();
    const inCombo = new Set((active?.models ?? []).map((m) => `${m.provider.toLowerCase()}/${m.model.toLowerCase()}`));
    return candidates
      .filter((c) => !inCombo.has(c.key.toLowerCase()) && (!q || `${c.provider}/${c.model} ${c.displayName}`.toLowerCase().includes(q)))
      .slice(0, 200);
  }, [candidates, search, active]);

  const commit = (next: ComboEntry[]) => {
    setCombos(next);
    onDirty(true);
    setError('');
  };

  const updateActive = (patch: Partial<ComboEntry>) => {
    if (!active) return;
    commit(combos.map((c, i) => (i === selected ? { ...c, ...patch } : c)));
  };

  const moveActive = (from: number, to: number) => {
    if (!active || to < 0 || to >= active.models.length || from === to) return;
    updateActive({ models: arrayMove(active.models, from, to) });
  };

  const handleChainDragEnd = (event: DragEndEvent) => {
    setActiveDragId(null);
    if (!active) return;
    const { active: drag, over } = event;
    if (!over || drag.id === over.id) return;
    const ids = active.models.map((m, i) => modelKey(m, i));
    const from = ids.indexOf(String(drag.id));
    const to = ids.indexOf(String(over.id));
    if (from >= 0 && to >= 0) moveActive(from, to);
  };

  const handleChainDragStart = (event: DragStartEvent) => setActiveDragId(String(event.active.id));
  const handleChainDragCancel = () => setActiveDragId(null);
  const dragModel = active && activeDragId ? active.models[active.models.map((m, i) => modelKey(m, i)).indexOf(activeDragId)] ?? null : null;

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

  const createCombo = () => {
    const next = [...combos, { name: newComboName(combos), strategy: 'fallback' as const, sticky_limit: 1, models: [] }];
    commit(next);
    setSelected(next.length - 1);
    setPendingDelete(null);
  };

  const deleteCombo = (index: number) => {
    commit(combos.filter((_, i) => i !== index));
    setSelected(Math.max(0, index - 1));
    setPendingDelete(null);
  };

  return <div className="combo-composer">
    <div className="combo-composer-head">
      <div>
        <h3>{t('title')}</h3>
        <p>{t('description')}</p>
      </div>
      <button type="button" className="primary-button compact-button" onClick={createCombo}><Plus size={14} />{t('add')}</button>
    </div>
    {error ? <Notice tone="error" variant="text">{error}</Notice> : null}
    {combos.length === 0 ? <p className="combo-empty">{t('empty')}</p> : (
      <div className="combo-editor">
        <div className="combo-tabs" role="tablist" aria-label={t('title')}>
          {combos.map((c, i) => (
            <div key={c.name || i} role="tab" aria-selected={i === selected} tabIndex={0}
              className={`combo-tab${i === selected ? ' active' : ''}`}
              onClick={() => { setSelected(i); setPendingDelete(null); }}
              onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setSelected(i); setPendingDelete(null); } }}>
              <span className="combo-tab-name">{c.name || `combo-${i + 1}`}</span>
              <span className="combo-tab-meta">{c.strategy === 'round-robin' ? t('strategyRoundRobin') : t('strategyFallback')} · {c.models.length}</span>
              {combos.length > 0 ? (
                pendingDelete === i ? (
                  <span className="combo-tab-confirm" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                    <button type="button" className="secondary-button compact-button" onClick={(e) => { e.stopPropagation(); setPendingDelete(null); }}>{t('cancelDelete')}</button>
                    <button type="button" className="primary-button compact-button" onClick={(e) => { e.stopPropagation(); deleteCombo(i); }}>{t('confirmDelete')}</button>
                  </span>
                ) : (
                  <button type="button" className="icon-button quiet tiny-button combo-tab-close"
                    aria-label={t('removeCombo')} title={t('removeCombo')}
                    onClick={(e) => { e.stopPropagation(); setPendingDelete(i); }}
                    onKeyDown={(e) => e.stopPropagation()}>
                    <Trash2 size={12} />
                  </button>
                )
              ) : null}
            </div>
          ))}
        </div>
        {active ? (
          <div className="combo-panel">
            <div className="combo-form">
              <label className="combo-field combo-field-name">
                <span>{t('comboName')}</span>
                <input value={active.name} placeholder={t('comboNamePlaceholder')} autoComplete="off" spellCheck={false} maxLength={128}
                  onChange={(e) => updateActive({ name: e.currentTarget.value })} />
              </label>
              <div className="combo-field combo-field-strategy">
                <span id={`combo-strategy-label-${selected}`}>{t('strategy')}</span>
                <SelectMenu ariaLabelledBy={`combo-strategy-label-${selected}`} value={active.strategy}
                  onChange={(v) => updateActive({ strategy: v as 'fallback' | 'round-robin' })}
                  options={[
                    { value: 'fallback', label: `${t('strategyFallback')} — ${t('strategyFallbackHint')}` },
                    { value: 'round-robin', label: `${t('strategyRoundRobin')} — ${t('strategyRoundRobinHint')}` },
                  ]} />
              </div>
              {active.strategy === 'round-robin' ? (
                <label className="combo-field combo-field-sticky">
                  <span>{t('stickyLimit')}</span>
                  <input type="number" min={1} max={1000} value={active.sticky_limit} title={t('stickyLimitHint')}
                    onChange={(e) => updateActive({ sticky_limit: Math.max(1, Math.floor(e.currentTarget.valueAsNumber || 1)) })} />
                </label>
              ) : null}
            </div>
            <p className="combo-hint">{t('orderHint')} {t('usage')}</p>
            <DndContext sensors={sensors} collisionDetection={closestCenter}
              onDragStart={handleChainDragStart} onDragEnd={handleChainDragEnd} onDragCancel={handleChainDragCancel}>
              <ol className="combo-chain">
                {active.models.length === 0 ? <li><p className="combo-empty">{t('candidateEmpty')}</p></li> : (
                  <SortableContext items={active.models.map((m, i) => modelKey(m, i))} strategy={verticalListSortingStrategy}>
                    {active.models.map((m, i) => (
                      <li key={modelKey(m, i)}>
                        <SortableCandidate id={modelKey(m, i)} index={i} total={active.models.length}
                          name={m.model} sub={providerBadge(m.provider)}
                          onUp={() => moveActive(i, i - 1)} onDown={() => moveActive(i, i + 1)}
                          onRemove={() => updateActive({ models: active.models.filter((_, j) => j !== i) })} />
                      </li>
                    ))}
                  </SortableContext>
                )}
              </ol>
              <DragOverlay dropAnimation={null}>
                {dragModel ? (
                  <article className="combo-candidate dragging">
                    <GripVertical size={15} />
                    <span className="combo-rank" aria-hidden="true">?</span>
                    <div className="combo-candidate-text">
                      <strong>{dragModel.model}</strong>
                      <span>{providerBadge(dragModel.provider)}</span>
                    </div>
                  </article>
                ) : null}
              </DragOverlay>
            </DndContext>
            <div className="combo-add">
              <label className="combo-search"><Search size={14} /><input value={search} placeholder={t('search')} aria-label={t('search')} onChange={(e) => setSearch(e.currentTarget.value)} /></label>
              <div className="combo-add-row">
                <SelectMenu ariaLabel={t('addModel')}
                  value="" placeholder={candidatesLoading ? t('loadingModels') : candidatesError || (available.length === 0 ? '—' : t('addModel'))}
                  disabled={candidatesLoading || Boolean(candidatesError) || available.length === 0}
                  emptyText={t('candidateEmpty')}
                  options={available.map((c) => ({ value: c.key.toLowerCase(), label: `${c.displayName} · ${providerBadge(c.provider)}`, group: providerBadge(c.provider) }))}
                  onChange={(v) => {
                    const picked = byKey.get(v);
                    if (!picked) return;
                    updateActive({ models: [...active.models, { provider: picked.provider, model: picked.model }] });
                  }} />
                {candidatesError ? <button type="button" className="secondary-button compact-button" onClick={onRetryCandidates}>retry</button> : null}
              </div>
              <p className="combo-hint">{t('availableHint')} ({candidates.length})</p>
            </div>
          </div>
        ) : null}
      </div>
    )}
  </div>;
}
