'use client';

import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  CheckCircle2,
  ExternalLink,
  GitBranch,
  Link2Off,
  Loader2,
  Lock,
  RefreshCw,
  Unlock,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { githubApi, GitHubStatus } from '@/lib/api';

const errorMessage = (err: any, fallback: string) =>
  err?.response?.data?.error || err?.message || fallback;

export function GitHubSyncPanel({ siteId }: { siteId: string }) {
  const t = useTranslations('githubSync');
  const queryClient = useQueryClient();
  const [error, setError] = useState<string | null>(null);
  const [branch, setBranch] = useState('');
  const [contentRoot, setContentRoot] = useState('');

  const { data: status, isLoading } = useQuery<GitHubStatus>({
    queryKey: ['github-status', siteId],
    queryFn: () => githubApi.status(siteId).then((r) => r.data.data),
    refetchInterval: (query) => (query.state.data?.connection?.status === 'syncing' ? 2000 : false),
  });
  const conn = status?.connection ?? null;

  useEffect(() => {
    if (conn) {
      setBranch(conn.branch);
      setContentRoot(conn.content_root);
    }
  }, [conn?.branch, conn?.content_root]); // eslint-disable-line react-hooks/exhaustive-deps

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ['github-status', siteId] });
    queryClient.invalidateQueries({ queryKey: ['pages', siteId] });
  };
  const onError = (err: any) => setError(errorMessage(err, t('error_generic')));

  const connectMutation = useMutation({
    mutationFn: () => githubApi.authorize(siteId).then((r) => r.data.data.url),
    onSuccess: (url) => {
      window.location.href = url;
    },
    onError,
  });
  const syncMutation = useMutation({
    mutationFn: () => githubApi.sync(siteId),
    onSuccess: refresh,
    onError,
  });
  const updateMutation = useMutation({
    mutationFn: (data: { branch?: string; content_root?: string; private_visibility?: string; allow_write?: boolean }) =>
      githubApi.update(siteId, data),
    onSuccess: refresh,
    onError,
  });
  const disconnectMutation = useMutation({
    mutationFn: () => githubApi.disconnect(siteId),
    onSuccess: refresh,
    onError,
  });

  const canManage = Boolean(status?.can_manage);
  const stats = conn?.last_stats;
  const warnings = conn?.warnings ?? [];

  return (
    <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-4">
      <div className="flex items-center gap-2 pb-3 border-b border-border">
        <GitBranch className="size-5 text-primary" />
        <div>
          <h2 className="text-base font-bold">{t('title')}</h2>
          <p className="text-xs text-muted-foreground">{t('subtitle')}</p>
        </div>
      </div>

      {error && (
        <div className="p-3 rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-900 text-rose-600 dark:text-rose-400 text-xs">
          {error}
        </div>
      )}

      {isLoading ? (
        <div className="text-xs text-muted-foreground flex items-center gap-2">
          <Loader2 className="size-3.5 animate-spin" />
          <span>{t('loading')}</span>
        </div>
      ) : !status?.enabled ? (
        <p className="text-xs text-muted-foreground">{t('not_configured')}</p>
      ) : !conn ? (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground leading-relaxed">{t('intro')}</p>
          <p className="text-xs text-muted-foreground leading-relaxed">{t('private_policy')}</p>
          {canManage && (
            <button
              type="button"
              onClick={() => {
                setError(null);
                connectMutation.mutate();
              }}
              disabled={connectMutation.isPending}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold shadow-xs transition-colors cursor-pointer disabled:opacity-50"
            >
              {connectMutation.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <GitBranch className="size-3.5" />}
              <span>{t('connect')}</span>
            </button>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <a
              href={status.repo_url}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-1 font-mono font-semibold hover:underline"
            >
              {conn.repo_full_name}
              <ExternalLink className="size-3 text-muted-foreground" />
            </a>
            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full border border-border bg-muted/40 font-medium">
              {conn.repo_private ? <Lock className="size-3" /> : <Unlock className="size-3" />}
              {conn.repo_private ? 'Private' : 'Public'}
            </span>
            {conn.status === 'syncing' ? (
              <span className="inline-flex items-center gap-1 text-blue-600 dark:text-blue-400 font-medium">
                <Loader2 className="size-3 animate-spin" />
                {t('status_syncing')}
              </span>
            ) : conn.status === 'idle' ? (
              <span className="inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400 font-medium">
                <CheckCircle2 className="size-3" />
                {t('status_idle')}
              </span>
            ) : (
              <span className="inline-flex items-center gap-1 text-rose-600 dark:text-rose-400 font-medium">
                <AlertTriangle className="size-3" />
                {conn.status === 'disconnected' ? t('status_disconnected') : t('status_error')}
              </span>
            )}
          </div>

          {conn.last_error && (
            <p className="p-3 rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-900 text-rose-600 dark:text-rose-400 text-xs break-words">
              {conn.last_error}
            </p>
          )}

          <p className="text-[11px] text-muted-foreground">
            {conn.last_synced_at
              ? t('last_synced', { at: new Date(conn.last_synced_at).toLocaleString() })
              : t('never_synced')}
            {conn.last_synced_sha && <span className="font-mono"> ({conn.last_synced_sha.slice(0, 7)})</span>}
            {stats &&
              ` — ${t('stats', {
                added: stats.added,
                updated: stats.updated,
                renamed: stats.renamed,
                removed: stats.removed,
                assets: stats.assets,
              })}`}
          </p>

          <div className="p-3 rounded-xl border border-border bg-muted/20 text-xs space-y-2">
            <p className="font-semibold">
              {!conn.repo_private
                ? t('visibility_public')
                : conn.private_visibility === 'public'
                ? t('visibility_private_public')
                : t('visibility_private_members')}
            </p>
            <p className="text-muted-foreground leading-relaxed">{t('visibility_help')}</p>
            {canManage && (
              <label className="flex items-start gap-2 pt-1 cursor-pointer">
                <input
                  type="checkbox"
                  checked={conn.private_visibility === 'public'}
                  disabled={updateMutation.isPending}
                  onChange={(e) => {
                    if (e.target.checked && !confirm(t('confirm_public'))) return;
                    updateMutation.mutate({ private_visibility: e.target.checked ? 'public' : 'members' });
                  }}
                  className="mt-0.5"
                />
                <span>{t('private_public_option')}</span>
              </label>
            )}
          </div>

          {canManage && (
            <label className="flex items-start gap-2 p-3 rounded-xl border border-border bg-muted/20 text-xs cursor-pointer">
              <input
                type="checkbox"
                checked={conn.allow_write}
                disabled={updateMutation.isPending}
                onChange={(e) => updateMutation.mutate({ allow_write: e.target.checked })}
                className="mt-0.5"
              />
              <span>
                <span className="font-semibold block">{t('allow_write')}</span>
                <span className="text-muted-foreground">{t('allow_write_help')}</span>
              </span>
            </label>
          )}

          {canManage && (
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
          )}

          {canManage && (
            <div className="flex flex-wrap items-center gap-2">
              {(branch !== conn.branch || contentRoot !== conn.content_root) && (
                <button
                  type="button"
                  onClick={() => {
                    setError(null);
                    updateMutation.mutate({ branch, content_root: contentRoot });
                  }}
                  disabled={updateMutation.isPending || !branch.trim()}
                  className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
                >
                  {t('save_settings')}
                </button>
              )}
              <button
                type="button"
                onClick={() => {
                  setError(null);
                  syncMutation.mutate();
                }}
                disabled={syncMutation.isPending || conn.status === 'syncing'}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-border bg-background hover:bg-muted text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
              >
                <RefreshCw className="size-3.5" />
                <span>{t('sync_now')}</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  if (confirm(t('confirm_disconnect'))) {
                    setError(null);
                    disconnectMutation.mutate();
                  }
                }}
                disabled={disconnectMutation.isPending}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-rose-200 dark:border-rose-900 text-rose-600 dark:text-rose-400 hover:bg-rose-50 dark:hover:bg-rose-950/40 text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
              >
                <Link2Off className="size-3.5" />
                <span>{t('disconnect')}</span>
              </button>
            </div>
          )}

          {warnings.length > 0 && (
            <details className="rounded-xl border border-amber-200 dark:border-amber-900/60 bg-amber-50/50 dark:bg-amber-950/20 text-xs">
              <summary className="px-3 py-2 font-semibold cursor-pointer text-amber-700 dark:text-amber-400">
                {t('warnings_title', { count: warnings.length })}
              </summary>
              <ul className="px-3 pb-3 space-y-2">
                {warnings.map((w, i) => (
                  <li key={`${w.path}-${w.code}-${i}`} className="break-words">
                    <span className="font-mono text-[11px]">
                      {w.path}
                      {w.line ? `:${w.line}` : ''}
                    </span>
                    <p className="text-muted-foreground">{w.message}</p>
                    {w.suggestion && <p className="text-amber-700 dark:text-amber-400">→ {w.suggestion}</p>}
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}
    </div>
  );
}
