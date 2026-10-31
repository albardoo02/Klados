'use client';

import Link from 'next/link';
import { ArrowLeft, ExternalLink, GitBranch, Lock } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { MarkdownRenderer } from '@/components/markdown-renderer';
import { PageItem } from '@/lib/api';

interface GitHubManagedNoticeProps {
  page: PageItem;
  siteSlug?: string;
}

/**
 * GitHub リポジトリを正とするページのエディタ画面の代わりに表示する読み取り専用ビュー。
 * Klados 側で編集すると次回の同期で失われるため、編集先として GitHub を案内する。
 */
export function GitHubManagedNotice({ page, siteSlug }: GitHubManagedNoticeProps) {
  const t = useTranslations('githubSync');
  return (
    <div className="min-h-screen bg-background text-foreground">
      <div className="max-w-3xl mx-auto px-4 sm:px-6 py-8 space-y-5">
        <Link
          href={`/dashboard/sites/${page.site_id}`}
          className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground transition-colors"
        >
          <ArrowLeft className="size-3.5" />
          <span>{t('back_to_site')}</span>
        </Link>

        <div className="rounded-2xl border border-border bg-card p-5 space-y-3">
          <div className="flex items-start gap-3">
            <div className="p-2 rounded-xl bg-muted text-foreground shrink-0">
              <GitBranch className="size-4" />
            </div>
            <div className="min-w-0 space-y-1">
              <h1 className="font-bold text-base break-words">{page.title}</h1>
              <p className="text-xs text-muted-foreground">{t('managed_notice')}</p>
              <p className="text-xs font-mono text-muted-foreground break-all">{page.source_path}</p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {page.source_url && (
              <a
                href={page.source_url}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold transition-colors"
              >
                <ExternalLink className="size-3.5" />
                <span>{t('edit_on_github')}</span>
              </a>
            )}
            {page.status === 'private' && (
              <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[11px] font-semibold bg-violet-50 dark:bg-violet-950/40 text-violet-700 dark:text-violet-300 border border-violet-200 dark:border-violet-800">
                <Lock className="size-3" />
                {t('members_only')}
              </span>
            )}
          </div>
        </div>

        <article className="rounded-2xl border border-border bg-card p-5 sm:p-8">
          <MarkdownRenderer
            content={page.content}
            siteSlug={siteSlug}
            docPath={page.source_path}
            repoAssets
            assetToken={page.asset_token}
          />
        </article>
      </div>
    </div>
  );
}
