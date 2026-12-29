# Examples

Ways to use a Rewind you already installed. Setup, the first account, and the Whisper install are in [Getting started](getting-started.md).

The screenshots and short recordings in the [README](../README.md) come from the isolated media fixture, not from a private archive.

## Save a video before it disappears

1. Open **Home**.
2. Paste a video, channel, or playlist URL. YouTube, Vimeo, X, and the other [yt-dlp sites](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md) are accepted.
3. Click **SUBMIT JOB**.

Progress is on **Activity → Downloads**. When the file is in, the video shows up under **Library → Videos**, in **Mine**. A channel or playlist URL skips videos you already have.

To queue a page while you are browsing, install the extension from **Settings → Extension**. See [Browser extension](browser-extension.md).

Transcripts wait until a Whisper model is installed under **Admin → Instance → Models & ML**. Until then, jobs sit on **Jobs** as `waiting_model`.

## Find a sentence

Open **Library**, choose **Transcripts**, and put the sentence in quotes. Switch to **Video details** to search titles and descriptions, or choose **Chapters** or **Comments**. **Mine** is what you archived or saved. **Shared library** is the reusable archive on that server. Watching a shared video does not put it in Mine; **Save** does.

On a watch page, open **Transcript**, type a word, and click the line. Playback jumps to that moment. **Context** chapters the same transcript after analysis has run.

Player keys: Space plays and pauses, Left and Right seek 5 seconds, `Shift+M` drops a marker, `Shift+I` and `Shift+O` set a clip range. The full list is in [Keyboard shortcuts](keyboard-shortcuts.md). Rebind them under **Settings → Keybindings**.

## Cut that moment

Open the watch page and set an in and out, or open **Cut** for the zoomable timeline, subtitle alignment, color filters, and crop variants. Export writes a file you can download from your export history under **Activity → Exports**.

## Build a compilation

Save the beats you want as clips. Open **Studio → Stitch**, start a project or open one, and put those clips on the timeline with title cards and overlays. Export an explicit revision so a later edit does not replace the file you already rendered.

## Follow a channel

Open **Follows**, add the channel URL, and leave it on a schedule. New uploads are queued. Pause or remove the follow without deleting videos you already archived. Cookies for age-restricted sites stay in **Settings**.

One person with several platforms is a **creator**. Group those channels from **Library → Creators**, then search and follow them as one source. Details are in [Library](library.md).

## See how channels connect

**Network** draws outlinks, mentions, comments, and wiki links between archived channels. Channels that belong to the same creator sit together. Select a node for the evidence, the videos, and the wiki pages. A thick edge is a count of observations, not proof of a relationship.

## Read a channel

**Research → Channel analyzer** lists archived channels. Open one to read the stored rollup: upload pace, views, and the split between this channel and the creator's other channels. The page does not fetch live YouTube numbers.

## Find a picture

**Research → Scenes** searches videos that have a scene index. Describe a frame ("a person holding a red guitar") or upload a reference image. Spoken words stay on **Videos**. Indexing is optional and runs in `rewind-ml`.

## Look at comment patterns

**Research → Investigate** is a desk over comments already in the archive. Search a name or author id, pin someone to the watchlist, and read open flags and campaigns. The page says what it is for: observe, do not moderate. Scores and style matches are not an identity.

## Run a show

Open **Show notes** and write the rundown in Markdown. A heading is a section. A `rewind://clip/…` link or a video URL, with a time range, is a source. Planning, Recording, and Directing are layouts of the same note. `/show/{code}` is the public page to put in an OBS browser source. The markup is in [Show notes](show-notes.md).

## Hand the archive to an agent

1. Open **Settings → MCP** and create a token. The `rw_…` secret is shown once.
2. Point the client at `http://localhost:8080/mcp` with `Authorization: Bearer rw_…`. Use your real origin if Rewind is not on that port.
3. For a quote or a compilation, the agent starts with `get_clipping_workflow`. For a Short, TikTok, Reel, or portrait teaser, it starts with `get_shortform_workflow`.

A checkout also includes those two workflows as skills in `.agents/skills/`. Search, cuts, stitch edits, export, and upload stay on Rewind MCP. Connection details are in [MCP](mcp.md). Clipping rules live in the wiki: [Access the clipping wiki](clipping.md).
