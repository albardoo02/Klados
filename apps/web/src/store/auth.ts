import { create } from 'zustand';
import { persist } from 'zustand/middleware';

export interface User {
  id: string;
  email: string;
  username: string;
  display_name: string;
  avatar_url: string;
  plan: 'free' | 'pro' | 'team';
  is_root?: boolean;
  email_verified?: boolean;
}

export interface AuthState {
  user: User | null;
  token: string | null;
  setAuth: (user: User, token?: string | null, rememberMe?: boolean) => void;
  updateUser: (user: Partial<User>) => void;
  clearAuth: () => void;
}

export function getCookie(name: string): string | null {
  if (typeof document === 'undefined') return null;
  const match = document.cookie.match(new RegExp('(^|;\\s*)' + name + '=([^;]*)'));
  return match ? decodeURIComponent(match[2]) : null;
}

export function setCrossSubdomainCookie(name: string, value: string, days = 30) {
  if (typeof document === 'undefined') return;
  const host = window.location.hostname;
  let domainPart = '';
  // Check if domain is not an IP and has dots (e.g. klados.app, my.klados.app)
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(host) && host.includes('.')) {
    const parts = host.split('.');
    if (parts.length >= 2) {
      const rootDomain = parts.slice(-2).join('.');
      domainPart = `; domain=.${rootDomain}`;
    }
  }
  const maxAge = days * 24 * 60 * 60;
  const secure = window.location.protocol === 'https:' ? '; Secure' : '';
  if (domainPart) {
    document.cookie = `${name}=${encodeURIComponent(value)}; path=/; max-age=${maxAge}${domainPart}; SameSite=Lax${secure}`;
  }
  // Also set path=/ without domain for current host / localhost fallback
  document.cookie = `${name}=${encodeURIComponent(value)}; path=/; max-age=${maxAge}; SameSite=Lax${secure}`;
}

export function purgeCookie(name: string) {
  if (typeof document === 'undefined') return;
  const host = window.location.hostname;
  const secure = window.location.protocol === 'https:' ? '; Secure' : '';
  const expired = '=; path=/; expires=Thu, 01 Jan 1970 00:00:00 GMT; max-age=0; SameSite=Lax' + secure;

  // 1. Root domain cookie (e.g. .klados.app)
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(host) && host.includes('.')) {
    const parts = host.split('.');
    if (parts.length >= 2) {
      const rootDomain = parts.slice(-2).join('.');
      document.cookie = `${name}${expired}; domain=.${rootDomain}`;
      document.cookie = `${name}${expired}; domain=${rootDomain}`;
    }
  }
  // 2. Full hostname cookie
  document.cookie = `${name}${expired}; domain=${host}`;
  // 3. Current host fallback without domain
  document.cookie = `${name}${expired}`;
}

export function removeCrossSubdomainCookie(name: string) {
  purgeCookie(name);
}

// ログイン用トークン本体はサーバーが HttpOnly Cookie (klados_session) に保存し、JavaScript からは読めない。
// ストアの token は「ログイン済み」を表す目印で、秘密の値は入らない。
export const SESSION_MARKER = 'cookie';

// 以前のバージョンが JavaScript から読める場所に保存していたトークンを消す
function purgeLegacyTokens() {
  if (typeof window === 'undefined') return;
  purgeCookie('access_token');
  try {
    localStorage.removeItem('access_token');
    sessionStorage.removeItem('access_token');
  } catch {}
}

export function clearAuthStorageAndCookies() {
  if (typeof document !== 'undefined') {
    purgeCookie('access_token');
    purgeCookie('klados_user');
  }
  if (typeof window !== 'undefined') {
    try {
      localStorage.removeItem('access_token');
      localStorage.removeItem('klados_user');
      localStorage.removeItem('klados-auth');
      sessionStorage.removeItem('access_token');
      sessionStorage.removeItem('klados_user');
      sessionStorage.removeItem('klados-auth');
    } catch {}
  }
}

// HttpOnly のログイン Cookie はサーバーでしか消せないため、ログアウト API を呼ぶ
function requestServerLogout() {
  if (typeof window === 'undefined') return;
  import('@/lib/api')
    .then(({ authApi }) => authApi.logout())
    .catch(() => {});
}

function parseUser(raw: string | null): User | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && parsed.id ? (parsed as User) : null;
  } catch {
    return null;
  }
}

export function getInitialAuth(): { user: User | null; token: string | null } {
  if (typeof window === 'undefined') {
    return { user: null, token: null };
  }
  purgeLegacyTokens();

  // 1. サブドメイン間で共有している表示用のユーザー情報 Cookie
  let user = parseUser(getCookie('klados_user'));

  // 2. localStorage / sessionStorage / zustand の永続化データ
  if (!user) {
    try {
      user =
        parseUser(localStorage.getItem('klados_user')) ||
        parseUser(sessionStorage.getItem('klados_user'));
      if (!user) {
        const persisted = localStorage.getItem('klados-auth');
        if (persisted) {
          user = parseUser(JSON.stringify(JSON.parse(persisted)?.state?.user ?? null));
        }
      }
    } catch {}
  }

  return { user, token: user ? SESSION_MARKER : null };
}

const initial = getInitialAuth();

export const useAuthStore = create<AuthState>()(
  persist(
    (set) => ({
      user: initial.user,
      token: initial.token,
      // token 引数は互換のため受け取るが保存しない（ログイン Cookie はサーバーが設定済み）
      setAuth: (user, _token, rememberMe = true) => {
        void _token;
        purgeLegacyTokens();
        setCrossSubdomainCookie('klados_user', JSON.stringify(user), rememberMe ? 30 : 1);
        try {
          if (rememberMe) {
            localStorage.setItem('klados_user', JSON.stringify(user));
            sessionStorage.removeItem('klados_user');
          } else {
            sessionStorage.setItem('klados_user', JSON.stringify(user));
            localStorage.removeItem('klados_user');
          }
        } catch {}
        set({ user, token: SESSION_MARKER });
      },
      updateUser: (partialUser) => {
        set((state) => {
          const updatedUser = state.user ? { ...state.user, ...partialUser } : null;
          if (updatedUser) {
            setCrossSubdomainCookie('klados_user', JSON.stringify(updatedUser), 30);
            try {
              if (sessionStorage.getItem('klados_user')) {
                sessionStorage.setItem('klados_user', JSON.stringify(updatedUser));
              } else {
                localStorage.setItem('klados_user', JSON.stringify(updatedUser));
              }
            } catch {}
          }
          return { user: updatedUser };
        });
      },
      clearAuth: () => {
        clearAuthStorageAndCookies();
        requestServerLogout();
        set({ user: null, token: null });
      },
    }),
    {
      name: 'klados-auth',
      // トークン（目印）は永続化せず、ユーザー情報だけを保存する
      partialize: (state) => ({ user: state.user }),
      onRehydrateStorage: () => () => {
        const sync = getInitialAuth();
        if (sync.user) {
          useAuthStore.setState({ user: sync.user, token: SESSION_MARKER });
        }
      },
    }
  )
);

export function syncAuthFromCookies(): { user: User | null; token: string | null } {
  const auth = getInitialAuth();
  if (auth.user) {
    useAuthStore.setState({
      user: auth.user,
      token: auth.token,
    });
  }
  return auth;
}
