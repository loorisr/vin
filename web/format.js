// Couleurs de vin, toujours dans cet ordre (voir aussi colors dans api.go).
export const COLORS = { rouge: 'Rouge', rose: 'Rosé', blanc: 'Blanc', effervescent: 'Effervescent' };

// Avis personnel, selon la valeur enregistrée (0 : sans avis).
export const OPINIONS = { 1: '👍 Aimé', '-1': '👎 Pas aimé' };

export const $ = (id) => document.getElementById(id);
export const number = new Intl.NumberFormat('fr-FR');
export const plural = (n, word) => `${number.format(n)}\u00a0${word}${n >= 2 ? 's' : ''}`;
const euro = new Intl.NumberFormat('fr-FR', { style: 'currency', currency: 'EUR', trailingZeroDisplay: 'stripIfInteger' });
export const euros = (n) => euro.format(n);
export const byName = new Intl.Collator('fr', { numeric: true, sensitivity: 'base' });
export const sum = (items, get) => items.reduce((total, x) => total + get(x), 0);

export function el(tag, cls, ...children) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  node.append(...children);
  return node;
}

export function button(text, onclick) {
  const btn = el('button', '', text);
  btn.type = 'button';
  btn.onclick = onclick;
  return btn;
}

// Pastille de la couleur d'un vin, toujours accompagnée de son nom.
export function dot(color) {
  const node = el('i', 'dot');
  node.dataset.color = color;
  return node;
}
