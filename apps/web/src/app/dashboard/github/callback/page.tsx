'use client';

import { Suspense, useEffect, useMemo, useRef, useState } from 'react';
import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { AlertTriangle, ExternalLink, GitBranch, Loader2, Lock, Unlock } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { githubApi, GitHubRepoChoice } from '@/lib/api';

interface ExchangeResult {
  site_id: string;
  repositories: GitHubRepoChoice[];
  grant: string;
  install_url: string;
}

function GitHubCallback() {
  const t = useTranslations('githubSync');
  const router = useRouter();
  const params = useSearchParams();
  const code = params.get('code');
  const state = params.get('state');

  const [result, setResult] = useState<ExchangeResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [filter, setFilter] = useState('');
  const [contentRoot, setContentRoot] = useState('');
  const [branch, setBranch] = useState('');
  const [connecting, setConnecting] = useState(false);

  // 認可コードは1回しか使えないため、StrictMode の二重実行でも交換は1度だけ行う
  const exchanged = useRef(false);
  useEffect(() => {
    if (exchanged.current) return;
    exchanged.current = true;
    if (!code || !state) {
      setError(t('callback_invalid'));
      return;
    }
    githubApi
      .exchange(code, state)
      .then((res) => setResult(res.data.data))
      .catch((err) => setError(err?.response?.data?.error || err?.message || t('error_generic')));
  }, [code, state, t]);

  const repositories = useMemo(() => {
    const repos = result?.repositories ?? [];
    const needle = filter.trim().toLowerCase();
    return needle ? repos.filter((r) => r.full_name.toLowerCase().includes(needle)) : repos;
  }, [result, filter]);
  const selected = result?.repositories.find((r) => r.id === selectedId) ?? null;

  const handleConnect = async () => {
    if (!result || !selected) return;
    setConnecting(true);
    setError(null);
    try {
      await githubApi.connect(result.site_id, {
        grant: result.grant,
        repo_id: selected.id,
        branch: branch.trim() || undefined,
        content_root: contentRoot.trim() || undefined,
      });
      router.replace(`/dashboard/sites/${result.site_id}/settings`);
    } catch (err: any) {
      setError(err?.response?.data?.error || err?.message || t('error_generic'));
      setConnecting(false);
    }
  };

  return (
    <div className="max-w-2xl mx-auto py-8 space-y-5">
      <div className="flex items-center gap-2">
        <GitBranch className="size-5 text-primary" />
        <h1 className="text-lg font-bold">{t('callback_title')}</h1>
      </div>

      {error && (
        <div className="p-3 rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-900 text-rose-600 dark:text-rose-400 text-xs flex items-start gap-2">
          <AlertTriangle className="size-4 shrink-0 mt-0.5" />
          <span className="break-words">{error}</span>
        </div>
      )}

      {!result && !error && (
        <div className="text-xs text-muted-foreground flex items-center gap-2">
          <Loader2 className="size-3.5 animate-spin" />
          <span>{t('callback_loading')}</span>
        </div>
      )}

      {result && (
        <div className="bg-card border border-border rounded-2xl p-5 space-y-4">
          {result.repositories.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t('no_repositories')}</p>
          ) : (
            <>
              <input
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                placeholder={t('filter_placeholder')}
                className="w-full text-xs px-3 py-2 bg-background border border-border rounded-xl focus:outline-none focus:ring-1 focus:ring-primary"
              />
              <ul className="max-h-72 overflow-y-auto divide-y divide-border border border-border rounded-xl">
                {repositories.map((repo) => (
                  <li key={repo.id}>
                    <label className="flex items-center gap-2.5 px-3 py-2 text-xs cursor-pointer hover:bg-muted/50">
                      <input
                        type="radio"
                        name="repo"
                        checked={selectedId === repo.id}
                        onChange={() => {
                          setSelectedId(repo.id);
                          setBranch(repo.default_branch);
                        }}
                      />
                      <span className="font-mono flex-1 min-w-0 truncate">{repo.full_name}</span>
                      <span className="inline-flex items-center gap-1 text-muted-foreground shrink-0">
                        {repo.private ? <Lock className="size-3" /> : <Unlock className="size-3" />}
                        {repo.private ? 'Private' : 'Public'}
                      </span>
                    </label>
                  </li>
                ))}
              </ul>
            </>
          )}

          {result.install_url && (
            <a
              href={result.install_url}
              className="inline-flex items-center gap-1 text-xs text-blue-600 dark:text-blue-400 hover:underline"
            >
              <ExternalLink className="size-3" />
              <span>{t('install_app')}</span>
            </a>
          )}

          {selected && (
            <div className="space-y-3 pt-3 border-t border-border">
              <p className="text-xs leading-relaxed text-muted-foreground">
                {selected.private ? t('connect_private_note') : t('connect_public_note')}
              </p>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="text-xs font-semibold">{t('branch')}</label>
                  <input
                    value={branch}
                    onChange={(e) => setBranch(e.target.value)}
                    className="w-full text-xs font-mono px-3 py-2 bg-background border border-border rounded-xl focus:outline-none focus:ring-1 focus:ring-primary"
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-semibold">{t('content_root')}</label>
                  <input
                    value={contentRoot}
                    onChange={(e) => setContentRoot(e.target.value)}
                    placeholder={t('content_root_placeholder')}
                    className="w-full text-xs font-mono px-3 py-2 bg-background border border-border rounded-xl focus:outline-none focus:ring-1 focus:ring-primary"
                  />
                </div>
              </div>
              <button
                type="button"
                onClick={handleConnect}
                disabled={connecting}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
              >
                {connecting ? <Loader2 className="size-3.5 animate-spin" /> : <GitBranch className="size-3.5" />}
                <span>{t('connect_and_sync')}</span>
              </button>
            </div>
          )}
        </div>
      )}

      {result && (
        <Link href={`/dashboard/sites/${result.site_id}/settings`} className="text-xs text-muted-foreground hover:underline">
          {t('back_to_settings')}
        </Link>
      )}
    </div>
  );
}

export default function GitHubCallbackPage() {
  return (
    <Suspense fallback={null}>
      <GitHubCallback />
    </Suspense>
  );
}
