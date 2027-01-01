import { Scanner, decodePhoto, loadDecoder } from './scanner.js';
import { renderStats } from './stats.js';
import { $, COLORS, GLASSES, OPINIONS, button, byName, dot, el, euros, fold, number, plural, sum } from './format.js';

const wines = new Map();
let loaded = false;
let color = ''; // filtre : une couleur, « empty » pour les vins épuisés, ou vide pour tout
let region = null; // filtre : une région, '' pour les vins sans région, ou null pour toutes
let only = null; // filtre venu des statistiques (millésime ou cépage) : { label, test }
const kept = new Set(); // vins vidés depuis la liste, laissés en place jusqu'au prochain filtre

/* ---------- Outils ---------- */

async function api(method, path, body) {
  const init = { method };
  if (body instanceof Blob) {
    init.body = body; // son type donne l'en-tête Content-Type
  } else if (body) {
    init.body = JSON.stringify(body);
    init.headers = { 'Content-Type': 'application/json' };
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch {
    throw new Error('Serveur injoignable, vérifiez la connexion.');
  }
  const data = await res.json().catch(() => null);
  if (!res.ok || data === null) {
    const msg = data?.error ?? `erreur ${res.status}`;
    throw new Error(msg[0].toUpperCase() + msg.slice(1));
  }
  $('offline').hidden = !res.headers.has('X-Offline');
  return data;
}

// Nombre entier, ou NaN.
const parseCount = (text) => (/^\d{1,6}$/.test(text.trim()) ? Number(text) : NaN);

// Nombre décimal écrit avec une virgule ou un point, 0 si vide, ou NaN.
const parseDecimal = (text) => {
  const s = text.replace(/[\s€]/g, '').replace(',', '.');
  return s === '' ? 0 : /^\d+(\.\d*)?$/.test(s) ? Number(s) : NaN;
};
const decimal = (n) => (n ? String(n).replace('.', ',') : '');
const priceText = (n) => (Number.isInteger(n ?? 0) ? decimal(n) : n.toFixed(2).replace('.', ','));

const fullName = (w) => (w.vintage ? `${w.name} ${w.vintage}` : w.name);
// La région n'est pas répétée si l'appellation porte le même nom.
const origin = (w) => [...new Set([w.appellation, w.region])].filter(Boolean).join(' · ');

const details = (w) => [w.price && euros(w.price), w.rating && `★\u00a0${decimal(w.rating)}`, w.alcohol && `${decimal(w.alcohol)}\u00a0% vol.`, OPINIONS[w.opinion]].filter(Boolean);

const photoURL = (w) => `/api/wines/${w.id}/photo?v=${w.photo}`;

// La photo du vin ou, à défaut, un verre de sa couleur.
function setThumb(thumb, w) {
  let img = thumb.querySelector('img');
  if (w.photo && !img) {
    img = el('img');
    img.alt = '';
    img.loading = 'lazy';
    img.onerror = () => img.remove(); // hors ligne : le verre réapparaît
    thumb.append(img);
  }
  if (!w.photo) img?.remove();
  else if (img.getAttribute('src') !== photoURL(w)) img.src = photoURL(w);
  thumb.dataset.color = w.color;
  thumb.querySelector('use').setAttribute('href', GLASSES[w.color] ?? '#i-glass');
}

let toastTimer;
// onUndo ajoute un bouton « Annuler » et laisse plus de temps pour le toucher.
function toast(message, bad = false, onUndo = null) {
  const box = $('toast');
  const hide = () => box.classList.remove('on');
  // Un <dialog> modal passe devant tout le reste : le message doit être dedans.
  (openDialogs.at(-1) ?? document.body).append(box);
  box.replaceChildren(el('span', '', message));
  if (onUndo) box.append(button('Annuler', () => { hide(); onUndo(); }));
  box.classList.toggle('bad', bad);
  box.offsetWidth; // redémarre la transition après le déplacement
  box.classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(hide, onUndo ? 6000 : bad ? 4500 : 2500);
}

const openDialogs = [];
// Ouvre un panneau et attend sa fermeture (bouton, Échap ou geste retour).
function show(dialog) {
  dialog.showModal();
  dialog.scrollTop = 0;
  openDialogs.push(dialog);
  return new Promise((resolve) => dialog.addEventListener('close', () => {
    openDialogs.splice(openDialogs.indexOf(dialog), 1);
    if (dialog.contains($('toast'))) (openDialogs.at(-1) ?? document.body).append($('toast'));
    resolve();
  }, { once: true }));
}

for (const btn of document.querySelectorAll('[data-close]')) {
  btn.onclick = () => btn.closest('dialog').close();
}
for (const sheet of document.querySelectorAll('.sheet')) {
  sheet.addEventListener('click', (e) => { // toucher à côté du panneau le ferme
    if (e.target !== sheet) return;
    const box = sheet.getBoundingClientRect();
    if (e.clientY < box.top || e.clientY > box.bottom || e.clientX < box.left || e.clientX > box.right) sheet.close();
  });
}

/* ---------- Liste ---------- */

const rows = new Map();

function makeRow(id) {
  const row = $('row').content.firstElementChild.cloneNode(true);
  row.querySelector('.open').onclick = () => openWine(wines.get(id));
  for (const [cls, delta] of [['.minus', -1], ['.plus', 1]]) {
    row.querySelector(cls).onclick = () => {
      kept.add(id);
      move(id, delta).then(announce).catch((err) => toast(err.message, true));
    };
  }
  return row;
}

function fillRow(row, w) {
  row.classList.toggle('none', w.quantity === 0);
  setThumb(row.querySelector('.thumb'), w);
  row.querySelector('.name').replaceChildren(w.name, ...(w.vintage ? [' ', el('span', 'vintage', String(w.vintage))] : []));
  row.querySelector('.meta').textContent = origin(w) || COLORS[w.color];
  row.querySelector('.extra').textContent = details(w).join(' · ');
  row.querySelector('.qty').textContent = number.format(w.quantity);
  row.querySelector('.qty').ariaLabel = plural(w.quantity, 'bouteille');
  row.querySelector('.minus').disabled = w.quantity === 0;
  row.querySelector('.minus').ariaLabel = `Sortir une bouteille de ${fullName(w)}`;
  row.querySelector('.plus').ariaLabel = `Entrer une bouteille de ${fullName(w)}`;
}

function render() {
  const all = [...wines.values()];
  const inScope = all.filter((w) => (color === 'empty' ? w.quantity === 0 : w.quantity > 0 || kept.has(w.id)));
  renderChips(inScope);
  const words = fold($('search').value).split(' ').filter(Boolean);
  const visible = inScope
    .filter((w) => (!COLORS[color] || w.color === color) && (region === null || w.region === region) && (!only || only.test(w)))
    .filter((w) => { const text = fold(`${fullName(w)} ${origin(w)} ${COLORS[w.color]} ${w.barcode} ${w.grapes ?? ''} ${w.comment ?? ''}`); return words.every((word) => text.includes(word)); })
    .sort((a, b) => byName.compare(a.name, b.name) || a.vintage - b.vintage || a.id - b.id);

  const nodes = visible.map((w) => {
    if (!rows.has(w.id)) rows.set(w.id, makeRow(w.id));
    fillRow(rows.get(w.id), w);
    return rows.get(w.id);
  });
  // Ne pas réinsérer des lignes identiques : cela ferait perdre le focus.
  const list = $('list');
  if (nodes.length !== list.children.length || nodes.some((n, i) => n !== list.children[i])) list.replaceChildren(...nodes);

  $('summary').hidden = visible.length === 0;
  $('summary').textContent = color === 'empty' ? plural(visible.length, 'vin')
    : `${plural(sum(visible, (w) => w.quantity), 'bouteille')} · ${plural(visible.length, 'vin')}`;

  const [title, text] = $('empty').children;
  $('empty').hidden = !loaded || visible.length > 0;
  if (wines.size === 0) {
    title.textContent = 'La cave est vide';
    text.textContent = 'Touchez Entrée pour scanner une première bouteille, ou Nouveau pour la saisir.';
  } else if (color === 'empty' && inScope.length === 0) {
    title.textContent = 'Rien d’épuisé';
    text.textContent = 'Il reste au moins une bouteille de chaque vin.';
  } else {
    title.textContent = 'Aucun vin trouvé';
    text.textContent = 'Essayez un autre mot ou un autre filtre.';
  }
}

function renderChips(inScope) {
  chips($('colors'), [['', 'Tout'], ...Object.entries(COLORS), ['empty', 'Épuisés']], color, (value) => setFilter(value, region));
  const used = [...new Set(inScope.map((w) => w.region))].sort((a, b) => !a - !b || byName.compare(a, b));
  if (!used.includes(region)) region = null;
  $('regions').hidden = used.length < 2;
  chips($('regions'), [[null, 'Partout'], ...used.map((r) => [r, r || 'Sans région'])], region, (value) => setFilter(color, value));
  $('only').hidden = !only;
  $('only').textContent = only ? `${only.label} ✕` : '';
  $('only').ariaLabel = only ? `Retirer le filtre ${only.label}` : '';
}

function chips(box, options, selected, choose) {
  // Ne pas recréer les mêmes boutons : cela ferait perdre le focus.
  const key = JSON.stringify(options);
  if (box.dataset.key !== key) {
    box.dataset.key = key;
    box.replaceChildren(...options.map(([value, label]) => button(label, () => box.choose(value))));
  }
  box.choose = choose;
  options.forEach(([value], i) => { box.children[i].ariaPressed = String(value === selected); });
}

function setFilter(newColor, newRegion) {
  color = newColor;
  region = newRegion;
  kept.clear();
  render();
}

$('only').onclick = () => { only = null; kept.clear(); render(); };

function remember(w) {
  wines.set(w.id, w);
  render();
  return w;
}

async function load() {
  try {
    const list = await api('GET', '/api/wines');
    wines.clear();
    for (const w of list) wines.set(w.id, w);
    loaded = true;
    render();
  } catch (err) {
    toast(err.message, true);
  }
}

// Les mouvements partent un par un, pour qu'une rafale de touches affiche
// toujours la quantité la plus récente.
let queue = Promise.resolve();
function enqueue(request) {
  const sent = queue.then(request);
  queue = sent.catch(() => {});
  return sent;
}

function move(id, delta) {
  return enqueue(async () => {
    const { wine, movement } = await api('POST', `/api/wines/${id}/movements`, { delta });
    return { w: remember(wine), delta, movement };
  });
}

function announce({ w, delta, movement }) {
  toast(`${fullName(w)} : ${delta > 0 ? '+' : '−'}${number.format(Math.abs(delta))}, ${number.format(w.quantity)} en cave`, false, async () => {
    try {
      await enqueue(async () => remember(await api('DELETE', `/api/wines/${w.id}/movements/${movement}`)));
      toast('Mouvement annulé');
    } catch (err) {
      toast(err.message, true);
    }
  });
}

$('search').oninput = () => { kept.clear(); render(); };
$('new').onclick = () => openEditor({});
$('scan-in').onclick = () => openScanner('in');
$('scan-out').onclick = () => openScanner('out');
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState !== 'visible') return;
  load(); // modifié depuis un autre téléphone ?
  if (location.hash === '#stats') loadStats();
});

