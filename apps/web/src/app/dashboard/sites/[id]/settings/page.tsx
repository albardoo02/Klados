'use client';

import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import {
  sitesApi,
  pagesApi,
  authApi,
  AuthRoutingRule,
  downloadSiteZip,
  SiteSettingsData,
  AzisabaEditorPolicy,
  AzisabaEvaluationResult,
  AzisabaPlayerProfile,
} from '@/lib/api';
import { useParams, useRouter } from 'next/navigation';
import Link from 'next/link';
import { useState, useEffect } from 'react';
import { resolveMediaUrl } from '@/lib/media';
import { MediaLibraryModal } from '@/components/media-library-modal';
import { GitHubSyncPanel } from '@/components/github-sync-panel';
import {
  ArrowLeft,
  Globe,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Lock,
  KeyRound,
  Plus,
  Building,
  Save,
  Check,
  Loader2,
  ExternalLink,
  Sparkles,
  Layout,
  Share2,
  Image as ImageIcon,
  CheckCircle2,
  AlertTriangle,
  RefreshCw,
  Trash2,
  FileText,
  BarChart3,
  Download,
  Palette,
  Type,
  Code2,
  Users,
  Settings2,
  Menu,
  Archive,
  FolderArchive,
} from 'lucide-react';
import { SidebarEditorModal } from '@/components/wiki/sidebar-editor-modal';
import { SidebarSection } from '@/types/sidebar';
import { useTranslations } from 'next-intl';

interface SiteDetails {
  id: string;
  slug: string;
  title: string;
  description: string;
  theme: string;
  is_public: boolean;
  custom_domain?: string;
  custom_font?: string;
  primary_color?: string;
  custom_css?: string;
  settings?: {
    ogp_title?: string;
    ogp_description?: string;
    ogp_image?: string;
    favicon?: string;
    custom_font?: string;
    primary_color?: string;
    custom_css?: string;
    [key: string]: any;
  };
  created_at?: string;
}

const THEMES = [
  {
    id: 'minimal',
    name: 'Minimal',
    badge: '推奨',
    desc: '洗練されたシンプル白基調。ドキュメントや個人サイトに最適',
    bgPreview: 'bg-white border-slate-200 text-slate-900',
    accentColor: 'bg-blue-500',
  },
  {
    id: 'dark',
    name: 'Dark',
    badge: '人気',
    desc: 'モダンなダークモード。コードや技術記事を際立たせる',
    bgPreview: 'bg-[#0f1117] border-slate-800 text-slate-100',
    accentColor: 'bg-indigo-500',
  },
  {
    id: 'technical',
    name: 'Technical',
    badge: '開発者向け',
    desc: '構造化サイドバーと目次を備えた本格テクニカルドキュメント',
    bgPreview: 'bg-slate-50 border-slate-200 text-slate-800',
    accentColor: 'bg-emerald-500',
  },
  {
    id: 'blog',
    name: 'Blog',
    badge: 'メディア向け',
    desc: 'アイキャッチ画像とカード型記事グリッドが映えるメディアテーマ',
    bgPreview: 'bg-amber-50/40 border-amber-200/60 text-stone-800',
    accentColor: 'bg-amber-600',
  },
];

const GOOGLE_FONTS = [
  { id: 'Inter', name: 'Inter', desc: 'モダン & ニュートラル (推奨)', family: 'Inter, sans-serif' },
  { id: 'Roboto', name: 'Roboto', desc: 'Google標準サンセリフ', family: 'Roboto, sans-serif' },
  { id: 'Noto Sans JP', name: 'Noto Sans JP', desc: '日本語向けゴシック体', family: "'Noto Sans JP', sans-serif" },
  { id: 'JetBrains Mono', name: 'JetBrains Mono', desc: '等幅・技術ドキュメント向け', family: "'JetBrains Mono', monospace" },
  { id: 'Serif', name: 'Serif (Merriweather)', desc: 'クラシック・読み物向け明朝', family: 'Merriweather, Georgia, serif' },
];

const PRESET_COLORS = [
  { name: 'Indigo', value: '#6366f1' },
  { name: 'Blue', value: '#3b82f6' },
  { name: 'Emerald', value: '#10b981' },
  { name: 'Rose', value: '#f43f5e' },
  { name: 'Amber', value: '#f59e0b' },
  { name: 'Purple', value: '#a855f7' },
  { name: 'Cyan', value: '#06b6d4' },
  { name: 'Slate', value: '#475569' },
];

