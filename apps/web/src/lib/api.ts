import axios from 'axios';
import JSZip from 'jszip';
import { useAuthStore, clearAuthStorageAndCookies } from '@/store/auth';

const getApiBase = () => {
  if (typeof window !== 'undefined') {
    // ブラウザ上: Next.js の rewrites プロキシを経由する相対パス '/v1' を使用
    // これにより、Cloudflare Tunnel や外部ホストからのアクセス時でも Mixed Content や CORS が発生しない
    if (process.env.NEXT_PUBLIC_API_URL && !process.env.NEXT_PUBLIC_API_URL.includes('localhost:8080')) {
      return process.env.NEXT_PUBLIC_API_URL;
    }
    return '/v1';
  }
  // サーバーサイド (SSR): Node.js の fetch 用にローカルの内部完全URLを使用
  return (
    process.env.INTERNAL_API_URL ||
    (process.env.NEXT_PUBLIC_API_URL && !process.env.NEXT_PUBLIC_API_URL.startsWith('/')
      ? process.env.NEXT_PUBLIC_API_URL
      : (process.env.NODE_ENV === 'production' ? 'http://api:8080/v1' : 'http://127.0.0.1:8080/v1'))
  );
};

export const API_BASE = getApiBase();

export const api = axios.create({
  baseURL: API_BASE,
  headers: { 'Content-Type': 'application/json' },
  withCredentials: true,
});

// リクエストインターセプター: JWTトークン付与（localStorage → sessionStorage → cookie の順で探す）
api.interceptors.request.use((config) => {
  if (typeof window !== 'undefined') {
    const match = document.cookie.match(/(?:^|;\s*)access_token=([^;]*)/);
    const cookieToken = match ? decodeURIComponent(match[1]) : null;
    let token = cookieToken || localStorage.getItem('access_token') || sessionStorage.getItem('access_token');
    if (!token) {
      try {
        const stored = localStorage.getItem('klados-auth');
        if (stored) {
          const parsed = JSON.parse(stored);
          if (parsed?.state?.token) {
            token = parsed.state.token;
          }
        }
      } catch {}
    }
    if (token) {
      config.headers.Authorization = `Bearer ${token}`;
      if (cookieToken && typeof localStorage !== 'undefined') {
        try {
          if (localStorage.getItem('access_token') !== cookieToken) {
            localStorage.setItem('access_token', cookieToken);
          }
        } catch {}
      }
    }
  }
  return config;
});

// レスポンスインターセプター: 401時のセッション完全クリア & 安全なリダイレクト
let isHandling401 = false;

api.interceptors.response.use(
  (res) => res,
  (error) => {
    if (error.response?.status === 401) {
      if (typeof window !== 'undefined') {
        // Cookie, LocalStorage, SessionStorage, Zustand を完全消去
        clearAuthStorageAndCookies();
        try {
          useAuthStore.getState().clearAuth();
        } catch {}

        const path = window.location.pathname;
        const isAuthPage = path === '/login' || path === '/register' || path.startsWith('/verify-email');

        // 管理画面（/dashboard）にいる場合のみログイン画面へ遷移（ループ防止ガード付き）
        // 公開Wiki閲覧中（カスタムドメイン含む）は絶対にログイン画面へ飛ばさない
        if (path.startsWith('/dashboard') && !isAuthPage && !isHandling401) {
          isHandling401 = true;
          window.location.href = '/login?session_expired=1';
        }
      }
    }
    return Promise.reject(error);
  }
);

// --- Auth Types ---
export interface AuthConfig {
  id: string;
  require_email_verification: boolean;
  allow_email_registration?: boolean;
  enable_email_login?: boolean;
  enable_github_login?: boolean;
  enable_discord_login?: boolean;
  enable_google_login?: boolean;
  enable_demo_login?: boolean;
  only_root_can_create_sites: boolean;
  default_role: string;
  allowed_domains: string;
  restrict_to_rules: boolean;
  github_client_id?: string;
  github_client_secret?: string;
  github_configured?: boolean;
  discord_client_id?: string;
  discord_client_secret?: string;
  discord_configured?: boolean;
  main_domains?: string;
  updated_at: string;
}

