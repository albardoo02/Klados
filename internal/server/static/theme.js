// 画面が出る前に、選んだ明暗を当てる（後から当てると一瞬ちらつくため）
(() => {
  const root = document.documentElement;
  root.classList.add("js");
  if (root.dataset.dark === "off") return; // 暗い表示を使わないサイト
  try {
    const t = localStorage.getItem("klados-theme");
    if (t === "dark" || t === "light") root.dataset.theme = t;
  } catch { /* 保存が使えないブラウザでは端末の設定に従う */ }
})();