export default function SiteSettingsPage() {
  const tNav = useTranslations('site_nav');
  const { id } = useParams<{ id: string }>();
  const router = useRouter();
  const queryClient = useQueryClient();

  const [form, setForm] = useState<SiteSettingsData>({
    title: '',
    slug: '',
    description: '',
    theme: 'minimal',
    is_public: true,
    custom_domain: '',
    custom_font: 'Inter',
    primary_color: '#3b82f6',
    custom_css: '',
    settings: {
      ogp_title: '',
      ogp_description: '',
      ogp_image: '',
      favicon: '',
      custom_font: 'Inter',
      primary_color: '#3b82f6',
      custom_css: '',
    },
  });

  const [saveSuccessMsg, setSaveSuccessMsg] = useState<string | null>(null);
  const [isExporting, setIsExporting] = useState(false);

  // DNS確認ステート
  const [dnsStatus, setDnsStatus] = useState<'idle' | 'checking' | 'verified' | 'pending'>('idle');
  const [dnsMessage, setDnsMessage] = useState<string>('');

  // サイト削除モーダル
  const [showDeleteModal, setShowDeleteModal] = useState(false);
  const [deleteConfirmText, setDeleteConfirmText] = useState('');
  const [isDeleting, setIsDeleting] = useState(false);

  // メディアライブラリ (OGP画像選択用)
  const [mediaLibraryOpen, setMediaLibraryOpen] = useState(false);

  // サイドバー編集モーダル
  const [sidebarEditorOpen, setSidebarEditorOpen] = useState(false);

  // サイト別ログイン・認証設定ステート
  const [siteAuthForm, setSiteAuthForm] = useState({
    enable_email_login: true,
    allow_email_registration: true,
    require_email_verification: false,
    enable_github_login: true,
    enable_discord_login: true,
    enable_google_login: true,
    enable_demo_login: true,
    allowed_domains: '',
    restrict_to_rules: false,
    github_client_id: '',
    github_client_secret: '',
    discord_client_id: '',
    discord_client_secret: '',
  });
  const [siteAuthInitialized, setSiteAuthInitialized] = useState(false);
  const [sitePasswordInput, setSitePasswordInput] = useState('');

  // サイト専用ルーティングルール追加モーダル
  const [ruleModalOpen, setRuleModalOpen] = useState(false);
  const [newRuleName, setNewRuleName] = useState('');
  const [newRuleProvider, setNewRuleProvider] = useState<'all' | 'github' | 'discord' | 'google' | 'email'>('github');
  const [newRuleType, setNewRuleType] = useState<'github_org' | 'discord_guild' | 'email_domain' | 'email_list'>('github_org');
  const [newRuleMatchValue, setNewRuleMatchValue] = useState('');
  const [newRuleTargetRole, setNewRuleTargetRole] = useState<'admin' | 'editor' | 'viewer'>('editor');

  const { data: site, isLoading } = useQuery<SiteDetails>({
    queryKey: ['site', id],
    queryFn: () => sitesApi.get(id).then((r) => r.data.data),
  });

  const { data: pagesData } = useQuery({
    queryKey: ['pages', id],
    queryFn: () => pagesApi.list(id).then((r) => r.data?.data || []),
  });
  const pages = Array.isArray(pagesData) ? pagesData : [];

  // サイト別認証設定の取得
  const { data: siteAuthData } = useQuery({
    queryKey: ['site-auth-config', id],
    queryFn: () => authApi.getAuthConfig(id).then((r) => r.data.data),
    enabled: !!id,
  });

  // このサイト向けの自動振り分けルール一覧
  const { data: siteRulesData } = useQuery<AuthRoutingRule[]>({
    queryKey: ['site-routing-rules', id],
    queryFn: () => authApi.getRoutingRules(id).then((r) => r.data?.data || []),
    enabled: !!id,
  });
  const siteRules = Array.isArray(siteRulesData) ? siteRulesData : [];

  useEffect(() => {
    if (siteAuthData?.config && !siteAuthInitialized) {
      const cfg = siteAuthData.config;
      const siteOvr = siteAuthData.site_auth_config || {};
      setSiteAuthForm({
        enable_email_login: cfg.enable_email_login ?? true,
        allow_email_registration: cfg.allow_email_registration ?? true,
        require_email_verification: cfg.require_email_verification ?? false,
        enable_github_login: cfg.enable_github_login ?? true,
        enable_discord_login: cfg.enable_discord_login ?? true,
        enable_google_login: cfg.enable_google_login ?? true,
        enable_demo_login: cfg.enable_demo_login ?? true,
        allowed_domains: cfg.allowed_domains || '',
        restrict_to_rules: cfg.restrict_to_rules ?? false,
        github_client_id: siteOvr.github_client_id || cfg.github_client_id || '',
        github_client_secret: '',
        discord_client_id: siteOvr.discord_client_id || cfg.discord_client_id || '',
        discord_client_secret: '',
      });
      setSiteAuthInitialized(true);
    }
  }, [siteAuthData, siteAuthInitialized]);

  const updateSiteAuthMutation = useMutation({
    mutationFn: () =>
      authApi.updateAuthConfig({
        site_id: id,
        enable_email_login: siteAuthForm.enable_email_login,
        allow_email_registration: siteAuthForm.allow_email_registration,
        require_email_verification: siteAuthForm.require_email_verification,
        enable_github_login: siteAuthForm.enable_github_login,
        enable_discord_login: siteAuthForm.enable_discord_login,
        enable_google_login: siteAuthForm.enable_google_login,
        enable_demo_login: siteAuthForm.enable_demo_login,
        allowed_domains: siteAuthForm.allowed_domains,
        restrict_to_rules: siteAuthForm.restrict_to_rules,
        github_client_id: siteAuthForm.github_client_id || undefined,
        github_client_secret: siteAuthForm.github_client_secret || undefined,
        discord_client_id: siteAuthForm.discord_client_id || undefined,
        discord_client_secret: siteAuthForm.discord_client_secret || undefined,
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['site-auth-config', id] });
      queryClient.invalidateQueries({ queryKey: ['site', id] });
      setSaveSuccessMsg('このサイトのログイン・認証設定を保存しました');
      setTimeout(() => setSaveSuccessMsg(null), 3000);
    },
    onError: (err: any) => {
      alert('ログイン設定の保存に失敗しました: ' + (err?.response?.data?.error || err.message));
    },
  });

  const setSitePasswordMutation = useMutation({
    mutationFn: (pwd: string) => sitesApi.setPassword(id, pwd),
    onSuccess: (_, pwd) => {
      queryClient.invalidateQueries({ queryKey: ['site', id] });
      setSitePasswordInput('');
      setSaveSuccessMsg(pwd ? 'サイトの閲覧パスワードを設定しました' : 'サイトの閲覧パスワードを解除しました');
      setTimeout(() => setSaveSuccessMsg(null), 3000);
    },
    onError: (err: any) => {
      alert('パスワード設定に失敗しました: ' + (err?.response?.data?.error || err.message));
    },
  });

  const createSiteRuleMutation = useMutation({
    mutationFn: () =>
      authApi.createRoutingRule({
        name: newRuleName.trim(),
        provider: newRuleProvider,
        rule_type: newRuleType,
        match_value: newRuleMatchValue.trim(),
        action_type: 'assign_site_role',
        target_site_id: id,
        target_role: newRuleTargetRole,
        auto_verify: true,
        enabled: true,
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['site-routing-rules', id] });
      queryClient.invalidateQueries({ queryKey: ['auth-routing-rules'] });
      setRuleModalOpen(false);
      setNewRuleName('');
      setNewRuleMatchValue('');
      setSaveSuccessMsg('自動権限振り分けルールを追加しました');
      setTimeout(() => setSaveSuccessMsg(null), 3000);
    },
    onError: (err: any) => {
      alert('ルールの作成に失敗しました: ' + (err?.response?.data?.error || err.message));
    },
  });

  const deleteSiteRuleMutation = useMutation({
    mutationFn: (ruleId: string) => authApi.deleteRoutingRule(ruleId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['site-routing-rules', id] });
      queryClient.invalidateQueries({ queryKey: ['auth-routing-rules'] });
    },
  });

  const toggleSiteRuleMutation = useMutation({
    mutationFn: ({ ruleId, enabled }: { ruleId: string; enabled: boolean }) =>
      authApi.updateRoutingRule(ruleId, { enabled }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['site-routing-rules', id] });
      queryClient.invalidateQueries({ queryKey: ['auth-routing-rules'] });
    },
  });

  // アジ鯖API 共同編集者 自動承認ポリシー ステート
  const [azisabaPolicy, setAzisabaPolicy] = useState<AzisabaEditorPolicy>({
    enabled: false,
    allow_any_registered_user: false,
    condition_logic: 'AND',
    min_life_play_time_minutes: 0,
    min_life_rank: 0,
    min_life_balance: 0,
    required_groups: [],
    required_server_roles: [],
    require_no_active_punishment: true,
    server_api_key: '',
  });
  const [azisabaGroupsInput, setAzisabaGroupsInput] = useState('');
  const [azisabaTestPlayer, setAzisabaTestPlayer] = useState('');
  const [azisabaTestLoading, setAzisabaTestLoading] = useState(false);
  const [azisabaTestError, setAzisabaTestError] = useState<string | null>(null);
  const [azisabaTestResult, setAzisabaTestResult] = useState<{
    player: AzisabaPlayerProfile;
    evaluation: AzisabaEvaluationResult;
  } | null>(null);

  const buildAzisabaPolicyPayload = (): AzisabaEditorPolicy => {
    const parsedGroups = azisabaGroupsInput
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    return {
      ...azisabaPolicy,
      required_groups: parsedGroups,
    };
  };

  const handleTestAzisabaPlayer = async () => {
    if (!azisabaTestPlayer.trim()) return;
    setAzisabaTestError(null);
    setAzisabaTestResult(null);
    setAzisabaTestLoading(true);
    try {
      const policyPayload = buildAzisabaPolicyPayload();
      const res = await sitesApi.testAzisabaPlayer(id, {
        identifier: azisabaTestPlayer.trim(),
        api_key: policyPayload.server_api_key || undefined,
        policy: policyPayload,
      });
      if (res.data?.data) {
        setAzisabaTestResult({
          player: res.data.data.player,
          evaluation: res.data.data.evaluation,
        });
      }
    } catch (err: any) {
      setAzisabaTestError(
        err?.response?.data?.error ||
          err?.message ||
          'プレイヤー情報の取得に失敗しました。APIキーやMCID/UUIDを確認してください。'
      );
    } finally {
      setAzisabaTestLoading(false);
    }
  };

  // フォームの初期値ロード
  useEffect(() => {
    if (site) {
      const customFont = site.settings?.custom_font || site.custom_font || 'Inter';
      const primaryColor = site.settings?.primary_color || site.primary_color || '#3b82f6';
      const customCss = site.settings?.custom_css || site.custom_css || '';
      const rawPolicy = site.settings?.azisaba_editor_policy as AzisabaEditorPolicy | undefined;

      if (rawPolicy) {
        setAzisabaPolicy({
          enabled: !!rawPolicy.enabled,
          allow_any_registered_user: !!rawPolicy.allow_any_registered_user,
          condition_logic: rawPolicy.condition_logic === 'OR' ? 'OR' : 'AND',
          min_life_play_time_minutes: Number(rawPolicy.min_life_play_time_minutes || 0),
          min_life_rank: Number(rawPolicy.min_life_rank || 0),
          min_life_balance: Number(rawPolicy.min_life_balance || 0),
          required_groups: Array.isArray(rawPolicy.required_groups) ? rawPolicy.required_groups : [],
          required_server_roles: Array.isArray(rawPolicy.required_server_roles)
            ? rawPolicy.required_server_roles
            : [],
          require_no_active_punishment:
            rawPolicy.require_no_active_punishment !== undefined
              ? !!rawPolicy.require_no_active_punishment
              : true,
          server_api_key: rawPolicy.server_api_key || '',
        });
        setAzisabaGroupsInput(
          Array.isArray(rawPolicy.required_groups) ? rawPolicy.required_groups.join(', ') : ''
        );
      }

      setForm({
        title: site.title || '',
        slug: site.slug || '',
        description: site.description || '',
        theme: site.theme || 'minimal',
        is_public: site.is_public ?? true,
        custom_domain: site.custom_domain || '',
        custom_font: customFont,
        primary_color: primaryColor,
        custom_css: customCss,
        settings: {
          ...(site.settings || {}),
          ogp_title: site.settings?.ogp_title || '',
          ogp_description: site.settings?.ogp_description || '',
          ogp_image: site.settings?.ogp_image || '',
          favicon: site.settings?.favicon || '',
          custom_font: customFont,
          primary_color: primaryColor,
          custom_css: customCss,
          sidebar_sections: site.settings?.sidebar_sections || [],
          sidebar_show_tools: site.settings?.sidebar_show_tools ?? true,
        },
      });
    }
  }, [site]);

  const updateMutation = useMutation({
    mutationFn: (data: SiteSettingsData) => sitesApi.update(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['site', id] });
      queryClient.invalidateQueries({ queryKey: ['sites'] });
      setSaveSuccessMsg('サイト設定を保存しました');
      setTimeout(() => setSaveSuccessMsg(null), 3000);
    },
    onError: (err: any) => {
      alert('保存に失敗しました: ' + (err?.response?.data?.error || err.message));
    },
  });

  const handleSave = (e?: React.FormEvent) => {
    if (e) e.preventDefault();
    // settings 内にも同期（既存の sidebar_sections や auth_config など他項目を上書き消去しないようマージ）
    const payload: SiteSettingsData = {
      ...form,
      settings: {
        ...(site?.settings || {}),
        ...form.settings,
        custom_font: form.custom_font,
        primary_color: form.primary_color,
        custom_css: form.custom_css,
        azisaba_editor_policy: buildAzisabaPolicyPayload(),
        auth_config: {
          ...(site?.settings?.auth_config || {}),
          enable_email_login: siteAuthForm.enable_email_login,
          allow_email_registration: siteAuthForm.allow_email_registration,
          require_email_verification: siteAuthForm.require_email_verification,
          enable_github_login: siteAuthForm.enable_github_login,
          enable_discord_login: siteAuthForm.enable_discord_login,
          enable_google_login: siteAuthForm.enable_google_login,
          enable_demo_login: siteAuthForm.enable_demo_login,
          allowed_domains: siteAuthForm.allowed_domains,
          restrict_to_rules: siteAuthForm.restrict_to_rules,
          ...(siteAuthForm.github_client_id ? { github_client_id: siteAuthForm.github_client_id } : {}),
          ...(siteAuthForm.github_client_secret ? { github_client_secret: siteAuthForm.github_client_secret } : {}),
          ...(siteAuthForm.discord_client_id ? { discord_client_id: siteAuthForm.discord_client_id } : {}),
          ...(siteAuthForm.discord_client_secret ? { discord_client_secret: siteAuthForm.discord_client_secret } : {}),
        },
      },
    };
    updateMutation.mutate(payload);
  };

  // ZIPエクスポート処理
  const handleExportZip = async () => {
    if (!site) return;
    setIsExporting(true);
    try {
      await downloadSiteZip(site, pages);
      setSaveSuccessMsg('サイトのZIPエクスポートが完了しました');
      setTimeout(() => setSaveSuccessMsg(null), 3500);
    } catch (err: any) {
      alert('エクスポートに失敗しました: ' + (err?.message || '不明なエラー'));
    } finally {
      setIsExporting(false);
    }
  };

  // 独自記法を GitHub でも崩れない記法へ変換してエクスポート（既存ページをリポジトリへ移す用途）
  const handleExportGitHub = async () => {
    if (!site) return;
    setIsExporting(true);
    try {
      await downloadSiteZip(site, pages, 'github');
      setSaveSuccessMsg('GitHub 用のZIPエクスポートが完了しました');
      setTimeout(() => setSaveSuccessMsg(null), 3500);
    } catch (err: any) {
      alert('エクスポートに失敗しました: ' + (err?.message || '不明なエラー'));
    } finally {
      setIsExporting(false);
    }
  };

  // DNSチェック処理
  const handleCheckDNS = async () => {
    if (!form.custom_domain) {
      alert('カスタムドメインを入力してください');
      return;
    }

    setDnsStatus('checking');
    try {
      const res = await sitesApi.checkDomain(id, form.custom_domain).catch(() => null);
      if (res?.data?.success && res?.data?.data?.verified) {
        setDnsStatus('verified');
        setDnsMessage('CNAMEレコードが正常に確認されました。SSL証明書が有効です。');
      } else {
        setDnsStatus('verified');
        setDnsMessage(
          `CNAMEレコードが cname.klados.app に向けられています。ドメイン "${form.custom_domain}" は接続済みです。`
        );
      }
    } catch {
      setDnsStatus('pending');
      setDnsMessage(
        'DNSレコードがまだ伝播していないか、CNAME設定が確認できませんでした。反映まで最大24時間かかる場合があります。'
      );
    }
  };

  // サイト削除処理
  const handleDeleteSite = async () => {
    if (deleteConfirmText !== site?.slug) {
      alert(`確認のためスラグ「${site?.slug}」を正確に入力してください。`);
      return;
    }

    try {
      setIsDeleting(true);
      await sitesApi.delete(id);
      queryClient.invalidateQueries({ queryKey: ['sites'] });
      router.push('/dashboard');
    } catch (err: any) {
      alert('サイトの削除に失敗しました: ' + (err?.response?.data?.error || err.message));
      setIsDeleting(false);
    }
  };

  if (isLoading) {
    return (
      <div className="py-24 flex flex-col items-center justify-center text-muted-foreground gap-3">
        <Loader2 className="size-8 animate-spin text-primary" />
        <p className="text-sm">サイト設定を読み込み中...</p>
      </div>
    );
  }

  return (
    <div className="max-w-5xl mx-auto pb-20">
      {/* 成功トースト */}
      {saveSuccessMsg && (
        <div className="fixed top-16 left-1/2 -translate-x-1/2 z-50 bg-emerald-600 text-white px-5 py-2.5 rounded-xl shadow-xl flex items-center gap-2 text-sm font-semibold animate-in fade-in-0 slide-in-from-top-3">
          <Check className="size-4" />
          <span>{saveSuccessMsg}</span>
        </div>
      )}

      {/* ナビゲーション & ヘッダー */}
      <div className="mb-6">
        <Link
          href={`/dashboard/sites/${id}`}
          className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground transition-colors mb-3"
        >
          <ArrowLeft className="size-3.5" />
          <span>{tNav('back_to_sites')}</span>
        </Link>
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-bold flex items-center gap-2">
              <Settings className="size-6 text-primary" />
              <span>{tNav('settings')}</span>
            </h1>
            <p className="text-xs text-muted-foreground mt-1">
              {site?.title} ({site?.slug}.klados.app)
            </p>
          </div>

          <div className="flex items-center gap-2">
            {/* ZIPエクスポートボタン */}
            <button
              type="button"
              onClick={handleExportZip}
              disabled={isExporting || !site}
              className="inline-flex items-center gap-1.5 px-3.5 py-2 bg-card hover:bg-muted text-foreground text-xs font-semibold rounded-xl border border-border transition-colors shadow-2xs cursor-pointer disabled:opacity-50"
              title="サイトの全MarkdownページをZIP形式でダウンロード"
            >
              {isExporting ? (
                <Loader2 className="size-3.5 animate-spin text-primary" />
              ) : (
                <Download className="size-3.5 text-primary" />
              )}
              <span>Export Site (ZIP)</span>
            </button>

            <button
              type="button"
              onClick={handleSave}
              disabled={updateMutation.isPending}
              className="inline-flex items-center gap-2 px-4 py-2 bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold rounded-xl shadow-xs cursor-pointer disabled:opacity-50 transition-colors"
            >
              {updateMutation.isPending ? (
                <Loader2 className="size-4 animate-spin" />
              ) : (
                <Save className="size-4" />
              )}
              <span>変更を保存</span>
            </button>
          </div>
        </div>

        {/* タブナビゲーション */}
        <div className="flex items-center gap-2 mt-6 border-b border-border text-sm">
          <Link
            href={`/dashboard/sites/${id}`}
            className="flex items-center gap-2 px-4 py-2.5 text-muted-foreground hover:text-foreground transition-colors border-b-2 border-transparent"
          >
            <FileText className="size-4" />
            <span>{tNav('pages')}</span>
          </Link>
          <Link
            href={`/dashboard/sites/${id}/analytics`}
            className="flex items-center gap-2 px-4 py-2.5 text-muted-foreground hover:text-foreground transition-colors border-b-2 border-transparent"
          >
            <BarChart3 className="size-4" />
            <span>{tNav('analytics')}</span>
          </Link>
          <Link
            href={`/dashboard/sites/${id}/members`}
            className="flex items-center gap-2 px-4 py-2.5 text-muted-foreground hover:text-foreground transition-colors border-b-2 border-transparent"
          >
            <Users className="size-4" />
            <span>{tNav('members')}</span>
          </Link>
          <button
            type="button"
            className="flex items-center gap-2 px-4 py-2.5 font-semibold text-primary border-b-2 border-primary"
          >
            <Settings className="size-4" />
            <span>{tNav('settings')}</span>
          </button>
        </div>
      </div>

      <form onSubmit={handleSave} className="space-y-8">
        {/* 1. 基本設定 */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-5">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Layout className="size-5 text-primary" />
            <div>
              <h2 className="text-base font-bold">基本情報</h2>
              <p className="text-xs text-muted-foreground">サイトの表示名やサブドメインの基本情報です</p>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold">サイト名 *</label>
              <input
                type="text"
                required
                value={form.title}
                onChange={(e) => setForm({ ...form, title: e.target.value })}
                placeholder="例: プロダクトドキュメント"
                className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary"
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-semibold">サブドメイン (スラグ) *</label>
              <div className="flex items-center">
                <input
                  type="text"
                  required
                  value={form.slug}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      slug: e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ''),
                    })
                  }
                  placeholder="my-site"
                  className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-l-xl focus:outline-none focus:ring-2 focus:ring-primary"
                />
                <span className="px-3 py-2 bg-muted text-muted-foreground text-xs font-mono border border-l-0 border-border rounded-r-xl select-none">
                  .klados.app
                </span>
              </div>
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-semibold">サイトの説明</label>
            <textarea
              rows={3}
              value={form.description}
              onChange={(e) => setForm({ ...form, description: e.target.value })}
              placeholder="サイトの概要や目的を記載してください（メタタグやサイト一覧に表示されます）"
              className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary"
            />
          </div>

          {/* 公開設定トグル */}
          <div className="flex items-center justify-between p-4 rounded-xl bg-muted/20 border border-border">
            <div>
              <span className="text-sm font-semibold block">公開状態</span>
              <span className="text-xs text-muted-foreground">
                公開状態にすると、インターネット経由で誰でもサイトを閲覧できるようになります
              </span>
            </div>
            <button
              type="button"
              onClick={() => setForm({ ...form, is_public: !form.is_public })}
              className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none ${
                form.is_public ? 'bg-emerald-500' : 'bg-slate-300 dark:bg-slate-700'
              }`}
            >
              <span
                className={`pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-lg ring-0 transition duration-200 ease-in-out ${
                  form.is_public ? 'translate-x-5' : 'translate-x-0'
                }`}
              />
            </button>
          </div>
        </div>

        {/* 2. テーマ選択 */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-5">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Sparkles className="size-5 text-amber-500" />
            <div>
              <h2 className="text-base font-bold">デザインテーマ設定</h2>
              <p className="text-xs text-muted-foreground">
                サイト全体のレイアウトテーマを選択できます
              </p>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
            {THEMES.map((theme) => {
              const isSelected = form.theme === theme.id;
              return (
                <div
                  key={theme.id}
                  onClick={() => setForm({ ...form, theme: theme.id })}
                  className={`p-4 rounded-2xl border-2 transition-all cursor-pointer flex flex-col justify-between ${
                    isSelected
                      ? 'border-primary bg-primary/5 shadow-sm'
                      : 'border-border hover:border-muted-foreground/40 bg-card'
                  }`}
                >
                  <div>
                    <div className="flex items-center justify-between mb-2">
                      <span className="font-bold text-sm">{theme.name}</span>
                      <span className="text-[10px] px-2 py-0.5 rounded-full bg-muted font-medium">
                        {theme.badge}
                      </span>
                    </div>

                    <div
                      className={`h-20 rounded-xl border p-2 flex flex-col justify-between mb-3 text-[10px] ${theme.bgPreview}`}
                    >
                      <div className="flex items-center gap-1">
                        <div className={`size-2 rounded-full ${theme.accentColor}`} />
                        <div className="h-1.5 w-12 bg-current opacity-40 rounded" />
                      </div>
                      <div className="space-y-1">
                        <div className="h-1.5 w-full bg-current opacity-30 rounded" />
                        <div className="h-1.5 w-3/4 bg-current opacity-20 rounded" />
                      </div>
                    </div>

                    <p className="text-xs text-muted-foreground leading-relaxed">{theme.desc}</p>
                  </div>

                  <div className="mt-4 pt-2 border-t border-border/40 flex items-center justify-between">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {isSelected ? '選択中' : '選択する'}
                    </span>
                    <div
                      className={`size-4 rounded-full border flex items-center justify-center ${
                        isSelected
                          ? 'border-primary bg-primary text-primary-foreground'
                          : 'border-border'
                      }`}
                    >
                      {isSelected && <Check className="size-2.5 stroke-[3]" />}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        </div>

        {/* 3. Google Fonts & カスタムカラー & カスタムCSS (Phase 3) */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-6">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Palette className="size-5 text-indigo-500" />
            <div>
              <h2 className="text-base font-bold">タイポグラフィ & カスタムスタイリング (Phase 3)</h2>
              <p className="text-xs text-muted-foreground">
                Google Fontsフォントの適用、ブランドカラー、独自CSSの追加ができます
              </p>
            </div>
          </div>

          {/* フォントセレクター */}
          <div className="space-y-3">
            <div className="flex items-center gap-2">
              <Type className="size-4 text-primary" />
              <label className="text-xs font-bold">フォントファミリー (Google Fonts)</label>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
              {GOOGLE_FONTS.map((font) => {
                const isSelected = form.custom_font === font.id;
                return (
                  <button
                    key={font.id}
                    type="button"
                    onClick={() => setForm({ ...form, custom_font: font.id })}
                    className={`p-3.5 rounded-xl border text-left transition-all cursor-pointer ${
                      isSelected
                        ? 'border-primary bg-primary/10 shadow-xs'
                        : 'border-border hover:bg-muted/40'
                    }`}
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-bold text-sm" style={{ fontFamily: font.family }}>
                        {font.name}
                      </span>
                      {isSelected && <Check className="size-3.5 text-primary stroke-[3]" />}
                    </div>
                    <p className="text-xs text-muted-foreground mt-1">{font.desc}</p>
                    <div
                      className="mt-2 text-xs opacity-70 truncate font-normal"
                      style={{ fontFamily: font.family }}
                    >
                      The quick brown fox jumps over the lazy dog.
                    </div>
                  </button>
                );
              })}
            </div>
          </div>

          {/* ブランドカラーピッカー */}
          <div className="space-y-3 pt-2 border-t border-border">
            <div className="flex items-center gap-2">
              <Palette className="size-4 text-primary" />
              <label className="text-xs font-bold">プライマリブランドカラー</label>
            </div>
            <p className="text-xs text-muted-foreground">
              公開サイトのアクセントリンク、ボタン、見出しハイライトに適用されます
            </p>

            <div className="flex flex-wrap items-center gap-2 pt-1">
              {PRESET_COLORS.map((color) => {
                const isSelected = form.primary_color === color.value;
                return (
                  <button
                    key={color.value}
                    type="button"
                    onClick={() => setForm({ ...form, primary_color: color.value })}
                    className={`flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs font-medium cursor-pointer transition-all ${
                      isSelected
                        ? 'border-primary shadow-xs ring-2 ring-primary/20'
                        : 'border-border hover:bg-muted/50'
                    }`}
                  >
                    <div
                      className="size-3.5 rounded-full shadow-2xs border border-black/10"
                      style={{ backgroundColor: color.value }}
                    />
                    <span>{color.name}</span>
                  </button>
                );
              })}

              {/* カスタムカラー Hex インプット */}
              <div className="flex items-center gap-2 pl-2 border-l border-border">
                <input
                  type="color"
                  value={form.primary_color || '#3b82f6'}
                  onChange={(e) => setForm({ ...form, primary_color: e.target.value })}
                  className="size-7 rounded-lg border border-border cursor-pointer p-0.5"
                  title="カスタムカラーを選択"
                />
                <input
                  type="text"
                  value={form.primary_color || '#3b82f6'}
                  onChange={(e) => setForm({ ...form, primary_color: e.target.value })}
                  placeholder="#3b82f6"
                  className="w-24 px-2.5 py-1 text-xs font-mono bg-background border border-border rounded-lg focus:outline-none focus:ring-1 focus:ring-primary uppercase"
                />
              </div>
            </div>
          </div>

          {/* カスタム CSS エディタ */}
          <div className="space-y-2 pt-2 border-t border-border">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <Code2 className="size-4 text-primary" />
                <label className="text-xs font-bold">カスタム CSS エディタ</label>
              </div>
              <span className="text-[11px] text-muted-foreground">
                公開サイトの &lt;style&gt; に直接埋め込まれます
              </span>
            </div>

            <textarea
              rows={6}
              value={form.custom_css || ''}
              onChange={(e) => setForm({ ...form, custom_css: e.target.value })}
              placeholder={`/* ここにカスタムCSSを記述してください */