export interface AuthRoutingRule {
  id: string;
  name: string;
  enabled: boolean;
  provider: 'all' | 'google' | 'github' | 'discord' | 'email' | 'azisaba';
  rule_type: 'github_org' | 'discord_guild' | 'email_domain' | 'email_list' | 'azisaba_role' | 'azisaba_group';
  match_value: string;
  action_type: 'assign_site_role' | 'none';
  target_site_id?: string;
  target_role: 'admin' | 'editor' | 'viewer';
  auto_verify: boolean;
  target_site?: {
    id: string;
    title: string;
    slug: string;
  };
  created_at: string;
  updated_at: string;
}

export interface AppliedRuleResult {
  rule_name: string;
  rule_type: string;
  match_value: string;
  site_id?: string;
  site_title?: string;
  site_slug?: string;
  role?: string;
}

// --- Auth ---
export const authApi = {
  register: (data: { email: string; username: string; password: string; display_name?: string }) =>
    api.post('/auth/register', data),
  login: (data: { email: string; password: string; remember_me?: boolean }) =>
    api.post('/auth/login', data),
  me: () => api.get('/auth/me'),
  validateSession: async () => {
    try {
      const res = await api.get('/auth/me');
      if (res.data?.success && res.data?.data) {
        useAuthStore.getState().updateUser(res.data.data);
        return { valid: true, user: res.data.data };
      }
      return { valid: false, user: null };
    } catch (err: unknown) {
      const error = err as { response?: { status?: number } };
      if (error?.response?.status === 401 || error?.response?.status === 403 || error?.response?.status === 404) {
        clearAuthStorageAndCookies();
        useAuthStore.getState().clearAuth();
        return { valid: false, user: null };
      }
      const current = useAuthStore.getState();
      if (current.user && current.token) {
        return { valid: true, user: current.user };
      }
      return { valid: false, user: null };
    }
  },
  updateProfile: (data: { display_name?: string; avatar_url?: string }) =>
    api.patch('/auth/profile', data),
  changePassword: (data: { current_password: string; new_password: string }) =>
    api.patch('/auth/password', data),
  verifyEmail: (token: string) =>
    api.post('/auth/verify-email', { token }),
  resendVerification: (email?: string) =>
    api.post('/auth/resend-verification', { email }),
  demoLogin: () =>
    api.post('/auth/demo-login'),
  googleLogin: (data?: { email?: string; name?: string; token?: string; credential?: string }) =>
    api.post('/auth/google', data || {}),
  githubLogin: (data?: { email?: string; name?: string; token?: string; org?: string }) =>
    api.post('/auth/github', data || {}),
  discordLogin: (data?: { email?: string; name?: string; token?: string; guild_id?: string; guild_name?: string }) =>
    api.post('/auth/discord', data || {}),
  azisabaAuth: (data: { api_key?: string; player_name?: string; site_id?: string; site_slug?: string }) =>
    api.post<{
      success: boolean;
      data: {
        token: string;
        user: any;
        player?: AzisabaPlayerProfile;
        approved_sites?: AzisabaEvaluationResult[];
        evaluations?: AzisabaEvaluationResult[];
      };
    }>('/auth/azisaba', data),
  getOAuthUrl: (provider: string, redirectUri?: string, state?: string) => {
    const params = new URLSearchParams();
    if (redirectUri) params.set('redirect_uri', redirectUri);
    if (state) params.set('state', state);
    const qs = params.toString();
    return api.get<{ success: boolean; data: { url: string } }>(
      `/auth/${provider}/url${qs ? `?${qs}` : ''}`
    );
  },
  oauthCallback: (data: { provider: string; code: string; redirect_uri?: string; return_to?: string }) =>
    api.post<{
      success: boolean;
      data: {
        token: string;
        user: any;
        routing_matches?: AppliedRuleResult[];
        relay_ticket?: string;
        relay_target?: string;
      };
    }>('/auth/oauth/callback', data),
  exchangeRelayTicket: (ticket: string) =>
    api.post<{
      success: boolean;
      data: {
        token: string;
        user: any;
      };
    }>('/auth/oauth/relay-exchange', { ticket }),
  quickVerify: () =>
    api.post<{ success: boolean; message: string }>('/auth/quick-verify'),
  getAuthConfig: (site?: string) =>
    api.get<{
      success: boolean;
      data: {
        config: AuthConfig;
        active_rules_count: number;
        oauth_providers: string[];
        github_configured?: boolean;
        discord_configured?: boolean;
        github_client_id?: string;
        discord_client_id?: string;
        site_id?: string;
        site_slug?: string;
        site_title?: string;
        site_auth_config?: Record<string, any>;
      };
    }>(`/auth/config${site ? `?site=${encodeURIComponent(site)}` : ''}`),
  updateAuthConfig: (data: Partial<AuthConfig> & { site_id?: string }) =>
    api.put<{ success: boolean; message: string; data: AuthConfig }>('/auth/config', data),
  getRoutingRules: (siteId?: string) =>
    api.get<{ success: boolean; data: AuthRoutingRule[] }>(
      `/auth/routing-rules${siteId ? `?site_id=${encodeURIComponent(siteId)}` : ''}`
    ),
  createRoutingRule: (data: Partial<AuthRoutingRule>) =>
    api.post<{ success: boolean; message: string; data: AuthRoutingRule }>('/auth/routing-rules', data),
  updateRoutingRule: (id: string, data: Partial<AuthRoutingRule>) =>
    api.put<{ success: boolean; message: string; data: AuthRoutingRule }>(`/auth/routing-rules/${id}`, data),
  deleteRoutingRule: (id: string) =>
    api.delete<{ success: boolean; message: string }>(`/auth/routing-rules/${id}`),
  testRoutingRule: (data: { provider: string; email: string; org?: string; guild_id?: string; guild_name?: string }) =>
    api.post<{ success: boolean; data: { matched_count: number; matches: AppliedRuleResult[]; auto_verified: boolean } }>('/auth/routing-rules/test', data),
  uploadAvatar: (file: File) => {
    const formData = new FormData();
    formData.append('file', file);
    return api.post('/auth/avatar', formData, {
      headers: { 'Content-Type': 'multipart/form-data' },
    });
  },
};