/* ---------- Vues ---------- */

let scope = 'stock';
let stats = [];

async function loadStats() {
  try {
    stats = await api('GET', '/api/stats');
    renderStats(stats, scope, openFilter);
  } catch (err) {
    toast(err.message, true);
  }
}

function openFilter(newColor, newRegion, newOnly = null) {
  $('search').value = '';
  only = newOnly;
  setFilter(newColor, newRegion);
  location.hash = '#cave';
}

for (const btn of $('s-scope').children) {
  btn.onclick = () => {
    scope = btn.dataset.scope;
    for (const b of $('s-scope').children) b.ariaPressed = String(b === btn);
    renderStats(stats, scope, openFilter);
  };
}

function showView() {
  const shown = location.hash === '#stats' ? '#stats' : '#cave';
  $('view-cave').hidden = shown !== '#cave';
  $('view-stats').hidden = shown !== '#stats';
  for (const a of document.querySelectorAll('.tabs a')) a.ariaCurrent = a.hash === shown ? 'page' : null;
  scrollTo(0, 0);
  if (shown === '#stats') loadStats();
}
addEventListener('hashchange', showView);

/* ---------- Fiche ---------- */

let current; // vin affiché

function fillWine() {
  $('w-name').textContent = fullName(current);
  $('w-facts').textContent = [COLORS[current.color], origin(current), current.grapes, ...details(current)].filter(Boolean).join(' · ');
  $('w-comment').textContent = current.comment ?? '';
  $('w-comment').hidden = !current.comment;
  $('w-qty').textContent = plural(current.quantity, 'bouteille');
  setThumb($('w-thumb'), current);
  $('w-thumb').disabled = !current.photo;
  fillAmount();
}

