'use client';

import { useTranslations } from 'next-intl';
import Link from 'next/link';
import { useRouter, usePathname } from 'next/navigation';
import { useAuthStore, syncAuthFromCookies } from '@/store/auth';
import { useEffect, useState, useRef } from 'react';
import { CommandPalette } from '@/components/command-palette';
import { LocaleSwitcher } from '@/components/locale-switcher';
import {
  Search,
  KeyRound,
  LogOut,
  User,
  ChevronDown,
  FolderKanban,
  Settings,
  ShieldCheck,
} from 'lucide-react';
import { authApi } from '@/lib/api';
import { UserAvatar } from '@/components/user-avatar';

export default function DashboardLayout({ children }: { children: React.ReactNode }) {
  const t = useTranslations();
  const router = useRouter();
  const pathname = usePathname();
  const isEditPage = Boolean(pathname?.includes('/pages/') && pathname?.endsWith('/edit'));
  const { user, setAuth, clearAuth, updateUser } = useAuthStore();
  const [authReady, setAuthReady] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const userMenuRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    let isMounted = true;

    async function verifyAuth() {
      // ログイン状態の正は HttpOnly Cookie。手元のユーザー情報の有無にかかわらずサーバーに確認する
      const local = user ?? syncAuthFromCookies().user;
      try {
        const res = await authApi.me();
        if (!isMounted) return;
        if (res.data?.data) {
          if (local) {
            updateUser(res.data.data);
          } else {
            setAuth(res.data.data);
          }
        }
        setAuthReady(true);
      } catch (err: unknown) {
        const error = err as { response?: { status?: number } };
        if (!isMounted) return;
        // 401 や 403 など認証失効の場合はクリーンアップして期限切れ通知付きでリダイレクト
        if (error?.response?.status === 401 || error?.response?.status === 403) {
          clearAuth();
          router.replace(local ? '/login?session_expired=1' : '/login');
          return;
        }
        // ネットワーク切断やAPI一時不通等の場合は、ローカル情報があればアクセスを許可
        if (local) {
          setAuthReady(true);
        } else {
          router.replace('/login');
        }
      }
    }

    verifyAuth();

    return () => {
      isMounted = false;
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [router, clearAuth, updateUser, setAuth]);

  useEffect(() => {
    const handleClickOutside = (event: MouseEvent) => {
      if (userMenuRef.current && !userMenuRef.current.contains(event.target as Node)) {
        setUserMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  const handleLogout = () => {
    clearAuth();
    router.replace('/login?logged_out=1');
  };

  if (!authReady || !user) {
    return (
      <div className="min-h-screen bg-slate-50 flex items-center justify-center">
        <div className="size-8 border-2 border-blue-600 border-t-transparent rounded-full animate-spin" />
      </div>
    );
  }

  return (
    <div className={`min-h-screen ${isEditPage ? 'h-screen overflow-hidden flex flex-col' : 'bg-slate-50 text-slate-900'}`}>
      {!isEditPage && (
        <nav className="bg-white border-b border-slate-200 px-6 py-3 flex items-center justify-between sticky top-0 z-30">
        <div className="flex items-center gap-6">
          <Link href="/dashboard" className="text-xl font-bold tracking-tight">
            Kla<span className="text-blue-600">dos</span>
          </Link>

          {/* グローバル検索バー */}
          <button
            type="button"
            onClick={() => setSearchOpen(true)}
            className="hidden sm:flex items-center gap-2.5 px-3 py-1.5 text-xs text-slate-400 bg-slate-100 hover:bg-slate-200/80 rounded-xl transition-colors cursor-pointer border border-transparent hover:border-slate-300 w-56 md:w-72 justify-between"
          >
            <div className="flex items-center gap-2">
              <Search className="size-3.5 text-slate-400" />
              <span>{t('nav.search_placeholder')}</span>
            </div>
            <kbd className="inline-flex items-center px-1.5 py-0.5 text-[10px] font-mono rounded bg-white border border-slate-200 shadow-2xs text-slate-500">
              Ctrl K
            </kbd>
          </button>
        </div>

        <div className="flex items-center gap-3">
          {/* 言語切り替え */}
          <LocaleSwitcher />

          <div className="h-4 w-px bg-slate-200 hidden sm:block" />

          {/* 認証・振り分け設定リンク (サイト単位および全体設定) */}
          <Link
            href="/dashboard/settings/auth"
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-medium transition-colors ${
              pathname === '/dashboard/settings/auth'
                ? 'bg-blue-50 text-blue-700 border border-blue-200'
                : 'text-slate-600 hover:text-slate-900 hover:bg-slate-100'
            }`}
            title="サイト別・全体のログイン認証 & アクセス振り分け設定"
          >
            <ShieldCheck className="size-3.5 text-blue-600" />
            <span className="hidden md:inline">{t('nav.auth_settings')}</span>
          </Link>

          {/* APIキー設定リンク */}
          <Link
            href="/dashboard/settings/api-keys"
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-medium transition-colors ${
              pathname === '/dashboard/settings/api-keys'
                ? 'bg-blue-50 text-blue-700 border border-blue-200'
                : 'text-slate-600 hover:text-slate-900 hover:bg-slate-100'
            }`}
            title={t('nav.api_keys_menu_title')}
          >
            <KeyRound className="size-3.5" />
            <span className="hidden md:inline">{t('nav.api_keys')}</span>
          </Link>

          <div className="h-4 w-px bg-slate-200 hidden sm:block" />

          {/* ユーザーアバター & 個人設定ドロップダウン */}
          <div className="relative" ref={userMenuRef}>
            <button
              type="button"
              onClick={() => setUserMenuOpen(!userMenuOpen)}
              className="flex items-center gap-2 p-1.5 rounded-xl hover:bg-slate-100 transition-colors cursor-pointer border border-transparent hover:border-slate-200"
              aria-expanded={userMenuOpen}
              aria-haspopup="true"
            >
              <UserAvatar
                src={user.avatar_url}
                name={user.display_name || user.username}
                size="sm"
              />
              <div className="hidden sm:flex flex-col text-left">
                <span className="text-xs font-semibold text-slate-800 leading-tight flex items-center gap-1">
                  {user.display_name || user.username}
                  {user.is_root && (
                    <span className="px-1.5 py-0.2 rounded text-[9px] bg-amber-100 text-amber-800 font-bold">
                      root
                    </span>
                  )}
                </span>
              </div>
              <ChevronDown className={`size-3.5 text-slate-400 transition-transform ${userMenuOpen ? 'rotate-180' : ''}`} />
            </button>

            {/* ドロップダウンメニュー */}
            {userMenuOpen && (
              <div className="absolute right-0 mt-2 w-64 bg-white rounded-2xl border border-slate-200 shadow-xl py-2 z-50 animate-in fade-in zoom-in-95 duration-100 text-slate-800">
                {/* ユーザー情報ヘッダー */}
                <div className="px-4 py-3 border-b border-slate-100">
                  <div className="flex items-center gap-2.5">
                    <UserAvatar
                      src={user.avatar_url}
                      name={user.display_name || user.username}
                      size="md"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <p className="text-xs font-bold text-slate-900 truncate">
                          {user.display_name || user.username}
                        </p>
                        {user.is_root && (
                          <span className="px-1.5 py-0.5 rounded text-[10px] bg-amber-100 text-amber-800 font-bold shrink-0">
                            root
                          </span>
                        )}
                      </div>
                      <p className="text-[11px] text-slate-400 truncate">
                        {user.email}
                      </p>
                    </div>
                  </div>
                </div>

                {/* メニューアイテム */}
                <div className="p-1.5 space-y-0.5 text-xs font-medium">
                  <Link
                    href="/dashboard/settings/profile"
                    onClick={() => setUserMenuOpen(false)}
                    className="flex items-center gap-2.5 px-3 py-2 rounded-xl hover:bg-slate-100 transition-colors text-slate-700 hover:text-slate-900"
                  >
                    <User className="size-4 text-blue-600" />
                    <div className="flex-1">
                      <span>{t('nav.profile_menu_title')}</span>
                      <span className="block text-[10px] text-slate-400 font-normal">{t('nav.profile_menu_desc')}</span>
                    </div>
                  </Link>

                  <Link
                    href="/dashboard/settings/auth"
                    onClick={() => setUserMenuOpen(false)}
                    className="flex items-center gap-2.5 px-3 py-2 rounded-xl hover:bg-slate-100 transition-colors text-slate-700 hover:text-slate-900"
                  >
                    <ShieldCheck className="size-4 text-emerald-600" />
                    <div className="flex-1">
                      <span>{t('nav.auth_settings')}</span>
                      <span className="block text-[10px] text-slate-400 font-normal">{t('nav.auth_settings_desc')}</span>
                    </div>
                  </Link>

                  <Link
                    href="/dashboard/settings/api-keys"
                    onClick={() => setUserMenuOpen(false)}
                    className="flex items-center gap-2.5 px-3 py-2 rounded-xl hover:bg-slate-100 transition-colors text-slate-700 hover:text-slate-900"
                  >
                    <KeyRound className="size-4 text-indigo-600" />
                    <div className="flex-1">
                      <span>{t('nav.api_keys_menu_title')}</span>
                      <span className="block text-[10px] text-slate-400 font-normal">{t('nav.api_keys_menu_desc')}</span>
                    </div>
                  </Link>

                  <Link
                    href="/dashboard"
                    onClick={() => setUserMenuOpen(false)}
                    className="flex items-center gap-2.5 px-3 py-2 rounded-xl hover:bg-slate-100 transition-colors text-slate-700 hover:text-slate-900"
                  >
                    <FolderKanban className="size-4 text-slate-500" />
                    <span>{t('nav.my_sites')}</span>
                  </Link>
                </div>

                {/* ログアウト */}
                <div className="pt-1.5 mt-1 border-t border-slate-100 p-1.5">
                  <button
                    type="button"
                    onClick={handleLogout}
                    className="w-full flex items-center gap-2.5 px-3 py-2 rounded-xl hover:bg-rose-50 text-rose-600 transition-colors text-xs font-medium cursor-pointer"
                  >
                    <LogOut className="size-4 text-rose-500" />
                    <span>{t('nav.logout')}</span>
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      </nav>
      )}

      {isEditPage ? (
        <main className="w-full flex-1 flex flex-col overflow-hidden">{children}</main>
      ) : (
        <main className="max-w-[1600px] mx-auto px-4 sm:px-6 lg:px-8 py-8">{children}</main>
      )}

      {/* グローバル コマンドパレット */}
      <CommandPalette isOpen={searchOpen} onClose={() => setSearchOpen(false)} />
    </div>
  );
}
