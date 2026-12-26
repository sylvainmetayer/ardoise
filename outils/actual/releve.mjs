// Relève les opérations d'Actual Budget marquées #ardoise et les dépose dans la boîte à trier d'Ardoise.
// Rien ne devient une dépense tant que la personne ne l'a pas coché dans Ardoise. Réglages : README.md, à côté.
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import * as api from '@actual-app/api';

const TAG = /(^|\s)#ardoise(?![\p{L}\p{N}_-])/iu;
const MAX = 300; // opérations par envoi et caractères par texte, comme inbox.go

const text = s => [...(s ?? '').replace(/\s+/g, ' ').trim()].slice(0, MAX).join('');

/** Les sorties d'argent marquées, du budget ouvert, depuis un jour (AAAA-MM-JJ). */
export async function tagged(since) {
  const { data } = await api.aqlQuery(
    api.q('transactions')
      .filter({ date: { $gte: since }, notes: { $like: '%#ardoise%' } })
      .select(['id', 'date', 'amount', 'notes', 'parent_id', 'payee.name', 'imported_payee', 'category.name'])
      .options({ splits: 'all' }),
  );
  const rows = data.filter(t => TAG.test(t.notes));
  const ids = new Set(rows.map(t => t.id));
  return rows
    // Opération découpée marquée en entier : la mère porte le total, ses parts marquées compteraient deux fois.
    .filter(t => t.amount < 0 && !ids.has(t.parent_id))
    .map(t => ({
      id: t.id,
      what: text(t['payee.name'] || t.notes.replace(/#[\p{L}\p{N}_-]+/gu, '').trim() || t.imported_payee),
      date: t.date,
      amount: -t.amount / 100,
      category: text(t['category.name']),
    }));
}

/** Dépose les opérations dans Ardoise et rend combien sont nouvelles. */
export async function send(items, { url, token, project }) {
  let added = 0;
  for (let i = 0; i < items.length; i += MAX) {
    const res = await fetch(`${url.replace(/\/+$/, '')}/api/v1/projects/${encodeURIComponent(project)}/inbox`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ items: items.slice(i, i + MAX) }),
      redirect: 'error', // une page de connexion n'est pas Ardoise
      signal: AbortSignal.timeout(30_000),
    });
    if (!res.ok) throw new Error(`Ardoise a répondu ${res.status}`);
    added += (await res.json()).added;
  }
  return added;
}

async function main() {
  const need = name => process.env[name] || (() => { throw new Error(`réglage manquant : ${name}`); })();
  const to = { url: need('ARDOISE_URL'), token: need('ARDOISE_TOKEN'), project: need('ARDOISE_PROJECT') };
  const days = Number(process.env.ACTUAL_DAYS || 60);
  const dataDir = mkdtempSync(join(tmpdir(), 'actual-')); // le budget n'est jamais gardé
  try {
    await api.init({ dataDir, serverURL: need('ACTUAL_URL'), sessionToken: need('ACTUAL_API_KEY'), verbose: false });
    let items;
    try {
      await api.downloadBudget(need('ACTUAL_SYNC_ID'), { password: process.env.ACTUAL_ENCRYPTION_PASSWORD || undefined });
      items = await tagged(new Date(Date.now() - days * 86_400_000).toISOString().slice(0, 10));
    } finally {
      await api.shutdown();
    }
    console.log(`${items.length} opération(s) marquée(s), ${await send(items, to)} nouvelle(s)`);
  } finally {
    rmSync(dataDir, { recursive: true, force: true });
  }
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    await main();
    process.exit(0); // la bibliothèque d'Actual garde des minuteries ouvertes
  } catch (error) {
    console.error(`Relève impossible : ${error.message ?? error}`);
    process.exit(1);
  }
}