function fillAmount() {
  const n = parseCount($('w-amount').value);
  const label = n > 0 ? ` ${number.format(n)}` : '';
  $('w-in').textContent = `Entrer${label}`;
  $('w-out').textContent = `Sortir${label}`;
  $('w-out').disabled = current.quantity === 0;
}

// mode 'in' ou 'out' : un seul bouton, celui du geste en cours.
function openWine(w, mode) {
  current = w;
  $('w-amount').value = '1';
  $('w-error').textContent = '';
  $('w-in').hidden = mode === 'out';
  $('w-out').hidden = mode === 'in';
  $('w-sibling').hidden = mode === 'out';
  fillWine();
  const closed = show($('wine'));
  // Sans cela le premier bouton (Fermer) prendrait le focus.
  (mode === 'out' ? $('w-out') : $('w-in')).focus({ preventScroll: true });
  return closed;
}

$('w-thumb').onclick = () => {
  $('photo-full').src = photoURL(current);
  $('photo-full').alt = `Étiquette de ${fullName(current)}`;
  show($('photo'));
};
$('photo').onclick = () => $('photo').close();

async function submitMove(sign) {
  const n = parseCount($('w-amount').value);
  if (!(n > 0)) {
    $('w-error').textContent = 'Indiquez un nombre de bouteilles.';
    return;
  }
  $('w-in').disabled = $('w-out').disabled = true;
  $('w-error').textContent = '';
  try {
    const done = await move(current.id, sign * n);
    $('wine').close();
    announce(done);
  } catch (err) {
    $('w-error').textContent = err.message;
  } finally {
    $('w-in').disabled = false;
    fillAmount();
  }
}

