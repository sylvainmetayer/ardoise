import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, test } from 'node:test';
import * as api from '@actual-app/api';
import { send, tagged } from './releve.mjs';

const dataDir = mkdtempSync(join(tmpdir(), 'actual-essai-'));

before(async () => {
  await api.init({ dataDir, verbose: false }); // sans serveur : un budget local, inventé
  await api.runImport('Essai', async () => {
    const account = await api.createAccount({ name: 'Courant' });
    const group = await api.createCategoryGroup({ name: 'Vie' });
    const category = await api.createCategory({ name: 'Courses', group_id: group });
    await api.addTransactions(account, [
      { date: '2026-12-20', amount: -4250, payee_name: 'Biocoop', category, notes: 'marché #ardoise' },
      { date: '2026-12-21', amount: -100, payee_name: 'Autre mot', notes: '#ardoises #ardoise-2' },
      { date: '2026-12-21', amount: 900, payee_name: 'Remboursement', notes: '#ardoise' },
      { date: '2026-10-01', amount: -500, payee_name: 'Trop vieux', notes: '#ardoise' },
      { date: '2026-12-22', amount: -3000, payee_name: 'Partie', subtransactions: [
        { amount: -1000, notes: '#Ardoise fromage' }, { amount: -2000, notes: 'pour moi' }] },
      { date: '2026-12-23', amount: -5000, payee_name: 'Entière', notes: '#ardoise', subtransactions: [
        { amount: -2000, notes: '#ardoise' }, { amount: -3000 }] },
      { date: '2026-12-24', amount: -700, notes: '#ardoise  boulangerie' },
      { date: '2026-12-25', amount: -300, imported_payee: 'CB METRO', notes: '#ardoise #courses' },
    ]);
  });
});

after(async () => {
  await api.shutdown();
  rmSync(dataDir, { recursive: true, force: true });
  setTimeout(() => process.exit(), 500).unref();
});

test('seules les sorties marquées et récentes sont relevées, une fois chacune', async () => {
  const rows = (await tagged('2026-11-01')).sort((a, b) => a.date.localeCompare(b.date));
  assert.deepEqual(rows.map(r => [r.what, r.date, r.amount, r.category]), [
    ['Biocoop', '2026-12-20', 42.5, 'Courses'],
    ['Partie', '2026-12-22', 10, ''],
    ['Entière', '2026-12-23', 50, ''],
    ['boulangerie', '2026-12-24', 7, ''],
    ['CB METRO', '2026-12-25', 3, ''],
  ]);
  assert.equal(new Set(rows.map(r => r.id)).size, 5);
});

test('le dépôt part par paquets, avec le jeton, et une erreur se voit', async () => {
  const seen = [];
  let status = 200;
  const server = createServer(async (req, res) => {
    const body = JSON.parse(Buffer.concat(await req.toArray()).toString());
    seen.push([req.method, req.url, req.headers.authorization, body.items.length]);
    res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify({ added: body.items.length }));
  });
  await new Promise(done => server.listen(0, '127.0.0.1', done));
  const to = { url: `http://127.0.0.1:${server.address().port}/`, token: 't', project: 'à nous' };
  assert.equal(await send(Array(301).fill({ id: 'x' }), to), 301);
  assert.equal(await send([], to), 0);
  const path = '/api/v1/projects/%C3%A0%20nous/inbox';
  assert.deepEqual(seen, [['POST', path, 'Bearer t', 300], ['POST', path, 'Bearer t', 1]]);
  status = 401;
  await assert.rejects(send([{ id: 'x' }], to), /401/);
  server.close();
});