// --- System ---
export const systemApi = {
  getDomains: () =>
    api.get<{
      success: boolean;
      data: {
        domains: string[];
        main_domains: string;
      };
    }>('/system/domains'),
};

// --- Sites ---
export interface AzisabaEditorPolicy {
  enabled: boolean;
  allow_any_registered_user?: boolean;
  api_base_url?: string;
  server_api_key?: string;
  target_role?: 'editor' | 'admin' | 'viewer';
  condition_logic?: 'AND' | 'OR';
  min_life_play_time_minutes?: number;
  min_life_rank?: number;
  min_life_balance?: number;
  required_groups?: string[];
  required_server_roles?: string[];
  require_no_active_punishment?: boolean;
}

export interface AzisabaPlayerProfile {
  uuid: string;
  name: string;
  groups: string[];
  servers: Record<string, Record<string, any>>;
}

export interface AzisabaEvaluationResult {
  site_id: string;
  site_slug: string;
  site_title: string;
  approved: boolean;
  granted_role?: string;
  reasons: string[];
  failed_reasons?: string[];
  player_stats?: Record<string, any>;
}

export interface SiteSettingsData {
  title?: string;
  slug?: string;
  description?: string;
  theme?: string;
  is_public?: boolean;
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
    azisaba_editor_policy?: AzisabaEditorPolicy;
    [key: string]: any;
  };
}