function bump(delta) {
  $('w-amount').value = String(Math.max(1, (parseCount($('w-amount').value) || 0) + delta));
  fillAmount();
}

$('w-less').onclick = () => bump(-1);
$('w-more').onclick = () => bump(1);
$('w-amount').oninput = fillAmount;
$('w-amount').onfocus = (e) => e.target.select();
$('w-in').onclick = () => submitMove(1);
$('w-out').onclick = () => submitMove(-1);
$('w-sibling').onclick = async () => { if (await openEditor(sibling(current))) $('wine').close(); };
$('w-edit').onclick = async () => {
  await openEditor(current);
  if (!wines.has(current.id)) return $('wine').close(); // supprimé
  current = wines.get(current.id);
  fillWine();
};

/* ---------- Création / modification ---------- */

// Le même vin d'une autre année : le prix, la note, l'avis, le commentaire, le
// degré et l'étiquette changent avec le millésime.
const sibling = ({ id, vintage, quantity, price, rating, opinion, comment, alcohol, photo, ...w }) => w;

let editing; // vin modifié, ou null pour une création
let saved; // vin enregistré avant la fermeture du panneau
let newPhoto; // Blob à envoyer, null pour retirer la photo, undefined pour ne rien changer
const appellations = new Map(); // nom simplifié → [appellation, région]
const regions = new Set();

fetch('/appellations.json').then((res) => res.json()).then((data) => {
  for (const [name, list] of Object.entries(data)) {
    regions.add(name);
    for (const a of list) appellations.set(fold(a), [a, name]);
  }
}).catch(() => { /* on peut toujours écrire le nom à la main */ });

function radioLabel(name, value, ...label) {
  const radio = el('input');
  radio.type = 'radio';
  radio.name = name;
  radio.value = value;
  return el('label', '', radio, ...label);
}
$('e-colors').append(...Object.entries(COLORS).map(([value, label]) => radioLabel('color', value, dot(value), label)));
$('e-opinion').append(...[1, -1, 0].map((value) => radioLabel('opinion', value, OPINIONS[value] ?? 'Sans avis')));

const options = (names) => [...new Set(names)].filter(Boolean).sort(byName.compare).map((name) => new Option(name, name));
const knownRegions = () => [...regions, ...[...wines.values()].map((w) => w.region)];

