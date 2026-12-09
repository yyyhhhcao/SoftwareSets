// Responsive presentation for Tieba's home, forum and thread pages only.
// Preserve the original DOM, links and event handlers (including login/editors).
(() => {
  if (window.top !== window || location.hostname !== 'tieba.baidu.com') return;
  const id = 'myenjoy-tieba-tablet';
  if (document.getElementById(id)) return;
  const css = `
    html[data-myenjoy-tieba] {
      background: #f4f5f8; scroll-padding-top: 20px;
    }
    html[data-myenjoy-tieba] body {
      min-width: 0 !important; background: #f4f5f8 !important;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Microsoft YaHei", sans-serif;
    }
    html[data-myenjoy-tieba] :is(#container, #content, .wrap1, .wrap2, .main-sec) {
      min-width: 0 !important; max-width: 1180px !important;
      width: calc(100% - 32px) !important; margin-left: auto !important; margin-right: auto !important;
      box-sizing: border-box;
    }
    html[data-myenjoy-tieba] :is(#container, .wrap1, .wrap2) :is(#content, .main-sec) {
      width: 100% !important;
    }
    html[data-myenjoy-tieba] :is(.search_top, .search_bright, .head_right_region) {
      min-width: 0 !important; max-width: 100% !important; box-sizing: border-box;
    }
    html[data-myenjoy-tieba] :is(.search_ipt, #kw) {
      border-radius: 14px; font-size: 16px; max-width: 100%; box-sizing: border-box;
    }
    html[data-myenjoy-tieba] :is(.search_btn, .search_btn_enter_ba, .search_btn_search_all) {
      border-radius: 12px; min-height: 40px;
    }
    html[data-myenjoy-tieba] :is(#frs_nav, .nav_list) {
      max-width: 100%; box-sizing: border-box; border-radius: 18px;
    }
    html[data-myenjoy-tieba] #frs_nav {
      overflow-x: auto; scrollbar-width: thin;
    }

    /* Home: keep followed forums beside the feed instead of three narrow columns. */
    html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] {
      display: grid !important; grid-template-columns: 196px minmax(0, 1fr);
      align-items: start; gap: 20px; padding: 16px 0 !important; background: transparent !important;
    }
    html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell]::after {
      display: none !important;
    }
    html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] > .left-sec {
      grid-column: 1; grid-row: 1 / span 20; position: sticky; top: 16px;
      width: 100% !important; float: none !important; margin: 0 !important;
      max-height: calc(100vh - 32px); overflow-y: auto;
      padding: 16px 12px; box-sizing: border-box; background: #fff;
      border: 1px solid #e9ebef; border-radius: 24px;
    }
    html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] > :not(.left-sec) {
      grid-column: 2; min-width: 0 !important; width: 100% !important;
      max-width: 100%; float: none !important; margin-left: 0 !important;
      margin-right: 0 !important; box-sizing: border-box;
    }
    html[data-myenjoy-tieba="home"] .left-sec :is(#likeforumwraper, .forum_list, .category) {
      max-width: 100%; width: auto !important;
    }
    html[data-myenjoy-tieba="home"] .left-sec a {
      line-height: 1.8; border-radius: 10px;
    }

    /* Forum: roomy post cards; auxiliary controls stay accessible below on narrow windows. */
    html[data-myenjoy-tieba="forum"] .frs_content {
      display: grid !important; grid-template-columns: minmax(0, 1fr) 240px;
      gap: 20px; background: transparent !important; width: 100% !important;
    }
    html[data-myenjoy-tieba="forum"] .frs_content > :is(.left_section, .right_section) {
      min-width: 0 !important; width: auto !important; float: none !important; margin: 0 !important;
    }
    html[data-myenjoy-tieba="forum"] :is(#thread_list, .threadlist_bright) {
      width: 100% !important; padding: 0 !important; background: transparent !important;
    }
    html[data-myenjoy-tieba] :is(.j_thread_list, .j_feed_li) {
      width: auto !important; margin: 0 0 14px !important; padding: 20px !important;
      background: #fff !important; border: 1px solid #e9ebef !important;
      border-radius: 20px; box-sizing: border-box; box-shadow: 0 3px 16px rgba(30,40,65,.025);
    }
    html[data-myenjoy-tieba="forum"] .j_thread_list .t_con {
      width: 100% !important; padding: 0 !important; display: flex; gap: 12px;
    }
    html[data-myenjoy-tieba="forum"] .j_thread_list .col2_left {
      flex: 0 0 48px; width: 48px !important; float: none !important;
    }
    html[data-myenjoy-tieba="forum"] .j_thread_list .col2_right {
      flex: 1; min-width: 0; width: auto !important; float: none !important;
    }
    html[data-myenjoy-tieba="forum"] :is(.threadlist_lz, .threadlist_detail, .threadlist_title, .threadlist_abs) {
      width: auto !important; max-width: 100%; box-sizing: border-box;
    }
    html[data-myenjoy-tieba="forum"] .threadlist_title a {
      font-size: 18px !important; line-height: 1.55; white-space: normal !important;
      overflow-wrap: anywhere;
    }
    html[data-myenjoy-tieba="forum"] :is(.threadlist_abs, .threadlist_abs_onlyline) {
      font-size: 15px; line-height: 1.65; margin-top: 8px;
    }
    html[data-myenjoy-tieba="forum"] .threadlist_rep_num {
      border-radius: 12px; background: #f0f3fc; color: #4968c5;
    }
    html[data-myenjoy-tieba="forum"] .threadlist_media {
      max-width: 100%; display: flex; flex-wrap: wrap; gap: 8px;
    }
    html[data-myenjoy-tieba="forum"] .threadlist_media img {
      border-radius: 12px; max-width: 100%; object-fit: cover;
    }

    /* Thread reading: wide article area and compact author rail. No changes to reply inputs. */
    html[data-myenjoy-tieba="thread"] #pb_content {
      display: grid; grid-template-columns: minmax(0, 1fr) 220px; gap: 20px;
      width: 100% !important; max-width: 1180px; margin: 0 auto; background: transparent;
    }
    html[data-myenjoy-tieba="thread"] #pb_content > :is(.left_section, .right_section) {
      width: auto !important; min-width: 0; float: none !important; margin: 0 !important;
    }
    html[data-myenjoy-tieba="thread"] :is(.p_postlist, .p_thread) {
      width: 100% !important; background: transparent !important;
    }
    html[data-myenjoy-tieba="thread"] .l_post {
      display: flex; align-items: stretch; width: 100% !important; box-sizing: border-box;
      margin: 0 0 16px; border: 1px solid #e9ebef; border-radius: 22px; background: #fff !important;
    }
    html[data-myenjoy-tieba="thread"] .l_post .d_author {
      flex: 0 0 92px; width: 92px !important; float: none !important; padding: 16px 6px;
      border-radius: 22px 0 0 22px; box-sizing: border-box; background: #f8f9fc !important;
    }
    html[data-myenjoy-tieba="thread"] .d_post_content_main {
      flex: 1; min-width: 0; width: auto !important; margin: 0 !important;
      padding: 22px !important; box-sizing: border-box; float: none !important;
    }
    html[data-myenjoy-tieba="thread"] .d_post_content {
      font-size: 17px !important; line-height: 1.8 !important;
      width: auto !important; overflow-wrap: anywhere;
    }
    html[data-myenjoy-tieba="thread"] .d_post_content :is(img, video) {
      max-width: 100% !important; height: auto; border-radius: 12px;
    }
    html[data-myenjoy-tieba="thread"] :is(.core_reply, .core_reply_content, .lzl_cnt) {
      max-width: 100%; width: auto !important; box-sizing: border-box;
    }
    html[data-myenjoy-tieba] :is(#frs_list_pager, .pb_list_pager) {
      width: auto !important; max-width: 100%; padding: 16px 0; line-height: 2;
    }
    html[data-myenjoy-tieba] :is(#frs_list_pager, .pb_list_pager) a {
      display: inline-block; min-height: 36px; min-width: 32px; border-radius: 10px;
    }
    @media (max-width: 980px) {
      html[data-myenjoy-tieba="forum"] .frs_content,
      html[data-myenjoy-tieba="thread"] #pb_content { grid-template-columns: minmax(0, 1fr); }
    }
    @media (max-width: 700px) {
      html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] { grid-template-columns: minmax(0, 1fr); }
      html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] > .left-sec {
        grid-row: auto; position: static; max-height: 220px;
      }
      html[data-myenjoy-tieba="home"] [data-myenjoy-tieba-shell] > :not(.left-sec) { grid-column: 1; }
      html[data-myenjoy-tieba] :is(.j_thread_list, .j_feed_li) { padding: 14px !important; }
      html[data-myenjoy-tieba="thread"] .l_post { flex-direction: column; }
      html[data-myenjoy-tieba="thread"] .l_post .d_author {
        flex-basis: auto; width: 100% !important; border-radius: 22px 22px 0 0;
      }
      html[data-myenjoy-tieba="thread"] .d_post_content_main { padding: 16px !important; }
    }
  `;
  function update() {
    const path = location.pathname;
    let kind = '';
    if ((path === '/' || path === '/index.html') && document.querySelector('.main-sec .left-sec')) kind = 'home';
    else if (/^\/f\/?$/.test(path) && document.querySelector('#thread_list')) kind = 'forum';
    else if (/^\/p\/\d+\/?$/.test(path) && document.querySelector('#pb_content .l_post')) kind = 'thread';
    if (kind) document.documentElement.setAttribute('data-myenjoy-tieba', kind);
    else document.documentElement.removeAttribute('data-myenjoy-tieba');
    document.querySelectorAll('[data-myenjoy-tieba-shell]').forEach(node => node.removeAttribute('data-myenjoy-tieba-shell'));
    if (kind === 'home') {
      const sidebar = document.querySelector('.main-sec .left-sec');
      sidebar.parentElement.setAttribute('data-myenjoy-tieba-shell', '');
    }
  }
  function start() {
    if (document.getElementById(id)) return;
    const style = document.createElement('style');
    style.id = id;
    style.textContent = css;
    document.head.appendChild(style);
    let queued = false;
    const schedule = () => {
      if (queued) return;
      queued = true;
      requestAnimationFrame(() => { queued = false; update(); });
    };
    // No polling, network requests, node replacement or login/session manipulation.
    new MutationObserver(schedule).observe(document.body, {childList: true, subtree: true});
    window.addEventListener('popstate', schedule);
    update();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, {once: true});
  else start();
})();