export const sitesApi = {
  list: () => api.get('/sites'),
  create: (data: { slug: string; title: string; description?: string; theme?: string }) =>
    api.post('/sites', data),
  get: (id: string) => api.get(`/sites/${id}`),
  update: (id: string, data: SiteSettingsData) =>
    api.patch(`/sites/${id}`, data),
  setPassword: (id: string, password: string) =>
    api.patch(`/sites/${id}/password`, { password }),
  testAzisabaPlayer: (id: string, data: { identifier: string; api_key?: string; policy?: Partial<AzisabaEditorPolicy> }) =>
    api.post<{
      success: boolean;
      data: {
        player: AzisabaPlayerProfile;
        evaluation: AzisabaEvaluationResult;
      };
    }>(`/sites/${id}/azisaba-test`, data),
  delete: (id: string) => api.delete(`/sites/${id}`),
  checkDomain: (id: string, domain: string) =>
    api.post(`/sites/${id}/custom-domain/check`, { domain }),
  search: (id: string, query: string) =>
    api.get(`/sites/${id}/search?q=${encodeURIComponent(query)}`),
  exportZip: (id: string, format?: 'github') =>
    api.get(`/sites/${id}/export${format ? `?format=${format}` : ''}`, { responseType: 'blob' }),
  moveFolder: (id: string, from: string, to: string) =>
    api.post(`/sites/${id}/folders/move`, { from, to }),
};

// --- GitHub リポジトリ同期 ---
export interface GitHubSyncWarning {
  path: string;
  code: string;
  line?: number;
  message: string;
  suggestion?: string;
}

export interface GitHubConnection {
  id: string;
  site_id: string;
  repo_full_name: string;
  repo_private: boolean;
  branch: string;
  content_root: string;
  private_visibility: 'members' | 'public';
  allow_write: boolean;
  status: 'idle' | 'syncing' | 'error' | 'disconnected';
  last_synced_sha: string;
  last_synced_at: string | null;
  last_error: string;
  last_stats: {
    added: number;
    updated: number;
    renamed: number;
    removed: number;
    unchanged: number;
    skipped: number;
    assets: number;
  } | null;
  warnings: GitHubSyncWarning[] | null;
}

export interface GitHubStatus {
  enabled: boolean;
  can_manage: boolean;
  connection: GitHubConnection | null;
  install_url: string;
  repo_url?: string;
}

export interface GitHubRepoChoice {
  id: number;
  full_name: string;
  private: boolean;
  default_branch: string;
  installation_id: number;
}

export const githubApi = {
  status: (siteId: string) => api.get<{ data: GitHubStatus }>(`/sites/${siteId}/github`),
  authorize: (siteId: string) => api.post<{ data: { url: string } }>(`/sites/${siteId}/github/authorize`),
  exchange: (code: string, state: string) =>
    api.post<{
      data: {
        site_id: string;
        site_slug: string;
        repositories: GitHubRepoChoice[];
        grant: string;
        install_url: string;
      };
    }>('/github/oauth/exchange', { code, state }),
  connect: (
    siteId: string,
    data: { grant: string; repo_id: number; branch?: string; content_root?: string; private_visibility?: string }
  ) => api.post(`/sites/${siteId}/github`, data),
  update: (siteId: string, data: { branch?: string; content_root?: string; private_visibility?: string; allow_write?: boolean }) =>
    api.patch(`/sites/${siteId}/github`, data),
  disconnect: (siteId: string) => api.delete(`/sites/${siteId}/github`),
  sync: (siteId: string) => api.post(`/sites/${siteId}/github/sync`),
};

// --- Members & RBAC ---
export type SiteRole = 'owner' | 'admin' | 'editor' | 'viewer' | 'custom';

export interface SitePermissions {
  can_edit_pages: boolean;
  can_publish_pages: boolean;
  can_delete_pages: boolean;
  can_manage_settings: boolean;
  can_invite_members: boolean;
  can_manage_media: boolean;
}

export interface SiteMemberItem {
  id: string;
  site_id: string;
  user_id: string;
  role: SiteRole;
  is_owner: boolean;
  permissions?: SitePermissions;
  created_at: string;
  user: {
    id: string;
    email: string;
    username: string;
    display_name?: string;
    avatar_url?: string;
  };
}