// w peut n'avoir que quelques champs ; sans id, c'est un nouveau vin.
async function openEditor(w) {
  editing = w.id ? w : null;
  saved = undefined;
  $('e-title').textContent = editing ? 'Modifier la fiche' : 'Nouveau vin';
  $('e-name').value = w.name ?? '';
  for (const radio of $('e-form').elements.color) radio.checked = radio.value === w.color;
  $('e-vintage').value = w.vintage || '';
  $('e-quantity').value = String(w.quantity ?? 1);
  $('e-price').value = priceText(w.price);
  $('e-rating').value = decimal(w.rating);
  $('e-alcohol').value = decimal(w.alcohol);
  $('e-grapes').value = w.grapes ?? '';
  newPhoto = undefined;
  showPhoto(w.photo ? photoURL(w) : '');
  $('e-notes').textContent = '';
  $('e-form').elements.opinion.value = String(w.opinion ?? 0);
  $('e-comment').value = w.comment ?? '';
  $('e-appellation').value = w.appellation ?? '';
  $('e-region').value = w.region ?? '';
  $('e-barcode').value = w.barcode ?? '';
  $('e-appellations').replaceChildren(...options([...[...appellations.values()].map(([name]) => name), ...[...wines.values()].map((x) => x.appellation)]));
  $('e-regions').replaceChildren(...options(knownRegions()));
  $('e-error').textContent = '';
  $('e-delete').hidden = !editing;
  const closed = show($('editor'));
  if (!editing) $(w.name ? 'e-vintage' : 'e-name').focus(); // après un scan, il ne manque souvent que l'année
  await closed;
  return saved;
}

function showPhoto(src) {
  const img = $('e-photo-img');
  if (img.src.startsWith('blob:')) URL.revokeObjectURL(img.src);
  if (src) img.src = src;
  else img.removeAttribute('src');
  img.hidden = $('e-photo-remove').hidden = !src;
  $('e-photo-label').textContent = src ? 'Changer la photo' : 'Ajouter une photo';
}

// Une photo de téléphone pèse plusieurs Mo : 1000 pixels suffisent pour lire une
// étiquette. Le passage par un canvas retire aussi la position GPS.
async function shrink(file) {
  const bitmap = await createImageBitmap(file);
  const scale = Math.min(1, 1000 / Math.max(bitmap.width, bitmap.height));
  const canvas = el('canvas');
  canvas.width = Math.round(bitmap.width * scale);
  canvas.height = Math.round(bitmap.height * scale);
  canvas.getContext('2d').drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  bitmap.close();
  const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', .82));
  if (!blob) throw new Error('image vide');
  return blob;
}

$('e-photo').onchange = async (e) => {
  const [file] = e.target.files;
  e.target.value = '';
  if (!file) return;
  try {
    newPhoto = await shrink(file);
    showPhoto(URL.createObjectURL(newPhoto));
  } catch {
    $('e-error').textContent = 'Cette photo est illisible, essayez-en une autre.';
  }
};
$('e-photo-remove').onclick = () => { newPhoto = null; showPhoto(''); };

// Ne remplit que les champs vides, et dit toujours d'où viennent les valeurs.
$('e-quote').onclick = async () => {
  const query = new URLSearchParams({ name: $('e-name').value, color: $('e-form').elements.color.value, vintage: $('e-vintage').value.trim(), barcode: $('e-barcode').value });
  $('e-quote').disabled = true;
  $('e-notes').textContent = 'Recherche…';
  try {
    const { price, rating, notes } = await api('GET', `/api/quote?${query}`);
    if (price && !$('e-price').value.trim()) $('e-price').value = priceText(price);
    if (rating && !$('e-rating').value.trim()) $('e-rating').value = decimal(rating);
    if (!price && !rating) notes.unshift('Rien trouvé pour ce vin. Vous pouvez saisir le prix et la note.');
    $('e-notes').textContent = notes.join('\n');
  } catch (err) {
    $('e-notes').textContent = err.message;
  } finally {
    $('e-quote').disabled = false;
  }
};

// « cotes de provence » devient « Côtes de Provence », et donne la région.
$('e-appellation').onchange = () => {
  const known = appellations.get(fold($('e-appellation').value));
  if (known) [$('e-appellation').value, $('e-region').value] = known;
};

// « bourgogne » devient « Bourgogne » : une seule ligne dans les statistiques.
$('e-region').onchange = () => {
  const wanted = fold($('e-region').value);
  $('e-region').value = knownRegions().find((name) => fold(name) === wanted) ?? $('e-region').value;
};

$('e-scan').onclick = async () => {
  const code = await openScanner('pick');
  if (code) $('e-barcode').value = code;
};