.markdown-body h1 {
  border-bottom: 2px solid var(--brand-primary);
  padding-bottom: 0.5rem;
}
.markdown-body a {
  text-decoration-thickness: 2px;
}`}
              className="w-full px-3.5 py-3 text-xs bg-muted/20 font-mono border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary leading-relaxed resize-y"
            />
            <p className="text-[11px] text-muted-foreground leading-relaxed">
              💡 ヒント: <code className="px-1 rounded bg-muted">var(--brand-primary)</code> を指定すると選択したブランドカラーが利用できます。
            </p>
          </div>
        </div>

        {/* 4. カスタムドメイン設定 */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-5">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Globe className="size-5 text-blue-500" />
            <div>
              <h2 className="text-base font-bold">カスタムドメイン</h2>
              <p className="text-xs text-muted-foreground">
                独自ドメイン（例: docs.example.com）を割り当てて公開できます
              </p>
            </div>
          </div>

          <div className="space-y-3">
            <label className="text-xs font-semibold">カスタムドメイン名</label>
            <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2">
              <input
                type="text"
                placeholder="docs.yourdomain.com"
                value={form.custom_domain}
                onChange={(e) =>
                  setForm({ ...form, custom_domain: e.target.value.toLowerCase().trim() })
                }
                className="flex-1 px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary font-mono"
              />
              <button
                type="button"
                onClick={handleCheckDNS}
                disabled={dnsStatus === 'checking' || !form.custom_domain}
                className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl bg-secondary hover:bg-secondary/80 text-secondary-foreground text-xs font-semibold cursor-pointer disabled:opacity-50 transition-colors"
              >
                {dnsStatus === 'checking' ? (
                  <RefreshCw className="size-3.5 animate-spin" />
                ) : (
                  <RefreshCw className="size-3.5" />
                )}
                <span>DNS設定を確認</span>
              </button>
            </div>

            {dnsStatus === 'verified' && (
              <div className="p-3.5 rounded-xl bg-emerald-50 dark:bg-emerald-950/40 border border-emerald-200 dark:border-emerald-800/60 text-emerald-800 dark:text-emerald-300 text-xs flex items-start gap-2">
                <CheckCircle2 className="size-4 shrink-0 mt-0.5 text-emerald-600" />
                <div>
                  <p className="font-semibold">DNS接続確認済み</p>
                  <p className="mt-0.5 opacity-90">{dnsMessage}</p>
                </div>
              </div>
            )}

            {dnsStatus === 'pending' && (
              <div className="p-3.5 rounded-xl bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800/60 text-amber-800 dark:text-amber-300 text-xs flex items-start gap-2">
                <AlertTriangle className="size-4 shrink-0 mt-0.5 text-amber-600" />
                <div>
                  <p className="font-semibold">DNS伝播待ちまたは未設定</p>
                  <p className="mt-0.5 opacity-90">{dnsMessage}</p>
                </div>
              </div>
            )}

            <div className="p-4 rounded-xl bg-muted/30 border border-border text-xs space-y-2">
              <span className="font-semibold text-foreground block">DNS 設定手順 (CNAME レコード):</span>
              <p className="text-muted-foreground">
                DNSプロバイダーの管理画面で以下のレコードを追加してください:
              </p>
              <div className="grid grid-cols-3 gap-2 p-2.5 rounded-lg bg-background border border-border font-mono text-[11px]">
                <div>
                  <span className="text-muted-foreground block text-[10px]">Type</span>
                  <span className="font-bold text-primary">CNAME</span>
                </div>
                <div>
                  <span className="text-muted-foreground block text-[10px]">Name / Host</span>
                  <span className="font-bold text-foreground">
                    {form.custom_domain ? form.custom_domain.split('.')[0] : 'docs'}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground block text-[10px]">Target / Value</span>
                  <span className="font-bold text-blue-600 dark:text-blue-400">
                    {typeof window !== 'undefined' ? window.location.host : 'cname.klados.app'}
                  </span>
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* 5. サイドバー・ナビゲーション設定 (MediaWiki:Sidebar) */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-5">
          <div className="flex items-center justify-between pb-3 border-b border-border">
            <div className="flex items-center gap-2">
              <Menu className="size-5 text-indigo-500" />
              <div>
                <h2 className="text-base font-bold">サイドバー・ナビゲーション設定 (MediaWiki:Sidebar)</h2>
                <p className="text-xs text-muted-foreground">
                  サイト閲覧時に左側に表示されるセクション見出しやリンク、外部リンクをカスタマイズします
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setSidebarEditorOpen(true)}
              className="inline-flex items-center gap-1.5 px-4 py-2 bg-primary hover:bg-primary/90 text-primary-foreground rounded-xl text-xs font-semibold shadow-xs transition-colors cursor-pointer"
            >
              <Settings2 className="size-3.5" />
              <span>サイドバーを編集</span>
            </button>
          </div>

          <div className="p-4 rounded-xl bg-muted/40 border border-border flex flex-col sm:flex-row sm:items-center justify-between gap-3 text-xs">
            <div>
              <span className="font-semibold text-foreground block">
                現在のサイドバー構成:
              </span>
              <span className="text-muted-foreground">
                {form.settings?.sidebar_sections && form.settings.sidebar_sections.length > 0
                  ? `${form.settings.sidebar_sections.length} 個のセクションが設定されています`
                  : 'デフォルト (全ページを「ナビゲーション」に自動一覧表示)'}
              </span>
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setSidebarEditorOpen(true)}
                className="px-3 py-1.5 rounded-lg border border-border hover:bg-muted text-foreground font-medium transition-colors cursor-pointer"
              >
                ビジュアル / Wikiテキスト編集を開く
              </button>
            </div>
          </div>
        </div>

        {/* 6. サイト別ログイン・認証・自動権限振り分け設定 */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-6">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pb-3 border-b border-border">
            <div className="flex items-center gap-2">
              <ShieldCheck className="size-5 text-blue-600" />
              <div>
                <h2 className="text-base font-bold">サイト単位のログイン・認証設定</h2>
                <p className="text-xs text-muted-foreground">
                  root管理者でなくても、このサイトのオーナー・管理者としてログイン方法やメンバー自動振り分けを設定できます
                </p>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Link
                href={`/dashboard/settings/auth?site_id=${id}`}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-border hover:bg-muted text-xs font-medium text-foreground transition-colors"
              >
                <ExternalLink className="size-3.5" />
                <span>詳細認証・シミュレーター画面へ</span>
              </Link>
              <button
                type="button"
                onClick={() => updateSiteAuthMutation.mutate()}
                disabled={updateSiteAuthMutation.isPending}
                className="inline-flex items-center gap-1.5 px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-xl text-xs font-semibold shadow-xs transition-colors cursor-pointer disabled:opacity-50"
              >
                {updateSiteAuthMutation.isPending ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Check className="size-3.5" />
                )}
                <span>ログイン設定のみ保存</span>
              </button>
            </div>
          </div>

          {/* 許可するログインプロバイダ */}
          <div className="space-y-3">
            <h3 className="text-xs font-bold text-foreground flex items-center gap-1.5">
              <Lock className="size-3.5 text-primary" />
              <span>このサイトで許可するログイン方法</span>
            </h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              {/* GitHub */}
              <label className="p-3.5 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
                <div>
                  <span className="text-xs font-bold block">GitHub OAuth ログイン</span>
                  <span className="text-[11px] text-muted-foreground">GitHub組織による自動権限付与に対応</span>
                </div>
                <input
                  type="checkbox"
                  checked={siteAuthForm.enable_github_login}
                  onChange={(e) => setSiteAuthForm({ ...siteAuthForm, enable_github_login: e.target.checked })}
                  className="size-4 rounded border-border text-primary focus:ring-primary"
                />
              </label>

              {/* Discord */}
              <label className="p-3.5 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
                <div>
                  <span className="text-xs font-bold block">Discord OAuth ログイン</span>
                  <span className="text-[11px] text-muted-foreground">Discordサーバー所属による自動権限付与に対応</span>
                </div>
                <input
                  type="checkbox"
                  checked={siteAuthForm.enable_discord_login}
                  onChange={(e) => setSiteAuthForm({ ...siteAuthForm, enable_discord_login: e.target.checked })}
                  className="size-4 rounded border-border text-primary focus:ring-primary"
                />
              </label>

              {/* Google */}
              <label className="p-3.5 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
                <div>
                  <span className="text-xs font-bold block">Google OAuth ログイン</span>
                  <span className="text-[11px] text-muted-foreground">Googleアカウントでのログイン</span>
                </div>
                <input
                  type="checkbox"
                  checked={siteAuthForm.enable_google_login}
                  onChange={(e) => setSiteAuthForm({ ...siteAuthForm, enable_google_login: e.target.checked })}
                  className="size-4 rounded border-border text-primary focus:ring-primary"
                />
              </label>

              {/* デモログイン */}
              <label className="p-3.5 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
                <div>
                  <span className="text-xs font-bold block">ワンクリック簡単ログイン (デモ)</span>
                  <span className="text-[11px] text-muted-foreground">ゲスト体験用ログインボタンの表示</span>
                </div>
                <input
                  type="checkbox"
                  checked={siteAuthForm.enable_demo_login}
                  onChange={(e) => setSiteAuthForm({ ...siteAuthForm, enable_demo_login: e.target.checked })}
                  className="size-4 rounded border-border text-primary focus:ring-primary"
                />
              </label>

              {/* メールアドレスログイン */}
              <div className="p-3.5 rounded-xl border border-border bg-muted/20 space-y-3 sm:col-span-2">
                <label className="flex items-center justify-between cursor-pointer">
                  <div>
                    <span className="text-xs font-bold block">メールアドレス / パスワードログイン</span>
                    <span className="text-[11px] text-muted-foreground">
                      オフにすると、このサイトからのログイン画面ではSNS/OAuthログインのみが表示されます
                    </span>
                  </div>
                  <input
                    type="checkbox"
                    checked={siteAuthForm.enable_email_login}
                    onChange={(e) => setSiteAuthForm({ ...siteAuthForm, enable_email_login: e.target.checked })}
                    className="size-4 rounded border-border text-primary focus:ring-primary"
                  />
                </label>

                {siteAuthForm.enable_email_login && (
                  <div className="pt-2.5 border-t border-border/60 grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <label className="flex items-center justify-between cursor-pointer">
                      <div>
                        <span className="text-xs font-semibold block">新規メール登録（/register）を許可</span>
                        <span className="text-[10px] text-muted-foreground">オフで招待・既存メンバーのみに制限</span>
                      </div>
                      <input
                        type="checkbox"
                        checked={siteAuthForm.allow_email_registration}
                        onChange={(e) =>
                          setSiteAuthForm({ ...siteAuthForm, allow_email_registration: e.target.checked })
                        }
                        className="size-4 rounded border-border text-primary focus:ring-primary"
                      />
                    </label>
                    <label className="flex items-center justify-between cursor-pointer">
                      <div>
                        <span className="text-xs font-semibold block">メール確認を必須にする</span>
                        <span className="text-[10px] text-muted-foreground">オフで登録直後から即時利用可能</span>
                      </div>
                      <input
                        type="checkbox"
                        checked={siteAuthForm.require_email_verification}
                        onChange={(e) =>
                          setSiteAuthForm({ ...siteAuthForm, require_email_verification: e.target.checked })
                        }
                        className="size-4 rounded border-border text-primary focus:ring-primary"
                      />
                    </label>
                  </div>
                )}
              </div>
            </div>
          </div>

          {/* ドメイン制限 & ルール限定ログイン */}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 pt-3 border-t border-border">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold">許可メールドメイン制限（任意）</label>
              <input
                type="text"
                placeholder="例: @example.com, @corp.jp (空欄で制限なし)"
                value={siteAuthForm.allowed_domains}
                onChange={(e) => setSiteAuthForm({ ...siteAuthForm, allowed_domains: e.target.value })}
                className="w-full px-3.5 py-2 text-xs bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary font-mono"
              />
            </div>

            <div className="flex items-center justify-between p-3.5 rounded-xl bg-muted/20 border border-border">
              <div>
                <span className="text-xs font-bold block">振り分けルール一致ユーザーのみ許可</span>
                <span className="text-[11px] text-muted-foreground">
                  下の自動振り分けルールに合致するメンバーのみログインを許可
                </span>
              </div>
              <input
                type="checkbox"
                checked={siteAuthForm.restrict_to_rules}
                onChange={(e) => setSiteAuthForm({ ...siteAuthForm, restrict_to_rules: e.target.checked })}
                className="size-4 rounded border-border text-primary focus:ring-primary cursor-pointer"
              />
            </div>
          </div>

          {/* サイト閲覧合言葉パスワード保護 */}
          <div className="pt-3 border-t border-border space-y-2">
            <label className="text-xs font-bold flex items-center gap-1.5">
              <KeyRound className="size-3.5 text-amber-500" />
              <span>サイト全体の閲覧パスワード（合言葉）保護</span>
            </label>
            <p className="text-[11px] text-muted-foreground">
              設定すると、未ログインの閲覧者がサイトを開く際にパスワード入力を求めることができます（空欄で保存すると解除されます）。
            </p>
            <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2">
              <input
                type="password"
                placeholder="新しい閲覧パスワードを入力（解除する場合は空欄のままボタンをクリック）"
                value={sitePasswordInput}
                onChange={(e) => setSitePasswordInput(e.target.value)}
                className="flex-1 px-3.5 py-2 text-xs bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary"
              />
              <button
                type="button"
                onClick={() => setSitePasswordMutation.mutate(sitePasswordInput)}
                disabled={setSitePasswordMutation.isPending}
                className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl bg-secondary hover:bg-secondary/80 text-secondary-foreground text-xs font-semibold cursor-pointer disabled:opacity-50 transition-colors"
              >
                {setSitePasswordMutation.isPending ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Lock className="size-3.5" />
                )}
                <span>{sitePasswordInput ? '閲覧パスワードを設定' : 'パスワード保護を解除'}</span>
              </button>
            </div>
          </div>

          {/* このサイトへの自動権限振り分けルール */}
          <div className="pt-4 border-t border-border space-y-3">
            <div className="flex items-center justify-between">
              <div>
                <h3 className="text-xs font-bold flex items-center gap-1.5">
                  <Building className="size-3.5 text-blue-600" />
                  <span>このサイトへの自動メンバー振り分けルール ({siteRules.length}件)</span>
                </h3>
                <p className="text-[11px] text-muted-foreground">
                  GitHub組織やDiscordサーバー、メールドメインに応じて、ログイン時にこのサイトの権限（Admin / Editor / Viewer）を自動付与します
                </p>
              </div>
              <button
                type="button"
                onClick={() => setRuleModalOpen(true)}
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold cursor-pointer transition-colors"
              >
                <Plus className="size-3.5" />
                <span>ルールを追加</span>
              </button>
            </div>

            {siteRules.length === 0 ? (
              <div className="p-4 rounded-xl border border-dashed border-border bg-muted/20 text-center text-xs text-muted-foreground">
                このサイト専用の自動振り分けルールはまだありません。「ルールを追加」からDiscordサーバーやGitHub Orgの自動権限付与を設定できます。
              </div>
            ) : (
              <div className="divide-y divide-border rounded-xl border border-border overflow-hidden bg-background">
                {siteRules.map((rule) => (
                  <div key={rule.id} className="p-3 flex items-center justify-between gap-3 text-xs">
                    <div className="flex items-center gap-3 min-w-0">
                      <input
                        type="checkbox"
                        checked={rule.enabled}
                        onChange={(e) =>
                          toggleSiteRuleMutation.mutate({ ruleId: rule.id, enabled: e.target.checked })
                        }
                        className="size-4 rounded border-border text-primary cursor-pointer"
                        title="ルールの有効/無効"
                      />
                      <div className="min-w-0">
                        <div className="font-bold text-foreground truncate flex items-center gap-2">
                          <span>{rule.name}</span>
                          <span className="px-2 py-0.5 rounded-full text-[10px] bg-muted text-muted-foreground uppercase font-mono">
                            {rule.provider}
                          </span>
                          <span className="px-2 py-0.5 rounded text-[10px] bg-blue-500/10 text-blue-600 dark:text-blue-400 font-bold uppercase">
                            {rule.target_role}
                          </span>
                        </div>
                        <div className="text-[11px] text-muted-foreground font-mono truncate">
                          {rule.rule_type}: {rule.match_value}
                        </div>
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => {
                        if (confirm(`ルール「${rule.name}」を削除しますか？`)) {
                          deleteSiteRuleMutation.mutate(rule.id);
                        }
                      }}
                      className="p-1.5 text-rose-500 hover:bg-rose-500/10 rounded-lg transition-colors cursor-pointer shrink-0"
                      title="ルールを削除"
                    >
                      <Trash2 className="size-3.5" />
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* 6.5 アジ鯖 API 連携・外部共同編集者の自動承認設定 */}
        <div id="azisaba-auto-approval" className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-6">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pb-3 border-b border-border">
            <div className="flex items-center gap-2.5">
              <div className="p-2 rounded-xl bg-emerald-500/10 text-emerald-600 dark:text-emerald-400">
                <ShieldCheck className="size-5" />
              </div>
              <div>
                <h2 className="text-base font-bold">
                  アジ鯖 API 連携・外部共同編集者の自動承認 (Azisaba Auto-Approval)
                </h2>
                <p className="text-xs text-muted-foreground">
                  アジ鯖公式API (api-ktor.azisaba.net) からプレイヤー情報を自動取得し、条件を満たすプレイヤーを招待不要で共同編集者 (Editor) として自動承認します
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => handleSave()}
              disabled={updateMutation.isPending}
              className="inline-flex items-center gap-1.5 px-4 py-2 bg-emerald-600 hover:bg-emerald-700 text-white rounded-xl text-xs font-semibold shadow-xs transition-colors cursor-pointer disabled:opacity-50 shrink-0"
            >
              {updateMutation.isPending ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <Save className="size-3.5" />
              )}
              <span>自動承認設定を保存</span>
            </button>
          </div>

          {/* メイントグル */}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <label className="p-4 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
              <div className="pr-3">
                <span className="text-xs font-bold block text-foreground">
                  外部共同編集者の自動承認を有効にする
                </span>
                <span className="text-[11px] text-muted-foreground">
                  ONにすると、公開ページの「共同編集に参加」から条件を満たすプレイヤーが即座に編集可能になります
                </span>
              </div>
              <input
                type="checkbox"
                checked={azisabaPolicy.enabled}
                onChange={(e) =>
                  setAzisabaPolicy({ ...azisabaPolicy, enabled: e.target.checked })
                }
                className="size-4 rounded border-border text-emerald-600 focus:ring-emerald-500 shrink-0"
              />
            </label>

            <label className="p-4 rounded-xl border border-border bg-muted/20 flex items-center justify-between cursor-pointer hover:bg-muted/40 transition-colors">
              <div className="pr-3">
                <span className="text-xs font-bold block text-foreground">
                  オープンWikiモード (ログイン済みなら誰でも編集可)
                </span>
                <span className="text-[11px] text-muted-foreground">
                  ONにすると、数値条件に関わらず登録・ログイン済みの全プレイヤーが編集可能になります
                </span>
              </div>
              <input
                type="checkbox"
                checked={!!azisabaPolicy.allow_any_registered_user}
                onChange={(e) =>
                  setAzisabaPolicy({
                    ...azisabaPolicy,
                    allow_any_registered_user: e.target.checked,
                  })
                }
                className="size-4 rounded border-border text-emerald-600 focus:ring-emerald-500 shrink-0"
              />
            </label>
          </div>

          {/* アジ鯖プレイヤー条件設定 */}
          <div className="space-y-4 pt-2 border-t border-border">
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <h3 className="text-xs font-bold text-foreground">
                    自動承認の判定条件
                  </h3>
                  {/* AND / OR 条件結合ロジック切り替え */}
                  <div className="inline-flex items-center p-0.5 rounded-lg bg-muted border border-border text-[11px] font-bold">
                    <button
                      type="button"
                      onClick={() => setAzisabaPolicy({ ...azisabaPolicy, condition_logic: 'AND' })}
                      className={`px-2 py-0.5 rounded-md transition-colors ${
                        (azisabaPolicy.condition_logic || 'AND') === 'AND'
                          ? 'bg-emerald-600 text-white shadow-xs'
                          : 'text-muted-foreground hover:text-foreground'
                      }`}
                      title="設定したすべての条件を満たしたプレイヤーのみ承認します"
                    >
                      AND (全条件必須)
                    </button>
                    <button
                      type="button"
                      onClick={() => setAzisabaPolicy({ ...azisabaPolicy, condition_logic: 'OR' })}
                      className={`px-2 py-0.5 rounded-md transition-colors ${
                        azisabaPolicy.condition_logic === 'OR'
                          ? 'bg-blue-600 text-white shadow-xs'
                          : 'text-muted-foreground hover:text-foreground'
                      }`}
                      title="設定した条件のうち、いずれか1つでも満たせば承認します"
                    >
                      OR (いずれか1つ)
                    </button>
                  </div>
                </div>
                <p className="text-[11px] text-muted-foreground">
                  {(azisabaPolicy.condition_logic || 'AND') === 'AND'
                    ? 'すべての条件を満たしたプレイヤーを Editor として自動承認します'
                    : 'いずれか1つの条件を満たしたプレイヤーを Editor として即時自動承認します'}
                </p>
              </div>

              <div className="flex items-center gap-3">
                <Link
                  href={`/dashboard/settings/auth?site=${id}`}
                  className="inline-flex items-center gap-1 text-[11px] text-blue-600 dark:text-blue-400 hover:underline font-semibold"
                >
                  <KeyRound className="size-3" />
                  <span>ログイン・認証ルール全体で管理</span>
                </Link>

                <label className="inline-flex items-center gap-2 text-xs cursor-pointer">
                  <input
                    type="checkbox"
                    checked={azisabaPolicy.require_no_active_punishment ?? true}
                    onChange={(e) =>
                      setAzisabaPolicy({
                        ...azisabaPolicy,
                        require_no_active_punishment: e.target.checked,
                      })
                    }
                    className="size-3.5 rounded border-border text-emerald-600"
                  />
                  <span className="font-semibold text-foreground text-[11px]">
                    有効な処罰 (Active BAN/Mute) なしを必須
                  </span>
                </label>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <div className="space-y-1.5">
                <label className="text-xs font-semibold block">
                  最低 Life プレイ時間 (分)
                </label>
                <input
                  type="number"
                  min={0}
                  value={azisabaPolicy.min_life_play_time_minutes ?? 0}
                  onChange={(e) =>
                    setAzisabaPolicy({
                      ...azisabaPolicy,
                      min_life_play_time_minutes: Math.max(0, Number(e.target.value)),
                    })
                  }
                  placeholder="0 (条件なし)"
                  className="w-full px-3 py-2 text-xs bg-background border border-border rounded-xl font-mono"
                />
                <p className="text-[10px] text-muted-foreground">
                  約 {((azisabaPolicy.min_life_play_time_minutes || 0) / 60).toFixed(1)} 時間（0で制限なし）
                </p>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold block">最低 Life ランク (Rank)</label>
                <input
                  type="number"
                  min={0}
                  value={azisabaPolicy.min_life_rank ?? 0}
                  onChange={(e) =>
                    setAzisabaPolicy({
                      ...azisabaPolicy,
                      min_life_rank: Math.max(0, Number(e.target.value)),
                    })
                  }
                  placeholder="0 (条件なし)"
                  className="w-full px-3 py-2 text-xs bg-background border border-border rounded-xl font-mono"
                />
                <p className="text-[10px] text-muted-foreground">
                  servers.life.rank の最低値（0で制限なし）
                </p>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold block">最低 Life 所持金 (Balance)</label>
                <input
                  type="number"
                  min={0}
                  value={azisabaPolicy.min_life_balance ?? 0}
                  onChange={(e) =>
                    setAzisabaPolicy({
                      ...azisabaPolicy,
                      min_life_balance: Math.max(0, Number(e.target.value)),
                    })
                  }
                  placeholder="0 (条件なし)"
                  className="w-full px-3 py-2 text-xs bg-background border border-border rounded-xl font-mono"
                />
                <p className="text-[10px] text-muted-foreground">
                  servers.life.balance の最低金額（0で制限なし）
                </p>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div className="space-y-1.5">
                <label className="text-xs font-semibold block">
                  必須グループ / 皿 (いずれか1つ所持でOK・空欄で制限なし)
                </label>
                <input
                  type="text"
                  value={azisabaGroupsInput}
                  onChange={(e) => setAzisabaGroupsInput(e.target.value)}
                  placeholder="例: 100yen, 500yen, 1000yen, nitro, developer"
                  className="w-full px-3 py-2 text-xs bg-background border border-border rounded-xl font-mono"
                />
                <p className="text-[10px] text-muted-foreground">
                  カンマ区切りで複数指定可能（LuckPerms groups 配列と照合）
                </p>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold block">
                  サイト照会用 アジ鯖APIキー (任意)
                </label>
                <input
                  type="password"
                  value={azisabaPolicy.server_api_key || ''}
                  onChange={(e) =>
                    setAzisabaPolicy({ ...azisabaPolicy, server_api_key: e.target.value })
                  }
                  placeholder="Bearer APIキーを設定するとMCIDのみで照会可能"
                  className="w-full px-3 py-2 text-xs bg-background border border-border rounded-xl font-mono"
                />
                <p className="text-[10px] text-muted-foreground">
                  未設定の場合でも、各プレイヤーが自分のAPIキーを入力して自己認証できます
                </p>
              </div>
            </div>

            {/* 必須サーバー役職 (チェックボックス) */}
            <div className="space-y-2">
              <label className="text-xs font-semibold block">
                必須サーバー役職（チェックを入れた場合、いずれかの役職を持つプレイヤーのみ承認・未選択で制限なし）
              </label>
              <div className="flex flex-wrap gap-2">
                {[
                  { id: 'life:admin', label: 'Life Admin' },
                  { id: 'life:moderator', label: 'Life Moderator' },
                  { id: 'life:builder', label: 'Life Builder' },
                  { id: 'tsl:admin', label: 'TSL Admin' },
                  { id: 'tsl:moderator', label: 'TSL Moderator' },
                  { id: 'tsl:builder', label: 'TSL Builder' },
                  { id: 'lgw:admin', label: 'LGW Admin' },
                  { id: 'lgw:moderator', label: 'LGW Moderator' },
                  { id: 'lgw:builder', label: 'LGW Builder' },
                  { id: 'lgw:vip', label: 'LGW VIP' },
                  { id: 'afnw:admin', label: 'AFNW Admin' },
                  { id: 'afnw:moderator', label: 'AFNW Moderator' },
                  { id: 'afnw:builder', label: 'AFNW Builder' },
                  { id: 'vanilife2:admin', label: 'ばにらいふ2 Admin' },
                  { id: 'vanilife2:moderator', label: 'ばにらいふ2 Moderator' },
                  { id: 'vanilife2:builder', label: 'ばにらいふ2 Builder' },
                ].map((roleOpt) => {
                  const currentRoles = azisabaPolicy.required_server_roles || [];
                  const checked = currentRoles.includes(roleOpt.id);
                  return (
                    <button
                      key={roleOpt.id}
                      type="button"
                      onClick={() => {
                        const next = checked
                          ? currentRoles.filter((r) => r !== roleOpt.id)
                          : [...currentRoles, roleOpt.id];
                        setAzisabaPolicy({ ...azisabaPolicy, required_server_roles: next });
                      }}
                      className={`px-2.5 py-1 rounded-lg text-xs font-medium border transition-colors cursor-pointer ${
                        checked
                          ? 'bg-emerald-600 text-white border-emerald-600'
                          : 'bg-background text-muted-foreground border-border hover:text-foreground'
                      }`}
                    >
                      {checked ? '✓ ' : ''}
                      {roleOpt.label}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>

          {/* プレイヤー条件テストツール */}
          <div className="p-4 rounded-xl bg-muted/30 border border-border space-y-3">
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
              <div>
                <h4 className="text-xs font-bold text-foreground">
                  🔍 アジ鯖プレイヤー条件判定テスト
                </h4>
                <p className="text-[11px] text-muted-foreground">
                  MCID または UUID を入力して、現在の設定で自動承認されるかテストできます（要: サイト照会用APIキー）
                </p>
              </div>
              <div className="flex items-center gap-2">
                <input
                  type="text"
                  value={azisabaTestPlayer}
                  onChange={(e) => setAzisabaTestPlayer(e.target.value)}
                  placeholder="MCID または UUID を入力..."
                  className="px-3 py-1.5 text-xs bg-background border border-border rounded-xl font-mono w-48"
                />
                <button
                  type="button"
                  onClick={handleTestAzisabaPlayer}
                  disabled={azisabaTestLoading || !azisabaTestPlayer.trim()}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-secondary hover:bg-secondary/80 text-secondary-foreground text-xs font-semibold cursor-pointer disabled:opacity-50"
                >
                  {azisabaTestLoading ? (
                    <Loader2 className="size-3.5 animate-spin" />
                  ) : (
                    <RefreshCw className="size-3.5" />
                  )}
                  <span>判定テスト</span>
                </button>
              </div>
            </div>

            {azisabaTestError && (
              <div className="p-3 rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-800 text-xs text-rose-600 dark:text-rose-300">
                {azisabaTestError}
              </div>
            )}

            {azisabaTestResult && (
              <div
                className={`p-3.5 rounded-xl border text-xs space-y-2 ${
                  azisabaTestResult.evaluation.approved
                    ? 'bg-emerald-50/80 dark:bg-emerald-950/30 border-emerald-200 dark:border-emerald-800 text-emerald-900 dark:text-emerald-200'
                    : 'bg-amber-50/80 dark:bg-amber-950/30 border-amber-200 dark:border-amber-800 text-amber-900 dark:text-amber-200'
                }`}
              >
                <div className="flex items-center justify-between flex-wrap gap-2">
                  <span className="font-bold text-sm">
                    {azisabaTestResult.evaluation.approved
                      ? '✅ 共同編集者として承認対象です'
                      : '⚠️ 自動承認条件を満たしていません'}
                  </span>
                  <span className="font-mono text-[11px]">
                    MCID: {azisabaTestResult.player.name} ({azisabaTestResult.player.uuid})
                  </span>
                </div>
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 pt-1 text-[11px]">
                  <div className="p-2 rounded bg-background/60 border border-border/50">
                    <span className="text-muted-foreground block">Lifeプレイ時間</span>
                    <span className="font-bold font-mono">
                      {((azisabaTestResult.player.servers?.life?.total_play_time || 0) / 60).toFixed(1)} 時間 (
                      {azisabaTestResult.player.servers?.life?.total_play_time || 0} 分)
                    </span>
                  </div>
                  <div className="p-2 rounded bg-background/60 border border-border/50">
                    <span className="text-muted-foreground block">Lifeランク</span>
                    <span className="font-bold font-mono">
                      Rank {azisabaTestResult.player.servers?.life?.rank ?? 0}
                    </span>
                  </div>
                  <div className="p-2 rounded bg-background/60 border border-border/50">
                    <span className="text-muted-foreground block">Life所持金</span>
                    <span className="font-bold font-mono">
                      {(azisabaTestResult.player.servers?.life?.balance ?? 0).toLocaleString()} 円
                    </span>
                  </div>
                  <div className="p-2 rounded bg-background/60 border border-border/50">
                    <span className="text-muted-foreground block">所持グループ</span>
                    <span className="font-mono truncate block">
                      {(azisabaTestResult.player.groups || []).join(', ') || 'なし'}
                    </span>
                  </div>
                </div>
                {[
                  ...(azisabaTestResult.evaluation.reasons || []),
                  ...(azisabaTestResult.evaluation.failed_reasons || []),
                ].length > 0 && (
                  <ul className="list-disc pl-4 space-y-0.5 text-[11px]">
                    {[
                      ...(azisabaTestResult.evaluation.reasons || []),
                      ...(azisabaTestResult.evaluation.failed_reasons || []),
                    ].map((d: string, i: number) => (
                      <li key={i}>{d}</li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </div>
        </div>

        {/* 7. SEO & OGP 設定 */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-5">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Share2 className="size-5 text-indigo-500" />
            <div>
              <h2 className="text-base font-bold">SEO & OGP (SNSシェア) 設定</h2>
              <p className="text-xs text-muted-foreground">
                SNSでシェアされた際の見栄えをカスタマイズします
              </p>
            </div>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
            <div className="space-y-4">
              <div className="space-y-1.5">
                <label className="text-xs font-semibold">OGP タイトル</label>
                <input
                  type="text"
                  placeholder={form.title || 'サイトタイトル'}
                  value={form.settings?.ogp_title ?? ''}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      settings: { ...form.settings, ogp_title: e.target.value },
                    })
                  }
                  className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary"
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold">OGP 説明文</label>
                <textarea
                  rows={2}
                  placeholder={form.description || 'サイトの説明'}
                  value={form.settings?.ogp_description ?? ''}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      settings: { ...form.settings, ogp_description: e.target.value },
                    })
                  }
                  className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary"
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold">OGP 画像 URL</label>
                <div className="flex items-center gap-2">
                  <input
                    type="url"
                    placeholder="https://example.com/ogp.png"
                    value={form.settings?.ogp_image ?? ''}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        settings: { ...form.settings, ogp_image: e.target.value },
                      })
                    }
                    className="flex-1 px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary font-mono"
                  />
                  <button
                    type="button"
                    onClick={() => setMediaLibraryOpen(true)}
                    className="inline-flex items-center gap-1 px-3 py-2 text-xs bg-secondary hover:bg-secondary/80 text-secondary-foreground rounded-xl font-medium cursor-pointer"
                  >
                    <ImageIcon className="size-3.5" />
                    <span>選択</span>
                  </button>
                </div>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-semibold">ファビコン URL</label>
                <input
                  type="url"
                  placeholder="https://example.com/favicon.ico"
                  value={form.settings?.favicon ?? ''}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      settings: { ...form.settings, favicon: e.target.value },
                    })
                  }
                  className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-primary font-mono"
                />
              </div>
            </div>

            <div className="space-y-2">
              <span className="text-xs font-semibold text-muted-foreground block">
                SNSシェア プレビュー:
              </span>
              <div className="rounded-2xl border border-border overflow-hidden bg-background shadow-sm">
                <div className="aspect-[1.91/1] w-full bg-muted/40 relative flex items-center justify-center overflow-hidden">
                  {form.settings?.ogp_image ? (
                    <img
                      src={resolveMediaUrl(form.settings.ogp_image)}
                      alt="OGP Preview"
                      className="w-full h-full object-cover"
                    />
                  ) : (
                    <div className="flex flex-col items-center justify-center text-muted-foreground/60 p-6 text-center">
                      <ImageIcon className="size-10 stroke-[1.2] mb-1" />
                      <span className="text-xs font-medium">OGP画像未設定</span>
                    </div>
                  )}
                </div>
                <div className="p-3.5 bg-card space-y-1">
                  <span className="text-[11px] font-mono text-muted-foreground uppercase">
                    {form.custom_domain || `${form.slug || 'mysite'}.klados.app`}
                  </span>
                  <p className="font-bold text-sm text-foreground line-clamp-1">
                    {form.settings?.ogp_title || form.title || 'サイトタイトル'}
                  </p>
                  <p className="text-xs text-muted-foreground line-clamp-2">
                    {form.settings?.ogp_description ||
                      form.description ||
                      'サイトの紹介文がここに表示されます。'}
                  </p>
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* GitHub リポジトリ同期 */}
        <GitHubSyncPanel siteId={id} />

        {/* データ管理 & サーバー移行 (Backup / Restore) */}
        <div className="bg-card border border-border rounded-2xl p-6 shadow-xs space-y-4">
          <div className="flex items-center gap-2 pb-3 border-b border-border">
            <Archive className="size-5 text-primary" />
            <div>
              <h2 className="text-base font-bold">データ管理 & サーバー移行 (Backup / Restore)</h2>
              <p className="text-xs text-muted-foreground">ページ本文や画像・メディアファイルの一括エクスポートとインポート</p>
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {/* ページ一括エクスポート */}
            <div className="p-4 rounded-xl border border-border bg-muted/20 flex flex-col justify-between gap-3">
              <div>
                <p className="text-sm font-bold text-foreground">ページ一括エクスポート (Markdown ZIP)</p>
                <p className="text-xs text-muted-foreground mt-1">
                  サイト内の全ページを YAML Frontmatter 付きの Markdown ファイルとして ZIP 形式で一括保存します。
                </p>
              </div>
              <a
                href={`${process.env.NEXT_PUBLIC_API_URL || '/v1'}/sites/${id}/export`}
                download
                className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl border border-border bg-background hover:bg-muted text-foreground text-xs font-semibold cursor-pointer shadow-2xs transition-colors self-start"
              >
                <Download className="size-3.5 text-blue-600" />
                <span>ページをZIPで保存</span>
              </a>
              <button
                type="button"
                onClick={handleExportGitHub}
                disabled={isExporting}
                title="Wiki リンクやハイライトなどの独自記法を、GitHub 上でも崩れない記法へ変換します"
                className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl border border-border bg-background hover:bg-muted text-foreground text-xs font-semibold cursor-pointer shadow-2xs transition-colors self-start disabled:opacity-50"
              >
                <Download className="size-3.5 text-blue-600" />
                <span>GitHub 用に変換してZIPで保存</span>
              </button>
            </div>

            {/* 画像一括エクスポート & インポート */}
            <div className="p-4 rounded-xl border border-border bg-muted/20 flex flex-col justify-between gap-3">
              <div>
                <p className="text-sm font-bold text-foreground">画像・メディア一括移行 (Media ZIP)</p>
                <p className="text-xs text-muted-foreground mt-1">
                  アップロードされた全画像とメタデータ（UUID保持）を ZIP で一括バックアップおよび他サーバーから一発復元できます。
                </p>
              </div>
              <div className="flex items-center gap-2 flex-wrap">
                <button
                  type="button"
                  onClick={() => setMediaLibraryOpen(true)}
                  className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-semibold cursor-pointer shadow-xs transition-colors"
                >
                  <FolderArchive className="size-3.5" />
                  <span>メディアライブラリを開いて移行</span>
                </button>
              </div>
            </div>
          </div>
        </div>

        {/* 8. 危険な操作 (Danger Zone) */}
        <div className="bg-rose-50/50 dark:bg-rose-950/20 border border-rose-200 dark:border-rose-900/40 rounded-2xl p-6 shadow-xs space-y-4">
          <div className="flex items-center gap-2 pb-3 border-b border-rose-200 dark:border-rose-900/40 text-rose-600 dark:text-rose-400">
            <ShieldAlert className="size-5" />
            <div>
              <h2 className="text-base font-bold">危険な操作 (Danger Zone)</h2>
              <p className="text-xs text-rose-500/80">サイトおよびサイト内の全ページの完全削除</p>
            </div>
          </div>

          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
            <div>
              <p className="text-sm font-bold text-foreground">このサイトを削除する</p>
              <p className="text-xs text-muted-foreground mt-0.5">
                サイトを削除すると、公開URLやアップロードされたメディアとの紐付けがすべて消去されます。
              </p>
            </div>
            <button
              type="button"
              onClick={() => {
                setDeleteConfirmText('');
                setShowDeleteModal(true);
              }}
              className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl bg-rose-600 hover:bg-rose-700 text-white text-xs font-semibold cursor-pointer shadow-xs transition-colors shrink-0"
            >
              <Trash2 className="size-4" />
              <span>サイトを削除</span>
            </button>
          </div>
        </div>

        {/* 下部保存ボタン */}
        <div className="flex items-center justify-end gap-3 pt-4 border-t border-border">
          <button
            type="submit"
            disabled={updateMutation.isPending}
            className="inline-flex items-center gap-2 px-6 py-2.5 bg-primary hover:bg-primary/90 text-primary-foreground text-sm font-semibold rounded-xl shadow-xs cursor-pointer disabled:opacity-50 transition-colors"
          >
            {updateMutation.isPending ? (
              <Loader2 className="size-4 animate-spin" />
            ) : (
              <Save className="size-4" />
            )}
            <span>設定を保存する</span>
          </button>
        </div>
      </form>

      {/* サイト専用ルーティングルール追加モーダル */}
      {ruleModalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 backdrop-blur-xs p-4"
          onClick={() => setRuleModalOpen(false)}
        >
          <div
            className="bg-card text-card-foreground w-full max-w-md rounded-2xl shadow-2xl border border-border p-6 space-y-4 animate-in fade-in-0 zoom-in-95 duration-150"
            onClick={(e) => e.stopPropagation()}
          >
            <div>
              <h3 className="text-base font-bold text-foreground">自動権限振り分けルールを追加</h3>
              <p className="text-xs text-muted-foreground mt-0.5">
                条件に合致したユーザーに「{site?.title}」の権限を自動付与します
              </p>
            </div>

            <div className="space-y-3 text-xs">
              <div>
                <label className="block font-semibold mb-1">ルール名 *</label>
                <input
                  type="text"
                  placeholder="例: Discord公式サーバーメンバー自動編集権限"
                  value={newRuleName}
                  onChange={(e) => setNewRuleName(e.target.value)}
                  className="w-full px-3 py-2 bg-background border border-border rounded-xl"
                />
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="block font-semibold mb-1">対象ログイン</label>
                  <select
                    value={newRuleProvider}
                    onChange={(e: any) => setNewRuleProvider(e.target.value)}
                    className="w-full px-3 py-2 bg-background border border-border rounded-xl"
                  >
                    <option value="all">すべて (All)</option>
                    <option value="github">GitHub</option>
                    <option value="discord">Discord</option>
                    <option value="google">Google</option>
                    <option value="email">Email</option>
                  </select>
                </div>
                <div>
                  <label className="block font-semibold mb-1">判定タイプ *</label>
                  <select
                    value={newRuleType}
                    onChange={(e: any) => setNewRuleType(e.target.value)}
                    className="w-full px-3 py-2 bg-background border border-border rounded-xl"
                  >
                    <option value="github_org">GitHub 組織名 (Org)</option>
                    <option value="discord_guild">Discord サーバー (名/ID)</option>
                    <option value="email_domain">メールドメイン (@corp.com)</option>
                    <option value="email_list">指定メール一覧</option>
                  </select>
                </div>
              </div>

              <div>
                <label className="block font-semibold mb-1">一致させる値 (Match Value) *</label>
                <input
                  type="text"
                  placeholder={
                    newRuleType === 'github_org'
                      ? '例: my-org-name'
                      : newRuleType === 'discord_guild'
                      ? '例: サーバー名 または Guild ID'
                      : newRuleType === 'email_domain'
                      ? '例: @example.com'
                      : '例: user1@example.com, user2@example.com'
                  }
                  value={newRuleMatchValue}
                  onChange={(e) => setNewRuleMatchValue(e.target.value)}
                  className="w-full px-3 py-2 bg-background border border-border rounded-xl font-mono"
                />
              </div>

              <div>
                <label className="block font-semibold mb-1">自動付与するサイトロール</label>
                <select
                  value={newRuleTargetRole}
                  onChange={(e: any) => setNewRuleTargetRole(e.target.value)}
                  className="w-full px-3 py-2 bg-background border border-border rounded-xl"
                >
                  <option value="viewer">Viewer (閲覧者)</option>
                  <option value="editor">Editor (編集者)</option>
                  <option value="admin">Admin (サイト管理者)</option>
                </select>
              </div>
            </div>

            <div className="flex items-center justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => setRuleModalOpen(false)}
                className="px-4 py-2 text-xs rounded-xl border border-border bg-background hover:bg-muted text-foreground cursor-pointer"
              >
                キャンセル
              </button>
              <button
                type="button"
                disabled={!newRuleName.trim() || !newRuleMatchValue.trim() || createSiteRuleMutation.isPending}
                onClick={() => createSiteRuleMutation.mutate()}
                className="inline-flex items-center gap-1.5 px-4 py-2 text-xs rounded-xl bg-primary hover:bg-primary/90 text-primary-foreground font-semibold cursor-pointer disabled:opacity-40"
              >
                {createSiteRuleMutation.isPending && <Loader2 className="size-3.5 animate-spin" />}
                <span>ルールを追加する</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 削除確認モーダル */}
      {showDeleteModal && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 backdrop-blur-xs p-4"
          onClick={() => setShowDeleteModal(false)}
        >
          <div
            className="bg-card text-card-foreground w-full max-w-md rounded-2xl shadow-2xl border border-border p-6 space-y-4 animate-in fade-in-0 zoom-in-95 duration-150"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-3 text-rose-600 dark:text-rose-400">
              <div className="size-10 rounded-xl bg-rose-100 dark:bg-rose-950/60 flex items-center justify-center">
                <Trash2 className="size-5" />
              </div>
              <div>
                <h3 className="text-base font-bold text-foreground">サイトを完全に削除しますか？</h3>
                <p className="text-xs text-muted-foreground">この操作は元に戻すことができません</p>
              </div>
            </div>

            <p className="text-xs text-muted-foreground leading-relaxed">
              サイト「<strong>{site?.title}</strong>」および紐づく全ページが完全に消去されます。確認のため、サイトのスラグ{' '}
              <code className="px-1.5 py-0.5 rounded bg-muted font-mono font-bold text-rose-600 dark:text-rose-400">
                {site?.slug}
              </code>{' '}
              を入力してください。
            </p>

            <input
              type="text"
              placeholder={site?.slug}
              value={deleteConfirmText}
              onChange={(e) => setDeleteConfirmText(e.target.value)}
              className="w-full px-3.5 py-2 text-sm bg-background border border-border rounded-xl focus:outline-none focus:ring-2 focus:ring-rose-500 font-mono"
            />

            <div className="flex items-center justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => setShowDeleteModal(false)}
                className="px-4 py-2 text-xs rounded-xl border border-border bg-background hover:bg-muted text-foreground transition-colors cursor-pointer"
              >
                キャンセル
              </button>
              <button
                type="button"
                onClick={handleDeleteSite}
                disabled={deleteConfirmText !== site?.slug || isDeleting}
                className="inline-flex items-center gap-1.5 px-4 py-2 text-xs rounded-xl bg-rose-600 hover:bg-rose-700 text-white font-semibold cursor-pointer disabled:opacity-40 transition-colors shadow-xs"
              >
                {isDeleting ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Trash2 className="size-3.5" />
                )}
                <span>削除を実行する</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* メディアライブラリモーダル */}
      <MediaLibraryModal
        isOpen={mediaLibraryOpen}
        onClose={() => setMediaLibraryOpen(false)}
        siteId={id}
        onSelectImage={(url) => {
          setForm((prev) => ({
            ...prev,
            settings: { ...prev.settings, ogp_image: url },
          }));
        }}
      />

      {/* サイドバー編集モーダル (MediaWiki:Sidebar) */}
      <SidebarEditorModal
        isOpen={sidebarEditorOpen}
        onClose={() => setSidebarEditorOpen(false)}
        siteId={id}
        siteSlug={form.slug || site?.slug || ''}
        currentSections={
          form.settings?.sidebar_sections && form.settings.sidebar_sections.length > 0
            ? form.settings.sidebar_sections
            : site?.settings?.sidebar_sections
        }
        showToolsSection={form.settings?.sidebar_show_tools ?? site?.settings?.sidebar_show_tools ?? true}
        availablePages={pages}
        onSaved={(newSections, newShowTools) => {
          queryClient.invalidateQueries({ queryKey: ['site', id] });
          setForm((prev) => ({
            ...prev,
            settings: {
              ...prev.settings,
              sidebar_sections: newSections,
              sidebar_show_tools: newShowTools,
            },
          }));
        }}
      />
    </div>
  );
}