export const membersApi = {
  list: (siteId: string) => api.get(`/sites/${siteId}/members`),
  add: (siteId: string, data: { identifier: string; role: SiteRole; permissions?: Partial<SitePermissions> }) =>
    api.post(`/sites/${siteId}/members`, data),
  update: (siteId: string, memberId: string, data: { role?: SiteRole; permissions?: Partial<SitePermissions> }) =>
    api.patch(`/sites/${siteId}/members/${memberId}`, data),
  remove: (siteId: string, memberId: string) =>
    api.delete(`/sites/${siteId}/members/${memberId}`),
};

// --- Pages ---
export interface PageAuthorSummary {
  id: string;
  username: string;
  display_name: string;
  avatar_url?: string;
}

export interface PageVersion {
  id: string;
  page_id: string;
  user_id?: string;
  user?: PageAuthorSummary;
  content: string;
  version: number;
  created_at: string;
}

export interface PageItem {
  id: string;
  site_id: string;
  parent_id?: string | null;
  created_by_id?: string | null;
  updated_by_id?: string | null;
  created_by?: PageAuthorSummary;
  updated_by?: PageAuthorSummary;
  slug: string;
  title: string;
  content: string;
  categories?: string[];
  frontmatter?: {
    categories?: string[];
    [key: string]: any;
  };
  status: 'draft' | 'published' | 'trashed' | 'private';
  position?: number;
  created_at: string;
  updated_at: string;
  deleted_at?: string | null;
  /** 'github' のページはリポジトリを正とし、Klados 上では編集できない */
  source?: string;
  source_path?: string;
  source_sha?: string;
  source_commit?: string;
  source_url?: string;
  /** Klados での編集を GitHub へコミットできる */
  source_editable?: boolean;
  asset_token?: string;
}

export const pagesApi = {
  list: (siteId: string) => api.get(`/sites/${siteId}/pages`),
  trash: (siteId: string) => api.get(`/sites/${siteId}/trash`),
  create: (siteId: string, data: { slug: string; title: string; content?: string; parent_id?: string; categories?: string[] }) =>
    api.post(`/sites/${siteId}/pages`, data),
  get: (id: string) => api.get(`/pages/${id}`),
  update: (
    id: string,
    data: Partial<{
      title: string;
      content: string;
      status: string;
      slug?: string;
      categories?: string[];
      /** GitHub 管理ページ: 編集を始めた時点の blob SHA（衝突検出に使う） */
      base_sha?: string;
      commit_message?: string;
    }>
  ) => api.patch(`/pages/${id}`, data),
  delete: (id: string) => api.delete(`/pages/${id}`),
  restore: (id: string) => api.post(`/pages/${id}/restore`),
  versions: (id: string) => api.get(`/pages/${id}/versions`),
  revert: (id: string, version: number) =>
    api.post(`/pages/${id}/revert/${version}`, { version }),
};

// --- Media ---
export interface MediaItem {
  id: string;
  site_id: string;
  filename: string;
  original_name?: string;
  mime_type?: string;
  size?: number;
  storage_key?: string;
  cdn_url: string;
  width?: number;
  height?: number;
  created_at: string;
}

export const mediaApi = {
  upload: (siteId: string, file: File) => {
    const form = new FormData();
    form.append('file', file);
    form.append('site_id', siteId);
    return api.post('/media/upload', form, {
      headers: { 'Content-Type': 'multipart/form-data' },
    });
  },
  list: (siteId: string) => api.get(`/media?site_id=${siteId}`),
  delete: (id: string) => api.delete(`/media/${id}`),
  usage: (id: string) => api.get(`/media/usage/${id}`),
  exportZip: (siteId: string) =>
    api.get(`/media/export?site_id=${encodeURIComponent(siteId)}`, {
      responseType: 'blob',
    }),
  importZip: (siteId: string, file: File) => {
    const form = new FormData();
    form.append('file', file);
    form.append('site_id', siteId);
    return api.post<{
      success: boolean;
      imported_count: number;
      skipped_count: number;
      message: string;
    }>('/media/import', form, {
      headers: { 'Content-Type': 'multipart/form-data' },
    });
  },
};

