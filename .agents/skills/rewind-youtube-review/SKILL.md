---
name: rewind-youtube-review
description: Review Rewind clips and Stitch projects for YouTube Community Guidelines, harassment, on-screen text, advertiser suitability and third-party rights. Use for pre-publication checks of speech, screen shares, subtitles, teasers, titles or thumbnails, including risks a bleep leaves visible.
---

# Review the edit a viewer will see

Use Rewind MCP for the media. Start with `get_clipping_workflow` or `get_shortform_workflow` for the known source, creator or channel. Identify the requested cut, revision and intended audience. For routine preflight, use `validate_stitch_project` and `get_validation_evidence`. Both can append check history. For a strictly read-only audit, skip these calls, new preview renders and evidence writes. Use saved metadata and existing media and mark gaps explicitly. Distinguish confirmed mechanical defects, warnings and unchecked media from your contextual review. Keep the review separate from any request to edit, withdraw, submit, export or publish.

## Establish the evidence

Use `get_stitch_project`, `get_stitch_captions` and, for an existing editor document, `stitch_inspect`. Record the resolved order, tracks, effects, manual marks and caption mode. First inspect or render can initialize a legacy editor document. During a strictly read-only review of legacy work, use the existing source spans and available renders and state the limitation.

Identify the actual selected cover and live title, plus any alternate variants intended for use. Check the description, credits, links, tags, chapters and playlist. Use `preview_title_cover_pair` with `project_id`, `expected_revision` and the intended `options.variant`. Inspect the selected rendered asset. If the image cannot be viewed, mark it unchecked. A thumbnail ID only identifies the asset.

## Read and watch in context

1. Use bounded `get_transcript` windows around each concern, including what was said immediately before and after. Identify who speaks, who is targeted, whose material is playing, whether a statement is being quoted or challenged, and what the next reaction adds. Check disputed allegations separately from profanity.
2. Review the teaser on its own. Recheck the retained sequence across cuts, including the response after each removal. A cut can turn a rebuttal into an apparent endorsement or make the host appear to say a guest's line. Preserve the correction where the viewer needs it.
3. When previews are in scope, queue `preview_project_contact_sheet` with `project_id`, `expected_revision` and a fresh `operation_key`. Poll `get_project_preview` with the project and returned `task_id`. Check the rendered revision. Use `get_video_contact_sheet` to locate source screen changes and `get_video_frames` for detail. Inspect browser switches, scrolling, pauses, chat, queued submissions, notifications, usernames, contact information, embedded captions, slurs and instructions to contact someone. Check the edges of the screen and the next item underneath the active one. Read the image directly. If OCR is available, use its hits to locate frames and verify visually.
4. Pair each suspect frame with the speech at that time. Check the finished composition with `stitch_frame` using project ID, revision, a unique operation key and `frame_time_us`. Inherit the saved settings. Check entry, middle, exit, transitions and repeated occurrences. Inspect separate subtitle tracks as text. A mute leaves screen text intact. A single still can miss a brief flash.
5. Use [audio review](../rewind-clip/references/audio-review.md) for the mix. Check for audible speech or music underneath the host. Record which intervals were heard, seen, sampled or unavailable.

## Make separate judgments

Check the applicable current official policy before making a policy claim. Link the relevant section and say when current policy could not be verified. Keep show preferences separate from platform rules.

| Question | What to examine |
| --- | --- |
| [Community Guidelines](https://support.google.com/youtube/answer/9288567) | Check child safety, threats, sensitive imagery, [violence](https://support.google.com/youtube/answer/2802008), harmful conduct and other relevant categories. Identify any contextual explanation present in the edit itself. Treat exceptions as uncertain. |
| [Harassment](https://support.google.com/youtube/answer/2802268) and [hate speech](https://support.google.com/youtube/answer/2801939) | Identify repeated targeting, personal information, instructions to pile on, attacks tied to protected characteristics and treatment of minors. Distinguish criticism of conduct from abuse directed at a person or group. Check whether the title or cover intensifies targeting. |
| [Advertiser suitability](https://support.google.com/youtube/answer/6162278) | Assess the opening, frequency and prominence of strong language, sensitive topics, imagery, title and cover. State monetization concerns separately from removal or age-restriction concerns. |
| [Copyright](https://support.google.com/youtube/answer/2797466) and permission | Identify third-party clips, music, extended uninterrupted playback and restrictions on sharing the source recording. Note the host's contribution and any evidence of permission. Credit, commentary and duration alone cannot establish clearance. |

Tie the result to the exact saved revision and export. Check the visible subject, reaction, title and thumbnail against the footage. Report any unsupported implication. Respect the requested scope of audio checks. When required tests pass, move on unless a distinct issue needs investigation. Keep any new redaction targeted to the affected time and area.

## Give the editor a decision

Lead with issues requiring a hold or human judgment. Then list specific changes and acceptable passages whose context must stay. For each finding give project time, source time, affected surface, concise evidence, category, recommended action and how to verify it. Paraphrase abuse and redact private details.

For example, if a muted insult remains legible in a paused post, identify every visible interval, recommend reframing or removing the post and recheck the whole interval including the teaser. If a correction is missing, recommend restoring it and listening across the new join. Avoid suppressing an entire story when a narrow edit resolves the concern.

State the reviewed revision, evidence gaps and residual risks. Avoid promises about enforcement, ad revenue or copyright outcomes. When fixes are requested, use [rewind-clip](../rewind-clip/SKILL.md) and repeat the affected checks on the saved revision.
