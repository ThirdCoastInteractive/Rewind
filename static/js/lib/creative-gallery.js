// Fetch only visible profiles, and only productions containing characters.
function bindGallery() {
  const section = document.querySelector('[data-creative-person]');
  if (!section || section.dataset.loaded) return;
  section.dataset.loaded = '1';
  const gallery = section.querySelector('[data-creative-gallery]');
  const person = section.dataset.creativePerson;
  const observer = new IntersectionObserver(async entries => {
    if (!entries.some(entry => entry.isIntersecting)) return;
    observer.disconnect();
    const get = async path => {
      const response = await fetch('/api/creative/projects' + path);
      if (!response.ok) throw new Error('Gallery unavailable');
      return response.json();
    };
    try {
      const projects = await get('');
      for (const project of projects) {
        if (!section.isConnected) return;
        if (!project.counts?.character) continue;
        const items = Object.values((await get('/' + encodeURIComponent(project.id))).items || {});
        for (const item of items.filter(i => i.kind === 'character' && i.data.person_id === person)) {
          const link = document.createElement('a');
          link.className = 'person-video-card';
          link.href = '/creative?' + new URLSearchParams({project:project.id, tab:'visual', person, character:item.id});
          const pic = items.find(i => i.kind === 'reference' && i.data.character_id === item.id && ['approved','locked'].includes(i.status));
          if (pic) {
            const image = document.createElement('img');
            image.alt = pic.name;
            image.loading = 'lazy';
            image.src = '/api/creative/media/' + encodeURIComponent(pic.id) + '?project=' + encodeURIComponent(project.id);
            link.append(image);
          }
          link.append(document.createTextNode(item.name + ' · ' + project.name));
          const skins = items.filter(i => i.kind === 'skin' && i.data.character_id === item.id);
          if (skins.length) {
            const note = document.createElement('small');
            note.textContent = skins.map(i => i.name).join(' / ');
            link.append(note);
          }
          gallery.append(link);
        }
      }
      if (!gallery.children.length) gallery.textContent = 'No characters linked yet.';
    } catch {
      if (!gallery.children.length) gallery.textContent = 'Open Creative to view your characters.';
    }
  });
  observer.observe(section);
}
document.addEventListener('DOMContentLoaded', bindGallery);
window.addEventListener('rewind:page-ready', bindGallery);
bindGallery();