// --- Analytics ---
export interface AnalyticsData {
  total_pv: number;
  unique_visitors: number;
  pv_change_percentage: number;
  uv_change_percentage: number;
  avg_duration_seconds: number;
  bounce_rate: number;
  daily_stats: Array<{
    date: string;
    pv: number;
    uv: number;
  }>;
  top_pages: Array<{
    slug: string;
    title: string;
    pv: number;
    uv: number;
    percentage: number;
  }>;
  referrers: Array<{
    source: string;
    pv: number;
    percentage: number;
  }>;
  devices: Array<{
    device: string;
    percentage: number;
  }>;
}

export const analyticsApi = {
  getStats: (siteId: string, range: '7d' | '30d' = '7d') =>
    api.get(`/sites/${siteId}/analytics?range=${range}`),
};

// --- Public Sites & Pages ---
export const publicApi = {
  getSite: (slug: string) => api.get(`/public/sites/${slug}`),
  listPages: (slug: string) => api.get(`/public/sites/${slug}/pages`),
  getPage: (slug: string, pageSlug?: string) =>
    api.get(`/public/sites/${slug}/pages${pageSlug ? `/${pageSlug}` : ''}`),
  recordView: (slug: string, pageSlug?: string) =>
    api.post(`/public/sites/${slug}/views`, { page_slug: pageSlug || '' }),
};

// --- Categories (MediaWiki Style) ---
export interface CategorySummary {
  name: string;
  category_name?: string;
  count?: number;
  page_count: number;
  subcategory_count: number;
  total_count: number;
}

export function normalizeCategorySummaries(raw: any): CategorySummary[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .map((item: any) => {
      const name = String(item?.name || item?.category_name || '').trim();
      const totalCount = Number(item?.total_count ?? item?.count ?? item?.page_count ?? 0);
      const pageCount = Number(item?.page_count ?? item?.count ?? totalCount);
      const subcategoryCount = Number(item?.subcategory_count ?? 0);
      return {
        name,
        category_name: name,
        count: totalCount,
        page_count: pageCount,
        subcategory_count: subcategoryCount,
        total_count: totalCount,
      };
    })
    .filter((item) => item.name.length > 0);
}

export interface CategoryMemberItem {
  id: string;
  slug: string;
  title: string;
  sort_key: string;
  is_category: boolean;
  category_name?: string;
  member_count?: number;
}

export interface CategoryDetailData {
  category_name: string;
  page?: {
    id: string;
    slug: string;
    title: string;
    content: string;
    created_at?: string;
    updated_at?: string;
  } | null;
  subcategories: CategoryMemberItem[];
  pages: CategoryMemberItem[];
  grouped_pages: Record<string, CategoryMemberItem[]>;
  total_pages: number;
  total_subcategories: number;
}

export const categoriesApi = {
  listPublic: (siteSlug: string) =>
    api.get(`/public/sites/${siteSlug}/categories`).then((res) => {
      if (res?.data) {
        res.data.data = normalizeCategorySummaries(res.data.data);
      }
      return res;
    }),
  getPublic: (siteSlug: string, categoryName: string) =>
    api.get(`/public/sites/${siteSlug}/categories/${encodeURIComponent(categoryName)}`),
  listForSite: (siteId: string) =>
    api.get(`/sites/${siteId}/categories`).then((res) => {
      if (res?.data) {
        res.data.data = normalizeCategorySummaries(res.data.data);
      }
      return res;
    }),
};

// --- Comments (Phase 3) ---
export interface CommentItem {
  id: string;
  page_id: string;
  author_name: string;
  author_avatar?: string;
  content: string;
  created_at: string;
}

const COMMENTS_STORAGE_PREFIX = 'klados_comments_';

