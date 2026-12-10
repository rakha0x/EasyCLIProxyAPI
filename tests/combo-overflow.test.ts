import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';

describe('combo overflow guards', () => {
  const css = readFileSync('src/components/combo/ModelComboComposer.css', 'utf8');
  const tsx = readFileSync('src/components/combo/ModelComboComposer.tsx', 'utf8');
  it('contains every grid row/card/panel/list', () => {
    for (const token of ['.combo-composer', '.combo-tabs', '.combo-panel', '.combo-form', '.combo-chain', '.combo-candidate', '.combo-add', '.combo-tab-name', '.combo-candidate-text strong', '.select-menu-trigger']) {
      expect(css.includes(token)).toBe(true);
    }
  });
  it('no native select elements remain in composer', () => {
    expect(/<Select[\s>]/.test(tsx)).toBe(false);
    expect(tsx.includes('SelectMenu')).toBe(true);
  });
  it('SelectMenu dropdown renders in a portal above the dialog', () => {
    const menu = readFileSync('src/components/SelectMenu.tsx', 'utf8');
    expect(menu.includes('createPortal')).toBe(true);
    const css = readFileSync('src/components/SelectMenu.css', 'utf8');
    expect(css.includes('z-index: var(--z-overlay-menu, 220)')).toBe(true);
  });
});
