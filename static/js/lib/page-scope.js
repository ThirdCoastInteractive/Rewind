// Page-owned resources are disposed before the SSE page replacement.
const scope = window.RewindPage?.scope;
const timeoutCleanups = new Map();
const frameCleanups = new Map();
export function onPageCleanup(fn) { return scope?.cleanup(fn) || (() => {}); }
export function listen(target, type, callback, options) {
  target.addEventListener(type, callback, options);
  onPageCleanup(() => target.removeEventListener(type, callback, options));
}
export function observe(observer) { onPageCleanup(() => observer.disconnect()); return observer; }
export function pageInterval(callback, delay) {
  const id = setInterval(callback, delay);
  onPageCleanup(() => clearInterval(id));
  return id;
}
export function pageTimeout(callback, delay) {
  if (scope?.signal.aborted) return 0;
  const id = setTimeout(() => { timeoutCleanups.delete(id); release(); callback(); }, delay);
  const release = onPageCleanup(() => { clearTimeout(id); timeoutCleanups.delete(id); });
  timeoutCleanups.set(id, release);
  return id;
}
// Native clearTimeout cannot unregister the page-owned cleanup callback.
export function clearPageTimeout(id) {
  clearTimeout(id);
  timeoutCleanups.get(id)?.();
  timeoutCleanups.delete(id);
}
export function whenVisible(el, callback) {
  if (!el) return;
  const observer = observe(new IntersectionObserver(entries => {
    if (entries.some(entry => entry.isIntersecting)) { observer.disconnect(); callback(); }
  }));
  observer.observe(el);
}
export class PageMutationObserver extends MutationObserver {
  constructor(callback) { super(callback); onPageCleanup(() => this.disconnect()); }
}
export class PageResizeObserver extends ResizeObserver {
  constructor(callback) { super(callback); onPageCleanup(() => this.disconnect()); }
}
export function pageFrame(callback) {
  if (scope?.signal.aborted) return 0;
  const id = requestAnimationFrame(time => { frameCleanups.delete(id); release(); callback(time); });
  const release = onPageCleanup(() => { cancelAnimationFrame(id); frameCleanups.delete(id); });
  frameCleanups.set(id, release);
  return id;
}
export function cancelPageFrame(id) {
  cancelAnimationFrame(id);
  frameCleanups.get(id)?.();
  frameCleanups.delete(id);
}
export function pageFetch(url, options = {}) {
  const signal = scope && !options.keepalive ? (options.signal ? AbortSignal.any([scope.signal, options.signal]) : scope.signal) : options.signal;
  return fetch(url, { ...options, signal });
}
