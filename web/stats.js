// Écran Statistiques : les bouteilles par catégorie, région, millésime et cépage.
import { $, COLORS, byName, dot, el, euros, grapesOf, number, plural, sum } from './format.js';

const percent = (n) => `${n > 0 && n < 1 ? 'moins de 1' : Math.round(n)}\u00a0%`;

// scope : « stock » (en cave) ou « drunk » (sorties depuis un an).
export function renderStats(stats, scope, openFilter) {
  const rows = stats.filter((s) => s[scope].bottles).map(({ color, region, vintage, grapes, [scope]: count }) => ({ color, region, vintage, grapes, ...count }));
  const bottles = (items) => sum(items, (r) => r.bottles);
  const total = bottles(rows);
  const wines = (items) => plural(sum(items, (r) => r.wines), 'vin');
  const colors = Object.keys(COLORS).filter((c) => rows.some((r) => r.color === c));
  const clickable = scope === 'stock'; // un vin sorti n'est peut-être plus dans la liste

  const tile = (n, text) => el('div', 'tile', el('b', '', number.format(n)), el('span', '', text));
  const kinds = sum(rows, (r) => r.wines);
  $('s-tiles').replaceChildren(
    tile(total, `bouteille${total >= 2 ? 's' : ''} ${scope === 'stock' ? 'en cave' : `sortie${total >= 2 ? 's' : ''}`}`),
    tile(kinds, kinds >= 2 ? 'vins différents' : 'vin'));
  const value = sum(stats, (s) => s.value);
  if (scope === 'stock' && value) {
    const unpriced = sum(stats, (s) => s.unpriced);
    $('s-tiles').append(el('div', 'tile wide', el('b', '', euros(Math.round(value))),
      el('span', '', `valeur de la cave${unpriced ? `, sans compter ${plural(unpriced, 'vin')} au prix inconnu` : ''}`)));
  }

  const none = scope === 'stock' ? 'Aucune bouteille en cave.' : 'Aucune bouteille sortie depuis un an.';
  bars($('s-colors'), colors.map((color) => {
    const items = rows.filter((r) => r.color === color);
    return {
      name: [dot(color), COLORS[color]],
      value: bottles(items),
      segments: [[color, bottles(items)]],
      detail: `${percent((bottles(items) / total) * 100)} · ${wines(items)}`,
      onclick: clickable && (() => openFilter(color, null)),
    };
  }), none);

  // Une barre par valeur de keys(r), partagée entre les catégories.
  const group = (keys, label, target) => [...new Set(rows.flatMap(keys))].map((key) => {
    const items = rows.filter((r) => keys(r).includes(key));
    const segments = colors.map((color) => [color, bottles(items.filter((r) => r.color === color))]).filter(([, n]) => n);
    return {
      key,
      name: [label(key)],
      value: bottles(items),
      segments,
      detail: segments.map(([color, n]) => `${COLORS[color]}\u00a0${number.format(n)}`).join(' · '),
      onclick: clickable && (() => openFilter('', ...target(key))),
    };
  });
  const mostFirst = (a, b) => b.value - a.value || byName.compare(a.key, b.key);

  bars($('s-regions'), group((r) => [r.region], (region) => region || 'Sans région', (region) => [region]).sort(mostFirst), none);

  // Du plus ancien au plus récent, puis les vins sans millésime.
  const year = (vintage) => (vintage ? String(vintage) : 'Sans millésime');
  bars($('s-vintages'), group((r) => [r.vintage ?? 0], year, (vintage) => [null, { label: year(vintage), test: (w) => w.vintage === vintage }])
    .sort((a, b) => !a.key - !b.key || a.key - b.key), none);

  const grapes = (w) => (w.grapes ? grapesOf(w) : ['']);
  const grape = (name) => name || 'Cépage non renseigné';
  bars($('s-grapes'), group(grapes, grape, (name) => [null, { label: grape(name), test: (w) => grapes(w).includes(name) }])
    .sort((a, b) => !a.key - !b.key || mostFirst(a, b)), none);

  $('s-legend').hidden = colors.length < 2;
  $('s-legend').replaceChildren(...colors.map((c) => el('li', '', dot(c), COLORS[c])));
}

function bars(list, items, none) {
  const max = Math.max(...items.map((i) => i.value));
  list.replaceChildren(...items.map(({ name, value, segments, detail, onclick }) => {
    const bar = el('span', 'bar', ...segments.map(([color, n]) => {
      const part = dot(color);
      part.className = '';
      part.style.flexGrow = n;
      part.title = `${COLORS[color]} : ${plural(n, 'bouteille')}`;
      return part;
    }));
    bar.style.width = `${(value / max) * 100}%`;
    const content = [el('span', 'head', el('span', '', ...name), el('b', '', number.format(value))), bar, el('small', '', detail)];
    if (!onclick) return el('li', '', ...content);
    const btn = el('button', '', ...content);
    btn.type = 'button';
    btn.onclick = onclick;
    return el('li', '', btn);
  }));
  if (items.length === 0) list.append(el('li', 'note', none));
}