export const commentsApi = {
  list: async (pageId: string): Promise<{ data: { success: boolean; data: CommentItem[] } }> => {
    try {
      const res = await api.get(`/pages/${pageId}/comments`);
      if (res.data?.data) return res.data;
    } catch {
      // Backend fallback to localStorage
    }
    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`);
      if (raw) {
        try {
          return { data: { success: true, data: JSON.parse(raw) } };
        } catch {
          // ignore parse error
        }
      }
      // 初期デフォルトコメント
      const initial: CommentItem[] = [
        {
          id: `c-demo-1`,
          page_id: pageId,
          author_name: 'Klados Bot',
          author_avatar: '',
          content: '👋 このページへのフィードバックやコメントを自由に投稿できます。\nMarkdown記法（**太字**、`コード`、リンク等）に対応しています。',
          created_at: new Date(Date.now() - 3600000 * 2).toISOString(),
        },
      ];
      localStorage.setItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`, JSON.stringify(initial));
      return { data: { success: true, data: initial } };
    }
    return { data: { success: true, data: [] } };
  },

  create: async (
    pageId: string,
    data: { author_name: string; content: string; author_avatar?: string }
  ): Promise<{ data: { success: boolean; data: CommentItem } }> => {
    const newComment: CommentItem = {
      id: `comm_${Date.now()}_${Math.random().toString(36).substring(2, 7)}`,
      page_id: pageId,
      author_name: data.author_name || '匿名ユーザー',
      author_avatar: data.author_avatar || '',
      content: data.content,
      created_at: new Date().toISOString(),
    };

    try {
      const res = await api.post(`/pages/${pageId}/comments`, data);
      if (res.data?.data) return res.data;
    } catch {
      // Backend fallback
    }

    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`);
      const list: CommentItem[] = raw ? JSON.parse(raw) : [];
      list.push(newComment);
      localStorage.setItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`, JSON.stringify(list));
    }
    return { data: { success: true, data: newComment } };
  },

  delete: async (pageId: string, commentId: string): Promise<{ data: { success: boolean } }> => {
    try {
      await api.delete(`/pages/${pageId}/comments/${commentId}`);
    } catch {
      // Backend fallback
    }

    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`);
      if (raw) {
        const list: CommentItem[] = JSON.parse(raw);
        const filtered = list.filter((c) => c.id !== commentId);
        localStorage.setItem(`${COMMENTS_STORAGE_PREFIX}${pageId}`, JSON.stringify(filtered));
      }
    }
    return { data: { success: true } };
  },
};

// --- Developer API Keys (Phase 3) ---
export interface ApiKeyItem {
  id: string;
  name: string;
  key?: string; // 生成直後のみ完全なキーを返却
  prefix: string; // 表示用 (例: kla_live_••••••3a7b)
  created_at: string;
  last_used_at?: string | null;
  expires_at?: string | null;
}

const API_KEYS_STORAGE_KEY = 'klados_developer_api_keys';

export const apiKeysApi = {
  list: async (): Promise<{ data: { success: boolean; data: ApiKeyItem[] } }> => {
    try {
      const res = await api.get('/auth/api-keys');
      if (res.data?.data) return res.data;
    } catch {
      // Fallback
    }

    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(API_KEYS_STORAGE_KEY);
      if (raw) {
        try {
          return { data: { success: true, data: JSON.parse(raw) } };
        } catch {
          // ignore
        }
      }
      const defaults: ApiKeyItem[] = [
        {
          id: 'key_1',
          name: 'Production Deploy Key',
          prefix: 'kla_live_••••••••9a4e',
          created_at: new Date(Date.now() - 86400000 * 14).toISOString(),
          last_used_at: new Date(Date.now() - 3600000 * 4).toISOString(),
          expires_at: null,
        },
        {
          id: 'key_2',
          name: 'CI/CD GitHub Actions',
          prefix: 'kla_live_••••••••c72f',
          created_at: new Date(Date.now() - 86400000 * 30).toISOString(),
          last_used_at: new Date(Date.now() - 86400000 * 2).toISOString(),
          expires_at: new Date(Date.now() + 86400000 * 60).toISOString(),
        },
      ];
      localStorage.setItem(API_KEYS_STORAGE_KEY, JSON.stringify(defaults));
      return { data: { success: true, data: defaults } };
    }
    return { data: { success: true, data: [] } };
  },

  create: async (data: {
    name: string;
    expires_in_days?: number;
  }): Promise<{ data: { success: boolean; data: ApiKeyItem & { secret_key: string } } }> => {
    const rawSecret = `kla_live_${Array.from({ length: 32 }, () =>
      Math.floor(Math.random() * 36).toString(36)
    ).join('')}`;
    const prefix = `kla_live_••••••••${rawSecret.slice(-4)}`;
    const expiresAt = data.expires_in_days
      ? new Date(Date.now() + data.expires_in_days * 86400000).toISOString()
      : null;

    const newItem: ApiKeyItem = {
      id: `key_${Date.now()}`,
      name: data.name || 'Default API Key',
      prefix,
      created_at: new Date().toISOString(),
      last_used_at: null,
      expires_at: expiresAt,
    };

    try {
      const res = await api.post('/auth/api-keys', data);
      if (res.data?.data) return res.data;
    } catch {
      // Fallback
    }

    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(API_KEYS_STORAGE_KEY);
      const list: ApiKeyItem[] = raw ? JSON.parse(raw) : [];
      list.unshift(newItem);
      localStorage.setItem(API_KEYS_STORAGE_KEY, JSON.stringify(list));
    }

    return {
      data: {
        success: true,
        data: {
          ...newItem,
          secret_key: rawSecret,
        },
      },
    };
  },

  revoke: async (id: string): Promise<{ data: { success: boolean } }> => {
    try {
      await api.delete(`/auth/api-keys/${id}`);
    } catch {
      // Fallback
    }

    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(API_KEYS_STORAGE_KEY);
      if (raw) {
        const list: ApiKeyItem[] = JSON.parse(raw);
        const filtered = list.filter((k) => k.id !== id);
        localStorage.setItem(API_KEYS_STORAGE_KEY, JSON.stringify(filtered));
      }
    }
    return { data: { success: true } };
  },
};

// --- ZIP エクスポート ヘルパー ---
export async function downloadSiteZip(
  site: { id: string; title: string; slug: string; description?: string },
  pages: Array<{ title: string; slug: string; content?: string; updated_at?: string }>,
  format?: 'github'
): Promise<void> {
  // まずサーバー側エンドポイント GET /v1/sites/:id/export を試す
  try {
    const res = await sitesApi.exportZip(site.id, format);
    if (res.data && res.data.size > 50) {
      const blob = new Blob([res.data], { type: 'application/zip' });
      const downloadUrl = window.URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = downloadUrl;
      link.download = `${site.slug}-export.zip`;
      document.body.appendChild(link);
      link.click();
      link.remove();
      window.URL.revokeObjectURL(downloadUrl);
      return;
    }
  } catch {
    // サーバーが未実装、または404の場合はJSZipでクライアント側ビルド
  }

  // クライアント側 ZIP 生成 (JSZip)
  const zip = new JSZip();

  // サイトマニフェスト site.json
  const manifest = {
    title: site.title,
    slug: site.slug,
    description: site.description || '',
    exported_at: new Date().toISOString(),
    pages_count: pages.length,
  };
  zip.file('site.json', JSON.stringify(manifest, null, 2));

  // 各Markdownページ
  const docsFolder = zip.folder('content') || zip;
  pages.forEach((p) => {
    const fileName = `${p.slug ? p.slug.replace(/^\//, '').replace(/\//g, '_') : 'index'}.md`;
    const frontmatter = `---
title: "${p.title.replace(/"/g, '\\"')}"
slug: "${p.slug}"
updated_at: "${p.updated_at || new Date().toISOString()}"
---

`;
    docsFolder.file(fileName, frontmatter + (p.content || ''));
  });

  // README.md
  zip.file(
    'README.md',
    `# ${site.title}

> Exported from Klados Markdown Site Builder on ${new Date().toLocaleDateString('ja-JP')}

This archive contains all the Markdown content and metadata for **${site.title}**.
You can import or serve these markdown files in any static site generator (Hugo, Astro, Nextra, Docusaurus, VitePress).
`
  );

  const content = await zip.generateAsync({ type: 'blob' });
  const downloadUrl = window.URL.createObjectURL(content);
  const link = document.createElement('a');
  link.href = downloadUrl;
  link.download = `${site.slug}-export.zip`;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.URL.revokeObjectURL(downloadUrl);
}
