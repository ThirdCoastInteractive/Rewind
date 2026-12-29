export function networkURL(href, results = false) {
  const url = new URL(href, 'http://localhost');
  const params = new URLSearchParams();
  const bundle = (url.searchParams.get('bundle') || '').trim().toLowerCase();
  if (/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(bundle)) params.set('bundle', bundle);
  if (url.searchParams.get('hanging') === '1') params.set('hanging', '1');
  const node = (url.searchParams.get('node') || '').trim().toLowerCase();
  if (!results && /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(node)) params.set('node', node);
  if (results) params.set('results', '1');
  return '/network' + (params.size ? '?' + params.toString() : '');
}