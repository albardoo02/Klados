/**
 * フォルダ階層のヘルパー。
 * フォルダは専用のデータを持たず、スラッグのパス要素 ("Skills/hoge") から導出する。
 */

export interface PageTreeInput {
  slug: string;
  title: string;
}

export interface PageTreeNode<P extends PageTreeInput = PageTreeInput> {
  /** パス要素の名前 ("hoge") */
  name: string;
  /** ルートからのパス ("Skills/hoge") */
  path: string;
  /** このパスに対応するページ。フォルダのトップページも兼ねる */
  page?: P;
  /** 子を持つ場合はフォルダ */
  children: PageTreeNode<P>[];
}

export function splitSlug(slug: string): string[] {
  return (slug || '').split('/').filter(Boolean);
}

/** スラッグの親フォルダを返す。ルート直下は '' */
export function folderOfSlug(slug: string): string {
  return splitSlug(slug).slice(0, -1).join('/');
}

/** スラッグの末尾要素を返す */
export function baseNameOfSlug(slug: string): string {
  const parts = splitSlug(slug);
  return parts[parts.length - 1] || '';
}

/** フォルダとページ名からスラッグを組み立てる */
export function joinSlug(folder: string, name: string): string {
  return [...splitSlug(folder), ...splitSlug(name)].join('/');
}

/**
 * ページ一覧をツリーへ変換する。兄弟の順序は入力の順序（最初に現れた位置）を保つ。
 */
export function buildPageTree<P extends PageTreeInput>(pages: P[]): PageTreeNode<P>[] {
  const roots: PageTreeNode<P>[] = [];
  const byPath = new Map<string, PageTreeNode<P>>();

  for (const page of pages) {
    const parts = splitSlug(page.slug);
    if (parts.length === 0) {
      roots.push({ name: '', path: '', page, children: [] });
      continue;
    }
    let siblings = roots;
    let current = '';
    parts.forEach((part, idx) => {
      current = current ? `${current}/${part}` : part;
      let node = byPath.get(current);
      if (!node) {
        node = { name: part, path: current, children: [] };
        byPath.set(current, node);
        siblings.push(node);
      }
      if (idx === parts.length - 1) {
        node.page = page;
      }
      siblings = node.children;
    });
  }
  return roots;
}

/** 既存ページから導出できるフォルダの一覧（ネストも含む）を名前順で返す */
export function listFolders(pages: PageTreeInput[]): string[] {
  const folders = new Set<string>();
  for (const page of pages) {
    const parts = splitSlug(page.slug);
    for (let i = 1; i < parts.length; i++) {
      folders.add(parts.slice(0, i).join('/'));
    }
  }
  return Array.from(folders).sort((a, b) => a.localeCompare(b));
}

export type FlatTreeItem<P extends PageTreeInput> =
  | { kind: 'folder'; path: string; name: string; depth: number; pageCount: number }
  | { kind: 'page'; page: P; depth: number };

function countPages<P extends PageTreeInput>(node: PageTreeNode<P>): number {
  return (node.page ? 1 : 0) + node.children.reduce((sum, child) => sum + countPages(child), 0);
}

/**
 * ダッシュボードの一覧表示用にツリーを平坦化する。
 * フォルダのトップページはフォルダ行の直下に並べる。
 */
export function flattenPageTree<P extends PageTreeInput>(
  pages: P[],
  collapsed: ReadonlySet<string> = new Set()
): FlatTreeItem<P>[] {
  const items: FlatTreeItem<P>[] = [];
  const visit = (nodes: PageTreeNode<P>[], depth: number) => {
    for (const node of nodes) {
      if (node.children.length === 0) {
        if (node.page) items.push({ kind: 'page', page: node.page, depth });
        continue;
      }
      items.push({ kind: 'folder', path: node.path, name: node.name, depth, pageCount: countPages(node) });
      if (collapsed.has(node.path)) continue;
      if (node.page) items.push({ kind: 'page', page: node.page, depth: depth + 1 });
      visit(node.children, depth + 1);
    }
  };
  visit(buildPageTree(pages), 0);
  return items;
}
