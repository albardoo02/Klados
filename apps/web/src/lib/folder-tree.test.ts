import test from 'node:test';
import assert from 'node:assert/strict';
import {
  baseNameOfSlug,
  buildPageTree,
  flattenPageTree,
  folderOfSlug,
  joinSlug,
  listFolders,
} from './folder-tree.ts';

const pages = [
  { slug: 'index', title: 'Home' },
  { slug: 'Skills/hoge', title: 'Hoge' },
  { slug: 'Skills', title: 'スキル一覧' },
  { slug: 'Mobs/Boss/fuga', title: 'Fuga' },
  { slug: 'flat', title: 'Flat' },
];

test('slug helpers', () => {
  assert.equal(folderOfSlug('a/b/c'), 'a/b');
  assert.equal(folderOfSlug('c'), '');
  assert.equal(baseNameOfSlug('a/b/c'), 'c');
  assert.equal(joinSlug('a/b', 'c'), 'a/b/c');
  assert.equal(joinSlug('', 'c'), 'c');
  assert.equal(joinSlug('a/', '/c'), 'a/c');
});

test('buildPageTree nests by slug and keeps first-seen order', () => {
  const tree = buildPageTree(pages);
  assert.deepEqual(tree.map((n) => n.path), ['index', 'Skills', 'Mobs', 'flat']);
  const skills = tree[1];
  assert.equal(skills.page?.title, 'スキル一覧');
  assert.deepEqual(skills.children.map((n) => n.path), ['Skills/hoge']);
  const mobs = tree[2];
  assert.equal(mobs.page, undefined);
  assert.equal(mobs.children[0].children[0].page?.title, 'Fuga');
});

test('existing flat sites produce a flat tree', () => {
  const tree = buildPageTree([{ slug: 'a', title: 'A' }, { slug: 'b', title: 'B' }]);
  assert.equal(tree.length, 2);
  assert.ok(tree.every((n) => n.children.length === 0));
});

test('listFolders includes intermediate folders', () => {
  assert.deepEqual(listFolders(pages), ['Mobs', 'Mobs/Boss', 'Skills']);
});

test('flattenPageTree emits folder rows with depth and honours collapse', () => {
  const rows = flattenPageTree(pages).map((r) =>
    r.kind === 'folder' ? `F${r.depth}:${r.path}(${r.pageCount})` : `P${r.depth}:${r.page.slug}`
  );
  assert.deepEqual(rows, [
    'P0:index',
    'F0:Skills(2)',
    'P1:Skills',
    'P1:Skills/hoge',
    'F0:Mobs(1)',
    'F1:Mobs/Boss(1)',
    'P2:Mobs/Boss/fuga',
    'P0:flat',
  ]);
  const collapsed = flattenPageTree(pages, new Set(['Mobs'])).map((r) =>
    r.kind === 'folder' ? r.path : r.page.slug
  );
  assert.ok(collapsed.includes('Mobs'));
  assert.ok(!collapsed.includes('Mobs/Boss'));
});
