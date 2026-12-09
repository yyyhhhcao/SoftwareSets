// Presentation only: keep the site's links, event handlers, login and session.
(() => {
  if (window.top !== window || location.hostname !== 'www.xiaohongshu.com') return;
  const styleID = 'myenjoy-xhs-tablet';
  if (document.getElementById(styleID)) return;

  // Shortest-column placement preserves feed order without moving Vue's nodes.
  function masonry(width, heights) {
    const gap = width < 600 ? 14 : 20;
    const columns = width >= 1160 ? 4 : width >= 780 ? 3 : 2;
    const cardWidth = (width - gap * (columns - 1)) / columns;
    const bottoms = Array(columns).fill(0);
    const positions = heights.map(height => {
      const column = bottoms.indexOf(Math.min(...bottoms));
      const position = {x: column * (cardWidth + gap), y: bottoms[column]};
      bottoms[column] += height + gap;
      return position;
    });
    return {cardWidth, positions, height: Math.max(0, ...bottoms) - (heights.length ? gap : 0)};
  }

  const css = `
    html[data-myenjoy-tablet] { --myenjoy-rail: 124px; }
    html[data-myenjoy-tablet] .side-bar {
      left: 16px !important; top: 50% !important; transform: translateY(-50%);
      width: 88px !important; min-width: 0 !important; height: auto !important;
      max-height: calc(100vh - 32px); margin: 0 !important; padding: 12px 6px !important;
      box-sizing: border-box; border-radius: 28px; overflow-y: auto !important;
      border: 1px solid var(--color-border, #ececef);
      box-shadow: 0 8px 32px rgba(0,0,0,.045);
    }
    html[data-myenjoy-tablet] .side-bar .side-bar-logo-wrapper,
    html[data-myenjoy-tablet] .side-bar .side-bar-top-logo { display: none !important; }
    html[data-myenjoy-tablet] .side-bar .channel-list {
      height: auto !important; padding: 0 !important; overflow: visible !important;
    }
    html[data-myenjoy-tablet] .side-bar .channel-list li {
      padding: 0 !important; min-height: 60px; justify-content: center;
      margin: 4px 0 !important; border-radius: 20px !important;
    }
    html[data-myenjoy-tablet] .side-bar .link-wrapper,
    html[data-myenjoy-tablet] .side-bar .side-bar-component {
      width: 100% !important; height: auto !important; min-height: 56px;
      padding: 7px 2px !important; box-sizing: border-box;
      display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 5px;
    }
    html[data-myenjoy-tablet] .side-bar .channel {
      margin: 0 !important; font-size: 12px !important; white-space: nowrap;
    }
    html[data-myenjoy-tablet] .side-bar .information-container {
      position: relative !important; padding: 8px 0 0 !important; font-size: 12px;
    }
    html[data-myenjoy-tablet] .main-content.with-side-bar {
      margin-left: var(--myenjoy-rail) !important; padding-left: 0 !important;
      width: calc(100% - var(--myenjoy-rail)) !important; min-width: 0 !important;
    }
    html[data-myenjoy-tablet] .header-container {
      left: var(--myenjoy-rail) !important; width: calc(100% - var(--myenjoy-rail)) !important;
    }
    html[data-myenjoy-tablet] .header-container > header {
      width: 100% !important; min-width: 0 !important; box-sizing: border-box;
      padding-left: 20px !important; padding-right: 20px !important;
    }
    html[data-myenjoy-tablet] .feeds-page {
      min-width: 0 !important; padding-left: 20px !important; padding-right: 20px !important;
    }
    html[data-myenjoy-tablet] .feeds-page .channel-container {
      max-width: 1260px; margin: 0 auto 16px; overflow-x: auto;
    }
    html[data-myenjoy-tablet] .feeds-page .channel-scroll-container {
      width: 100% !important; max-width: 100%;
    }
    html[data-myenjoy-tablet] .feeds-page .feeds-container[data-myenjoy-feed] {
      width: 100% !important; max-width: 1260px; margin: 0 auto;
      display: block !important; height: var(--myenjoy-feed-height) !important;
    }
    [data-myenjoy-feed] > .note-item {
      position: absolute !important; left: 0 !important; top: 0 !important;
      width: var(--myenjoy-card-width) !important;
      transform: translate(var(--myenjoy-x), var(--myenjoy-y)) !important;
    }
    [data-myenjoy-feed] > .note-item .cover {
      width: 100% !important; height: auto !important;
      aspect-ratio: var(--myenjoy-cover-ratio, .75); border-radius: 18px !important;
    }
    [data-myenjoy-feed] > .note-item .cover img { width: 100%; height: 100%; object-fit: cover; }
    [data-myenjoy-feed] > .note-item .footer { padding: 10px 4px 6px !important; }
    @media (max-width: 640px) {
      html[data-myenjoy-tablet] { --myenjoy-rail: 92px; }
      html[data-myenjoy-tablet] .side-bar { left: 8px !important; width: 72px !important; }
      html[data-myenjoy-tablet] .feeds-page { padding-left: 10px !important; padding-right: 10px !important; }
    }
  `;

  const set = (element, key, value) => {
    if (element.style.getPropertyValue(key) !== value) element.style.setProperty(key, value);
  };
  let queued = false;
  const observed = new Set();
  const resize = new ResizeObserver(() => schedule());
  function schedule() {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => { queued = false; layout(); });
  }
  function layout() {
    // Login and standalone note/detail pages retain the site's original layout.
    const supported = !!document.querySelector('.side-bar');
    document.documentElement.toggleAttribute('data-myenjoy-tablet', supported);
    const live = new Set();
    document.querySelectorAll('.feeds-page .feeds-container').forEach(feed => {
      const cards = Array.from(feed.children).filter(node => node.matches('.note-item'));
      // Grouped results have their own headings/positioning; leave those intact.
      if (!supported || !cards.length || feed.querySelector('.feeds-group-header')) {
        feed.removeAttribute('data-myenjoy-feed');
        return;
      }
      const width = Math.min(1260, feed.parentElement.clientWidth -
        parseFloat(getComputedStyle(feed.parentElement).paddingLeft || 0) -
        parseFloat(getComputedStyle(feed.parentElement).paddingRight || 0));
      if (width < 240 || !feed.getClientRects().length) return;
      const {cardWidth} = masonry(width, []);
      cards.forEach(card => {
        const cover = card.querySelector('.cover');
        if (cover && !card.style.getPropertyValue('--myenjoy-cover-ratio')) {
          const rect = cover.getBoundingClientRect();
          const ratio = rect.height > 0 ? rect.width / rect.height : .75;
          set(card, '--myenjoy-cover-ratio', String(Math.max(.5, Math.min(2, ratio))));
        }
        set(card, '--myenjoy-card-width', cardWidth + 'px');
      });
      feed.setAttribute('data-myenjoy-feed', '');
      const result = masonry(width, cards.map(card => card.getBoundingClientRect().height));
      cards.forEach((card, index) => {
        set(card, '--myenjoy-x', result.positions[index].x + 'px');
        set(card, '--myenjoy-y', result.positions[index].y + 'px');
      });
      set(feed, '--myenjoy-feed-height', result.height + 'px');
      [feed, ...cards].forEach(node => {
        live.add(node);
        if (!observed.has(node)) { observed.add(node); resize.observe(node); }
      });
    });
    observed.forEach(node => {
      if (!live.has(node)) { resize.unobserve(node); observed.delete(node); }
    });
  }
  function start() {
    if (document.getElementById(styleID)) return;
    const style = document.createElement('style');
    style.id = styleID;
    style.textContent = css;
    document.head.appendChild(style);
    // Ignore our CSS custom properties to avoid mutation/resize feedback loops.
    new MutationObserver(records => {
      if (records.some(record => record.type === 'childList' || record.attributeName === 'class')) schedule();
    }).observe(document.body, {childList: true, subtree: true, attributes: true, attributeFilter: ['class']});
    window.addEventListener('resize', schedule, {passive: true});
    window.addEventListener('pageshow', schedule);
    schedule();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, {once: true});
  else start();
})();
