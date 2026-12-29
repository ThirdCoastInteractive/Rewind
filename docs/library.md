# Library

The library is every video Rewind has archived, plus the people and channels those videos belong to.

## Videos

Open **Library** to search the grid. **Video details** searches titles and descriptions. Choose **Transcripts** for spoken words, **Chapters** for generated context, or **Comments** for a reply. Use **Filters** to narrow results by uploader or tag.

Results update as you type. Press Enter or choose **Search** to submit immediately, including for a single character. The last unquoted word matches prefixes. Quotes keep a phrase together, and a minus sign excludes a word. For example, `"summer break" -trailer` excludes trailers. Combine fields with `intitle:"interview" intranscript:"summer break"` to require both matches.

Use the page numbers below the grid or enter a page in **Jump to**. The left and right arrow keys move between pages when you’re not editing a field. The page and filters stay in the address bar. Use Back after opening a video to return to the same place in the grid.

Transcript results can appear before the highlighted excerpts finish loading. Rewind prepares the next page in the background when the tab is visible and data saving is off.

**Ready to clip** checks up to the first 2,000 candidates in the selected order. It requires speech and current chapters covering at least 95% of the transcript timeline after processing exclusions. Narrow the search for a larger library.

Signed-in users start in **Mine**, which records videos they archived or explicitly saved. **Shared library** shows the reusable OSS archive. Viewing or making clips does not automatically add a video to Mine. Save adds personal membership; Remove from Mine removes that membership while preserving the shared video and its files. Live workspaces retain their tenant access boundaries.

Useful filters:

- **Uploader** — one channel
- **Tags** — comma-separated
- **Duration**, **has clips**, **has markers**
- Sort by archived date, published date, duration, or size

Click a card to open the watch page. From a channel or creator page, **Videos** can already be filtered to that uploader.

## Channels

Open **Library → Creators** and select the channel grouping filter to browse uploaders alongside creator groups. The older `/channels` URL redirects to this directory. Open a channel to see its videos, harvested outlinks and mentions, wiki pages, and follow controls.

Channel identity is the platform account (YouTube channel, X profile, and so on), not a person. One person with accounts on several sites is a **creator**.

To archive a whole channel or playlist, paste the URL on **Home**. Already-archived videos are skipped.

## Creators

**Creators** groups a person's channels across platforms. The Directory tab loads searchable channels and groups; Suggestions loads when opened. Review and merge matching identities, or select channels and preview a grouping yourself before saving it.

Use a creator when you want one search, one wiki home, and one follow set for someone who publishes in more than one place.

## Follows

**Follows** watches a channel URL on a schedule and queues new uploads. Enable, pause, or remove a follow without deleting videos you already have.

Follows are how Rewind does recurring archival. Worker counts and cookies still live in Admin / Settings; the follow itself is just the watch list.

## Network

**Network** is a live graph of outlinks, mentions, comments, and wiki links between archived channels. Same-creator channels cluster together.

Select a node to inspect evidence, open supporting videos, follow the account, or jump to attached wiki pages. Harvested edge weights are observation counts, not proof of a relationship.

## Visual search

**Visual search** finds scenes by a text description or a reference image after videos have been visually indexed. Lexical transcript search stays on **Videos**. Indexing is optional and runs in `rewind-ml`.
