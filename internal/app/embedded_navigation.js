// Keep links and form submissions (including POST bodies) in this platform view.
(() => {
  if (window.top !== window || !/^https?:$/.test(location.protocol)) return;
  const webURL = value => {
    try {
      const url = new URL(String(value), document.baseURI);
      if ((url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password) return url.href;
      if (url.protocol === 'blob:' && /^https?:/.test(url.pathname)) return url.href;
    } catch (_) {}
    return '';
  };
  function prepareForm(form, submitter) {
    if (!form || !webURL(form.action || location.href)) return;
    form.target = '_self';
    if (submitter) submitter.formTarget = '_self';
  }
  window.addEventListener('click', event => {
    const element = event.target && (event.target.nodeType === 1 ? event.target : event.target.parentElement);
    if (!element || !element.closest) return;
    const link = element.closest('a[href], area[href]');
    if (link && !link.hasAttribute('download') && webURL(link.href)) link.target = '_self';
    const button = element.closest('button, input[type="submit"], input[type="image"]');
    if (button && button.form) prepareForm(button.form, button);
  }, true);
  window.addEventListener('submit', event => prepareForm(event.target, event.submitter), true);
  const nativeSubmit = HTMLFormElement.prototype.submit;
  HTMLFormElement.prototype.submit = function() {
    prepareForm(this);
    return nativeSubmit.call(this);
  };

  // Support opening an empty tab first and assigning its URL asynchronously,
  // without unloading the current document until the destination is available.
  window.open = function(value) {
    let closed = false;
    let destination = location.href;
    const go = (value, replace) => {
      const address = webURL(value);
      if (closed || !address) return;
      destination = address;
      if (replace) location.replace(address);
      else location.assign(address);
    };
    const pendingLocation = {
      get href() { return destination; },
      set href(value) { go(value, false); },
      assign(value) { go(value, false); },
      replace(value) { go(value, true); },
      toString() { return destination; }
    };
    const handle = {
      get location() { return pendingLocation; },
      set location(value) { go(value, false); },
      get closed() { return closed; },
      close() { closed = true; },
      focus() { window.focus(); },
      blur() {}
    };
    if (value != null && String(value).trim() !== '' && String(value) !== 'about:blank') {
      if (!webURL(value)) return null;
      go(value, false);
    }
    return handle;
  };
})();
