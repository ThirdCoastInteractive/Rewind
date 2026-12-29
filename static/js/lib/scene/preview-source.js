// Resolve only this private Show's canonical content sources for local preview.
// The document and public program output retain their capability-scoped URLs.
export function privatePreviewSource(src, noteId, origin) {
 if(!noteId||!src)return src;
 try {
  const url=new URL(src,origin);
  const match=url.pathname.match(/^\/api\/show-notes\/([^/]+)\/content\/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$/i);
  if(url.origin!==origin||!match||match[1]!==noteId)return src;
  return `/api/videos/${match[2]}/stream`;
 }catch{return src;}
}