$('e-form').onsubmit = async (e) => {
  e.preventDefault();
  const fail = (field, message) => { $('e-error').textContent = message; field.focus(); };
  const form = e.target.elements;
  if (!$('e-name').value.trim()) return fail($('e-name'), 'Donnez un nom au vin.');
  if (!form.color.value) return fail(form.color[0], 'Choisissez la catégorie.');
  const vintage = $('e-vintage').value.trim();
  if (vintage && !/^\d{4}$/.test(vintage)) return fail($('e-vintage'), 'Indiquez l’année sur quatre chiffres, par exemple 2019.');
  const quantity = parseCount($('e-quantity').value);
  if (Number.isNaN(quantity)) return fail($('e-quantity'), 'Indiquez le nombre de bouteilles.');
  const price = parseDecimal($('e-price').value);
  if (Number.isNaN(price)) return fail($('e-price'), 'Indiquez le prix en euros, par exemple 12,50.');
  const rating = parseDecimal($('e-rating').value);
  if (!(rating <= 5)) return fail($('e-rating'), 'Indiquez une note de 0 à 5, par exemple 3,8.');
  const alcohol = parseDecimal($('e-alcohol').value.replace('%', ''));
  if (!(alcohol <= 100)) return fail($('e-alcohol'), 'Indiquez le degré d’alcool, par exemple 12,5.');

  const body = {
    name: $('e-name').value,
    color: form.color.value,
    vintage: Number(vintage),
    appellation: $('e-appellation').value,
    region: $('e-region').value,
    barcode: $('e-barcode').value,
    price,
    rating,
    alcohol,
    grapes: $('e-grapes').value,
    opinion: Number(form.opinion.value),
    comment: $('e-comment').value,
  };
  // Envoyé seulement s'il a été corrigé, pour ne pas écraser un mouvement fait
  // entre-temps depuis un autre téléphone.
  if (quantity !== editing?.quantity) body.quantity = quantity;

  $('e-save').disabled = true;
  $('e-error').textContent = '';
  try {
    saved = remember(await (editing ? api('PATCH', `/api/wines/${editing.id}`, body) : api('POST', '/api/wines', body)));
    // Si l'envoi de la photo échoue, « Enregistrer » ne doit pas créer le vin deux fois.
    editing = saved;
    if (newPhoto) saved = remember(await api('PUT', `/api/wines/${saved.id}/photo`, newPhoto));
    else if (newPhoto === null && saved.photo) saved = remember(await api('DELETE', `/api/wines/${saved.id}/photo`));
    $('editor').close();
    toast(`${fullName(saved)} : ${plural(saved.quantity, 'bouteille')} en cave`);
  } catch (err) {
    $('e-error').textContent = err.message;
  } finally {
    $('e-save').disabled = false;
  }
};

$('e-delete').onclick = async () => {
  if (!confirm(`Supprimer « ${fullName(editing)} » ? Ses sorties disparaîtront aussi des statistiques.`)) return;
  try {
    await api('DELETE', `/api/wines/${editing.id}`);
    wines.delete(editing.id);
    rows.delete(editing.id);
    render();
    $('editor').close();
    toast(`${fullName(editing)} supprimé`);
  } catch (err) {
    $('e-error').textContent = err.message;
  }
};

/* ---------- Scanner ---------- */

const scanner = new Scanner($('video'), onCode);
let scanMode; // 'in', 'out', ou 'pick' pour remplir le champ code-barres
let picked;
let unknown; // vin inconnu proposé à l'ajout
let idleStatus = ''; // message entre deux scans : consigne, ou raison de l'absence de caméra

function scanStatus(text) { $('scan-status').textContent = text; }

function setScanMode(mode) {
  scanMode = mode;
  $('scan-mode').hidden = mode === 'pick';
  for (const b of $('scan-mode').children) b.ariaPressed = String(b.dataset.mode === mode);
}

function readyToScan(status = idleStatus) {
  unknown = null;
  $('scan-add').hidden = true;
  scanStatus(status);
  scanner.resume();
}

async function startCamera() {
  $('scanner').classList.remove('no-camera');
  $('scan-photo').hidden = true;
  $('torch').hidden = true;
  $('torch').ariaPressed = 'false';
  scanStatus('Ouverture de la caméra…');
  try {
    await scanner.start();
    if (!$('scanner').open) return;
    $('torch').hidden = !scanner.hasTorch;
    idleStatus = 'Placez le code-barres dans le cadre';
    readyToScan();
  } catch (err) {
    scanner.stop();
    $('scanner').classList.add('no-camera');
    $('scan-photo').hidden = false;
    scanStatus(idleStatus = err.message);
  }
}

