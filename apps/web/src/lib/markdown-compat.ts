/**
 * GitHub のプレビューと Klados の描画を揃えるためのヘルパー。
 * GitHub 上で書いた標準 Markdown（コード内の [[x]] や ==、相対リンク、相対画像）が
 * Klados でも同じ意味になることを保証する。
 */

const MASK_OPEN = '';
const MASK_CLOSE = '';

function fenceInfo(line: string): { char: string; len: number; rest: string } | null {
  const m = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  if (!m) return null;
  return { char: m[1][0], len: m[1].length, rest: m[2] };
}

/**
 * フェンスコードブロックとインラインコードをプレースホルダへ置き換える。
 * 独自記法の正規表現がコードの中身を書き換えないようにするための前処理。
 */
export function maskCode(content: string): { masked: string; restore: (text: string) => string } {
  const saved: string[] = [];
  const hold = (text: string) => {
    saved.push(text);
    return `${MASK_OPEN}${saved.length - 1}${MASK_CLOSE}`;
  };

  const lines = content.split('\n');
  const output: string[] = [];
  let fence: { char: string; len: number } | null = null;
  let block: string[] = [];
  let paragraph: string[] = [];

  const flushParagraph = () => {
    if (paragraph.length === 0) return;
    output.push(maskInlineCode(paragraph.join('\n'), hold));
    paragraph = [];
  };

  for (const line of lines) {
    if (fence) {
      block.push(line);
      const info = fenceInfo(line);
      if (info && info.char === fence.char && info.len >= fence.len && info.rest.trim() === '') {
        output.push(hold(block.join('\n')));
        fence = null;
        block = [];
      }
      continue;
    }
    const info = fenceInfo(line);
    if (info && (info.char === '~' || !info.rest.includes('`'))) {
      flushParagraph();
      fence = { char: info.char, len: info.len };
      block = [line];
      continue;
    }
    paragraph.push(line);
  }
  flushParagraph();
  // 閉じていないフェンスは文書末尾までコードとして扱う（CommonMark 準拠）
  if (block.length > 0) output.push(hold(block.join('\n')));

  const restorePattern = new RegExp(`${MASK_OPEN}(\\d+)${MASK_CLOSE}`, 'g');
  return {
    masked: output.join('\n'),
    restore: (text: string) => text.replace(restorePattern, (_, idx) => saved[Number(idx)] ?? ''),
  };
}

function maskInlineCode(text: string, hold: (s: string) => string): string {
  let out = '';
  let i = 0;
  while (i < text.length) {
    if (text[i] !== '`') {
      out += text[i];
      i++;
      continue;
    }
    let n = i;
    while (n < text.length && text[n] === '`') n++;
    const runLen = n - i;
    let closeAt = -1;
    let j = n;
    while (j < text.length) {
      if (text[j] === '\n' && text[j + 1] === '\n') break;
      if (text[j] !== '`') {
        j++;
        continue;
      }
      let k = j;
      while (k < text.length && text[k] === '`') k++;
      if (k - j === runLen) {
        closeAt = k;
        break;
      }
      j = k;
    }
    if (closeAt >= 0) {
      out += hold(text.slice(i, closeAt));
      i = closeAt;
    } else {
      out += text.slice(i, n);
      i = n;
    }
  }
  return out;
}

function safeDecode(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

/** docPath のディレクトリを基準に相対パスを解決する。ルートより上には出ない */
export function resolveRelativePath(docPath: string, target: string): string {
  const parts = docPath.split('/').filter(Boolean);
  parts.pop();
  for (const raw of target.split('/')) {
    const segment = safeDecode(raw);
    if (segment === '' || segment === '.') continue;
    if (segment === '..') {
      parts.pop();
      continue;
    }
    parts.push(segment);
  }
  return parts.join('/');
}

/**
 * 同期時のファイル名→スラッグ変換 (apps/api slugFromRepoPath) と同じ規則でパスをスラッグへ変換する。
 *   Skills/hoge.md -> Skills/hoge, Skills/README.md -> Skills, README.md -> ''
 */
export function docPathToSlug(path: string): string {
  const segments = path
    .replace(/\.(?:md|markdown)$/i, '')
    .split('/')
    .filter(Boolean)
    .map((segment) => segment.trim().replace(/[\\?#%:]/g, '-').replace(/\s+/g, '-'));
  const last = segments[segments.length - 1]?.toLowerCase();
  if (last === 'readme' || last === 'index') segments.pop();
  return segments.join('/');
}

/** 文書から見たリンク先のスラッグを返す。docPath がなければ従来どおりルート基準で解決する */
export function resolveDocLink(docPath: string | undefined, target: string): string {
  return docPathToSlug(resolveRelativePath(docPath ?? 'root.md', target));
}

const IMAGE_EXT = /\.(?:png|jpe?g|gif|webp|avif|bmp|ico|svg)$/i;

export function isImagePath(path: string): boolean {
  return IMAGE_EXT.test(path);
}

/** スキームやサイト絶対パス、media: 参照ではない相対参照かを返す */
export function isRelativeRef(ref: string): boolean {
  if (!ref || ref.startsWith('/') || ref.startsWith('#') || ref.startsWith('?')) return false;
  return !/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(ref) && !ref.startsWith('//') && !/^www\./i.test(ref);
}

/**
 * リポジトリ内の画像への相対参照を、同期された画像の配信 URL へ変換する。
 * 対象外（外部 URL など）は null を返す。
 */
export function resolveRepoAssetUrl(
  docPath: string,
  siteSlug: string,
  ref: string,
  assetToken?: string
): string | null {
  const clean = ref.split('#')[0].split('?')[0];
  if (!isRelativeRef(clean) || !isImagePath(clean)) return null;
  const assetPath = resolveRelativePath(docPath, clean);
  if (!assetPath) return null;
  const encoded = assetPath.split('/').map(encodeURIComponent).join('/');
  const url = `/v1/public/assets/${encodeURIComponent(siteSlug)}/${encoded}`;
  return assetToken ? `${url}?t=${encodeURIComponent(assetToken)}` : url;
}

export type GitHubAlertType = 'note' | 'tip' | 'important' | 'warning' | 'caution';

const ALERT_MARKER = /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*\n?/i;

/** GitHub の Alert 記法 (> [!NOTE]) を blockquote の data 属性へ変換する remark プラグイン */
export function remarkGitHubAlerts() {
  const visit = (node: any) => {
    if (!node || !Array.isArray(node.children)) return;
    if (node.type === 'blockquote') {
      const first = node.children[0];
      const text = first?.type === 'paragraph' ? first.children?.[0] : undefined;
      if (text?.type === 'text') {
        const match = ALERT_MARKER.exec(text.value);
        if (match) {
          text.value = text.value.slice(match[0].length);
          if (text.value === '') {
            first.children.shift();
            // マーカーの直後が改行ノードの場合は取り除く
            if (first.children[0]?.type === 'break') first.children.shift();
          }
          if (first.children.length === 0) node.children.shift();
          node.data = {
            ...(node.data || {}),
            hProperties: { 'data-alert': match[1].toLowerCase() },
          };
        }
      }
    }
    node.children.forEach(visit);
  };
  return visit;
}
