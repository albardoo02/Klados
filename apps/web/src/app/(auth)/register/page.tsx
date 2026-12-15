import { redirect } from 'next/navigation';

// メールアドレスでの新規登録・メール認証は廃止。アカウントはプロバイダログイン時に作成される
export default function Page() {
  redirect('/login');
}