async function openScanner(mode) {
  setScanMode(mode);
  picked = '';
  unknown = null;
  $('scan-add').hidden = true;
  $('scan-manual').reset();
  const closed = show($('scanner'));
  $('scan-close').focus();
  startCamera();
  await closed;
  scanner.stop();
  return picked;
}

async function onCode(code) {
  scanner.pause();
  navigator.vibrate?.(60);
  if (scanMode === 'pick') {
    picked = code;
    $('scanner').close();
    return;
  }
  $('scan-add').hidden = true;
  scanStatus(`Recherche de ${code}…`);
  let found;
  try {
    found = await api('GET', `/api/barcodes/${encodeURIComponent(code)}`);
  } catch (err) {
    readyToScan();
    toast(err.message, true);
    return;
  }
  if (!$('scanner').open) return;
  const known = found.wines.map(remember);
  const mode = scanMode;
  if (known.length === 0) {
    if (mode === 'in') await addUnknown(found);
    else {
      readyToScan(`${found.suggestion?.name ?? found.barcode} n’est pas dans votre cave.`);
      unknown = found;
      $('scan-add').hidden = false;
      return;
    }
  } else {
    const list = mode === 'in' ? known : known.filter((w) => w.quantity);
    if (list.length === 0) return readyToScan(`${known[0].name} : plus aucune bouteille en cave.`);
    const w = list.length === 1 ? list[0] : await choose(list, mode);
    if (w?.id) await openWine(w, mode);
    else if (w) await openEditor(w);
  }
  readyToScan();
}

// Un code-barres sert souvent à plusieurs millésimes : c'est à l'utilisateur de
// dire lequel. Renvoie undefined s'il ferme le panneau.
async function choose(list, mode) {
  let choice;
  const pick = (w) => () => { choice = w; $('chooser').close(); };
  $('c-list').replaceChildren(...list.map((w) => {
    const btn = button('', pick(w));
    btn.append(el('span', '', w.name, ' ', el('b', '', w.vintage ? String(w.vintage) : 'sans millésime')),
      el('small', '', `${number.format(w.quantity)} en cave`));
    return el('li', '', btn);
  }));
  $('c-sibling').hidden = mode === 'out';
  $('c-sibling').onclick = pick(sibling(list.at(-1)));
  await show($('chooser'));
  return choice;
}

function addUnknown({ barcode, suggestion }) {
  const closed = openEditor({ barcode, ...suggestion });
  $('e-quote').click(); // le code-barres suffit souvent à trouver le prix
  return closed;
}

$('scan-close').onclick = () => $('scanner').close();
$('scan-mode').onclick = (e) => {
  const btn = e.target.closest('button');
  if (!btn) return;
  setScanMode(btn.dataset.mode);
  readyToScan();
};
$('scan-add').onclick = async () => {
  scanner.pause();
  await addUnknown(unknown);
  readyToScan();
};
$('scan-manual').onsubmit = (e) => {
  e.preventDefault();
  const code = e.target.elements.code.value.trim();
  if (!code) return;
  document.activeElement.blur(); // referme le clavier
  e.target.reset();
  onCode(code);
};
$('scan-photo').onchange = async (e) => {
  const [file] = e.target.files;
  e.target.value = '';
  if (!file) return;
  scanStatus('Lecture de la photo…');
  let code = '';
  try { code = await decodePhoto(file); } catch { /* traité comme une photo sans code */ }
  if (code) onCode(code);
  else scanStatus('Aucun code-barres trouvé. Reprenez la photo de plus près, bien à plat.');
};
$('torch').onclick = async () => {
  const on = $('torch').ariaPressed !== 'true';
  try {
    await scanner.setTorch(on);
    $('torch').ariaPressed = String(on);
  } catch {
    $('torch').hidden = true;
  }
};
// Le système coupe la caméra quand l'application passe en arrière-plan.
document.addEventListener('visibilitychange', () => {
  if (openDialogs.at(-1) !== $('scanner') || $('scanner').classList.contains('no-camera')) return;
  if (document.visibilityState === 'visible') startCamera();
  else scanner.stop();
});

/* ---------- Démarrage ---------- */

load();
showView();
navigator.serviceWorker?.register('/sw.js').catch((err) => console.warn('Service worker :', err));
// Précharge le décodeur pour que le premier scan soit immédiat.
addEventListener('load', () => setTimeout(() => loadDecoder().catch(() => {}), 1500));
