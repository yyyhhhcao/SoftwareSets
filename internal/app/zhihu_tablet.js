// Presentation only; keep official navigation, login and editor handlers intact.
(() => {
  if (window.top !== window || location.hostname !== 'www.zhihu.com') return;
  const id = 'myenjoy-zhihu-tablet';
  if (document.getElementById(id)) return;
  const css = `
    html[data-myenjoy-zhihu] body { min-width: 0 !important; }
    html[data-myenjoy-zhihu] .AppHeader-inner {
      width: 100% !important; max-width: 1280px; min-width: 0 !important;
      box-sizing: border-box; padding-inline: 24px; gap: 12px;
    }
    html[data-myenjoy-zhihu] .AppHeader-Tabs { overflow-x: auto; min-width: 0; flex-shrink: 1; }
    html[data-myenjoy-zhihu] .AppHeader-Tab { flex-shrink: 0; padding-inline: 14px; }
    html[data-myenjoy-zhihu] .SearchBar { min-width: 0; }
    html[data-myenjoy-zhihu] .Topstory-container {
      width: calc(100% - 48px) !important; max-width: 1240px; min-width: 0 !important;
      gap: 24px; margin: 24px auto; box-sizing: border-box; align-items: flex-start;
    }
    html[data-myenjoy-zhihu] .Topstory-mainColumn { flex: 1; min-width: 0; width: auto !important; }
    html[data-myenjoy-zhihu] :is(.Topstory-sideBar, .GlobalSideBar, .Topstory-container > aside) { flex: 0 0 280px; width: 280px; min-width: 0; }
    html[data-myenjoy-zhihu] .Topstory-mainColumn .Card {
      border-radius: 20px; box-shadow: 0 4px 20px rgba(0,0,0,.04);
    }
    html[data-myenjoy-zhihu] .Topstory-mainColumn .TopstoryItem { padding: 24px; }
    html[data-myenjoy-zhihu] .Topstory-mainColumn .ContentItem-title { font-size: 20px; line-height: 1.55; }
    html[data-myenjoy-zhihu] .Topstory-mainColumn .RichContent-inner { font-size: 16px; line-height: 1.8; }
    html[data-myenjoy-zhihu] :is(.TopstoryTabs, .Topstory-tabs) { overflow-x: auto; border-radius: 20px; }
    html[data-myenjoy-zhihu] .QuestionHeader-content,
    html[data-myenjoy-zhihu] .QuestionHeader-footer-inner,
    html[data-myenjoy-zhihu] .Question-main,
    html[data-myenjoy-zhihu] .Profile-main {
      width: calc(100% - 48px) !important; max-width: 1160px; min-width: 0 !important;
      margin-inline: auto; box-sizing: border-box;
    }
    html[data-myenjoy-zhihu] .Question-mainColumn { flex: 1; min-width: 0; }
    html[data-myenjoy-zhihu] .Question-main .Card { border-radius: 18px; }
    @media (max-width: 1000px) {
      html[data-myenjoy-zhihu] :is(.Topstory-sideBar, .GlobalSideBar, .Topstory-container > aside),
      html[data-myenjoy-zhihu] .Question-sideColumn { display: none; }
      html[data-myenjoy-zhihu] .Question-mainColumn { width: 100% !important; }
      html[data-myenjoy-zhihu] .AppHeader-inner { padding-inline: 12px; gap: 4px; }
      html[data-myenjoy-zhihu] .AppHeader-Tab { padding-inline: 8px; }
    }
    @media (max-width: 600px) {
      html[data-myenjoy-zhihu] .Topstory-container,
      html[data-myenjoy-zhihu] .Question-main,
      html[data-myenjoy-zhihu] .QuestionHeader-content,
      html[data-myenjoy-zhihu] .QuestionHeader-footer-inner,
      html[data-myenjoy-zhihu] .Profile-main { width: calc(100% - 24px) !important; }
      html[data-myenjoy-zhihu] .Topstory-mainColumn .TopstoryItem { padding: 16px; }
      html[data-myenjoy-zhihu] .Topstory-mainColumn .ContentItem-title { font-size: 18px; }
    }
  `;
  function install() {
    if (!document.documentElement || document.getElementById(id)) return;
    const style = document.createElement('style');
    style.id = id; style.textContent = css;
    (document.head || document.documentElement).appendChild(style);
    document.documentElement.setAttribute('data-myenjoy-zhihu', '');
  }
  install();
  document.addEventListener('DOMContentLoaded', install, {once: true});
})();
