import test from 'node:test';
import assert from 'node:assert/strict';
import {
  docPathToSlug,
  isRelativeRef,
  maskCode,
  remarkGitHubAlerts,
  resolveDocLink,
  resolveRelativePath,
  resolveRepoAssetUrl,
} from './markdown-compat.ts';

test('maskCode hides fenced and inline code and restores it exactly', () => {
  const src = [
    'before `[[a]] ==b==` after [[c]]',
    '',
    '```js',
    'x = [[1, 2]] == y',
    '```',
    '',
    '~~~',
    '==tilde==',
    '~~~',
    '``double ` tick`` ==d==',
    'trailing',
  ].join('\n');
  const { masked, restore } = maskCode(src);
  for (const hidden of ['[[a]]', '==b==', '[[1, 2]]', '==tilde==', 'double']) {
    assert.ok(!masked.includes(hidden), hidden);
  }
  assert.ok(masked.includes('[[c]]'));
  assert.ok(masked.includes('==d=='));
  assert.equal(restore(masked), src);
});

test('maskCode treats an unclosed fence as code to the end', () => {
  const src = 'a\n```\n[[b]]\nmore';
  const { masked, restore } = maskCode(src);
  assert.ok(!masked.includes('[[b]]'));
  assert.equal(restore(masked), src);
});

test('maskCode leaves unmatched backticks alone', () => {
  const src = 'a ` b [[c]]\n\nnext ` para';
  const { masked } = maskCode(src);
  assert.ok(masked.includes('[[c]]'));
});

test('resolveRelativePath behaves like a file system and stays inside the root', () => {
  assert.equal(resolveRelativePath('Skills/hoge.md', 'fuga.md'), 'Skills/fuga.md');
  assert.equal(resolveRelativePath('Skills/hoge.md', './fuga.md'), 'Skills/fuga.md');
  assert.equal(resolveRelativePath('Skills/hoge.md', '../Mobs/fuga.md'), 'Mobs/fuga.md');
  assert.equal(resolveRelativePath('a.md', '../../../etc/passwd'), 'etc/passwd');
  assert.equal(resolveRelativePath('a/b.md', 'My%20Page.md'), 'a/My Page.md');
});

test('docPathToSlug matches the API rules', () => {
  assert.equal(docPathToSlug('Skills/hoge.md'), 'Skills/hoge');
  assert.equal(docPathToSlug('Skills/README.md'), 'Skills');
  assert.equal(docPathToSlug('README.md'), '');
  assert.equal(docPathToSlug('a b/My Page.MD'), 'a-b/My-Page');
  assert.equal(docPathToSlug('Skills'), 'Skills');
});

test('resolveDocLink keeps legacy behaviour without a doc path', () => {
  assert.equal(resolveDocLink(undefined, './02-env.md'), '02-env');
  assert.equal(resolveDocLink(undefined, 'page-slug'), 'page-slug');
  assert.equal(resolveDocLink('Skills/hoge.md', 'fuga.md'), 'Skills/fuga');
  assert.equal(resolveDocLink('Skills/README.md', '../README.md'), '');
  assert.equal(resolveDocLink('Skills/hoge', '../Mobs/'), 'Mobs');
});

test('isRelativeRef rejects schemes and absolute paths', () => {
  for (const ref of ['https://a/b.png', '//a/b.png', '/x.png', 'media:123', 'data:image/png;base64,x', 'www.a.com', '#x', 'javascript:alert(1)']) {
    assert.equal(isRelativeRef(ref), false, ref);
  }
  for (const ref of ['a.png', './a.png', '../a.png', 'images/a b.png']) {
    assert.equal(isRelativeRef(ref), true, ref);
  }
});

test('resolveRepoAssetUrl builds encoded URLs with token', () => {
  assert.equal(
    resolveRepoAssetUrl('Skills/hoge.md', 'wiki', '../images/火 球.png#width=300'),
    `/v1/public/assets/wiki/images/${encodeURIComponent('火 球.png')}`
  );
  assert.equal(
    resolveRepoAssetUrl('a.md', 'wiki', 'b.png', 'tok.en'),
    '/v1/public/assets/wiki/b.png?t=tok.en'
  );
  assert.equal(resolveRepoAssetUrl('a.md', 'wiki', 'https://x/b.png'), null);
  assert.equal(resolveRepoAssetUrl('a.md', 'wiki', 'media:123'), null);
  assert.equal(resolveRepoAssetUrl('a.md', 'wiki', 'doc.pdf'), null);
});

test('remarkGitHubAlerts converts the marker into a data attribute', () => {
  const tree = {
    type: 'root',
    children: [
      {
        type: 'blockquote',
        children: [{ type: 'paragraph', children: [{ type: 'text', value: '[!NOTE]\nhello' }] }],
      },
      {
        type: 'blockquote',
        children: [{ type: 'paragraph', children: [{ type: 'text', value: 'plain [!NOTE]' }] }],
      },
    ],
  } as any;
  remarkGitHubAlerts()(tree);
  assert.equal(tree.children[0].data.hProperties['data-alert'], 'note');
  assert.equal(tree.children[0].children[0].children[0].value, 'hello');
  assert.equal(tree.children[1].data, undefined);
});
