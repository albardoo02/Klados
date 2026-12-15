import { NextRequest, NextResponse } from 'next/server';

export const dynamic = 'force-dynamic';

const BACKEND_INTERNAL_URL =
  process.env.INTERNAL_API_URL?.replace(/\/v1\/?$/, '') ||
  process.env.BACKEND_INTERNAL_URL ||
  (process.env.NODE_ENV === 'production' ? 'http://klados-api:8080' : 'http://127.0.0.1:8080');

// 接続単位のヘッダーはプロキシで引き継がない
const HOP_BY_HOP_HEADERS = new Set([
  'host',
  'connection',
  'keep-alive',
  'proxy-connection',
  'transfer-encoding',
  'upgrade',
  'te',
  'trailer',
]);

async function handleProxy(
  req: NextRequest,
  context: { params: Promise<{ path: string[] }> }
) {
  const { path } = await context.params;
  const pathStr = path.join('/');
  const targetUrl = new URL(`/v1/${pathStr}`, BACKEND_INTERNAL_URL);
  targetUrl.search = req.nextUrl.search;

  const headers = new Headers();
  req.headers.forEach((value, key) => {
    const lowerKey = key.toLowerCase();
    // ホスト名などは転送せず、バックエンド内部アクセスとして処理
    if (!HOP_BY_HOP_HEADERS.has(lowerKey)) {
      headers.set(key, value);
    }
  });

  // X-Real-IP は利用者が自由に付けられるため転送しない（API は X-Forwarded-For だけを参照する）
  headers.delete('x-real-ip');
  // ログイン Cookie の Domain 判定のため、ブラウザがアクセスしているホストを API に伝える
  const originalHost = req.headers.get('host');
  if (originalHost) {
    headers.set('x-forwarded-host', originalHost);
  }
  if (!headers.has('x-forwarded-proto')) {
    headers.set('x-forwarded-proto', req.nextUrl.protocol.replace(':', ''));
  }

  const body = req.method !== 'GET' && req.method !== 'HEAD' ? req.body : undefined;

  try {
    const res = await fetch(targetUrl.toString(), {
      method: req.method,
      headers,
      body,
      // @ts-ignore Node.js 18+ streaming request body support
      duplex: 'half',
      redirect: 'manual',
    });

    const resHeaders = new Headers();
    res.headers.forEach((value, key) => {
      const lowerKey = key.toLowerCase();
      // fetch は本文を自動で展開するため、圧縮・長さ系のヘッダーをそのまま返すとブラウザが本文を壊す。
      // Set-Cookie は下で個別に追加する（set() だと複数の Cookie のうち最後の1つしか残らない）
      if (
        HOP_BY_HOP_HEADERS.has(lowerKey) ||
        lowerKey === 'content-encoding' ||
        lowerKey === 'content-length' ||
        lowerKey === 'set-cookie'
      ) {
        return;
      }
      resHeaders.set(key, value);
    });
    for (const cookie of res.headers.getSetCookie()) {
      resHeaders.append('set-cookie', cookie);
    }

    return new NextResponse(res.body, {
      status: res.status,
      statusText: res.statusText,
      headers: resHeaders,
    });
  } catch (err: any) {
    console.error(`[API Proxy Error] Failed to proxy ${req.method} ${targetUrl}:`, err);
    return NextResponse.json(
      { error: 'Backend API proxy error' },
      { status: 502 }
    );
  }
}

export const GET = handleProxy;
export const POST = handleProxy;
export const PUT = handleProxy;
export const PATCH = handleProxy;
export const DELETE = handleProxy;
export const HEAD = handleProxy;
export const OPTIONS = handleProxy;
