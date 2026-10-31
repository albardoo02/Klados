'use client';

import { useMemo, useState } from 'react';
import { AlertTriangle, Check, Download, Loader2, Upload, X } from 'lucide-react';
import { DiffViewer } from '@/components/diff-viewer';

export interface GitHubMergeSegment {
  text?: string;
  conflict?: boolean;
  ours?: string;
  theirs?: string;
}

export interface GitHubConflict {
  mine: string;
  remote: string;
  remoteSha: string;
  message: string;
  /** 3方向マージの結果。統合できた区間と、選択が必要な区間が順に並ぶ */
  segments: GitHubMergeSegment[] | null;
}

interface GitHubConflictModalProps {
  conflict: GitHubConflict;
  isSaving: boolean;
  onLoadRemote: () => void;
  onOverwrite: () => void;
  onResolve: (resolved: string) => void;
  onClose: () => void;
}

type Choice = 'ours' | 'theirs';

/**
 * 編集中の内容と GitHub 側の更新が同じ箇所でぶつかった場合に、残す内容を選んでもらう。
 * remoteSha が空のときはファイルが GitHub から消えているので、上書きできない。
 */
export function GitHubConflictModal({
  conflict,
  isSaving,
  onLoadRemote,
  onOverwrite,
  onResolve,
  onClose,
}: GitHubConflictModalProps) {
  const hasRemote = Boolean(conflict.remoteSha);
  const segments = conflict.segments;
  const [choices, setChoices] = useState<Record<number, Choice>>({});

  const conflictIndexes = useMemo(
    () => (segments ?? []).flatMap((s, i) => (s.conflict ? [i] : [])),
    [segments]
  );
  const allChosen = conflictIndexes.every((i) => choices[i]);

  const resolved = () =>
    (segments ?? [])
      .map((s, i) => (s.conflict ? (choices[i] === 'ours' ? s.ours : s.theirs) ?? '' : s.text ?? ''))
      .join('');

  return (
    <div className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4">
      <div className="bg-card text-foreground rounded-2xl shadow-2xl max-w-4xl w-full max-h-[85vh] flex flex-col border border-border overflow-hidden">
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border">
          <div className="flex items-start gap-2.5 min-w-0">
            <AlertTriangle className="size-5 text-amber-500 shrink-0 mt-0.5" />
            <div className="min-w-0">
              <h3 className="font-bold text-sm">GitHub 側の更新と衝突しました</h3>
              <p className="text-xs text-muted-foreground mt-0.5 break-words">{conflict.message}</p>
            </div>
          </div>
          <button type="button" onClick={onClose} aria-label="閉じる" className="p-1 rounded-lg text-muted-foreground hover:text-foreground cursor-pointer">
            <X className="size-5" />
          </button>
        </div>

        {hasRemote && (
          <div className="flex-1 overflow-auto p-4 space-y-4">
            {conflictIndexes.map((index, n) => {
              const segment = segments![index];
              const options: Array<{ key: Choice; label: string; text: string }> = [
                { key: 'theirs', label: 'GitHub の内容', text: segment.theirs ?? '' },
                { key: 'ours', label: '編集中の内容', text: segment.ours ?? '' },
              ];
              return (
                <div key={index} className="space-y-1.5">
                  <p className="text-xs font-semibold">
                    衝突 {n + 1} / {conflictIndexes.length}
                  </p>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                    {options.map((option) => {
                      const selected = choices[index] === option.key;
                      return (
                        <button
                          key={option.key}
                          type="button"
                          aria-pressed={selected}
                          onClick={() => setChoices((prev) => ({ ...prev, [index]: option.key }))}
                          className={`text-left rounded-xl border p-3 transition-colors cursor-pointer min-w-0 ${
                            selected ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted/50'
                          }`}
                        >
                          <span className="flex items-center gap-1 text-[11px] font-semibold text-muted-foreground mb-1">
                            {selected && <Check className="size-3 text-primary" />}
                            {option.label}
                          </span>
                          <pre className="text-xs font-mono whitespace-pre-wrap break-words">
                            {option.text || '（削除）'}
                          </pre>
                        </button>
                      );
                    })}
                  </div>
                </div>
              );
            })}

            <details open={conflictIndexes.length === 0}>
              <summary className="text-xs font-semibold cursor-pointer">ファイル全体の差分</summary>
              <div className="pt-2">
                <DiffViewer oldText={conflict.remote} newText={conflict.mine} oldTitle="GitHub の内容" newTitle="編集中の内容" />
              </div>
            </details>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-end gap-2 px-5 py-3 border-t border-border">
          <button
            type="button"
            onClick={onClose}
            className="px-4 py-2 rounded-xl text-xs font-semibold hover:bg-muted transition-colors cursor-pointer"
          >
            編集に戻る
          </button>
          {hasRemote && (
            <>
              <button
                type="button"
                onClick={onLoadRemote}
                disabled={isSaving}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-border bg-background hover:bg-muted text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
              >
                <Download className="size-3.5" />
                <span>GitHub の内容を読み込む（編集を破棄）</span>
              </button>
              <button
                type="button"
                onClick={onOverwrite}
                disabled={isSaving}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-rose-300 dark:border-rose-900 text-rose-600 dark:text-rose-400 hover:bg-rose-50 dark:hover:bg-rose-950/40 text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
              >
                <Upload className="size-3.5" />
                <span>編集中の内容で上書き</span>
              </button>
              {conflictIndexes.length > 0 && (
                <button
                  type="button"
                  onClick={() => onResolve(resolved())}
                  disabled={isSaving || !allChosen}
                  className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
                >
                  {isSaving ? <Loader2 className="size-3.5 animate-spin" /> : <Check className="size-3.5" />}
                  <span>選択した内容でコミット</span>
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
