// Package channelid derives a stable platform + identity key for a channel
// from yt-dlp metadata and source URLs.
package channelid

import (
	"net/url"
	"regexp"
	"strings"
)

// Identity is one distribution slot (a YouTube channel, a Rumble user, …).
type Identity struct {
	Platform     string
	Key          string // unique per platform
	ChannelID    string
	Uploader     string
	CanonicalURL string
	Groupable    bool
}

// Presentation contains a safe channel label and account-backed grouping status.
type Presentation struct {
	Platform  string
	Name      string
	Handle    string
	Groupable bool
}

var numericIdentity = regexp.MustCompile(`^[0-9]+$`)
var rawURLPath = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}/`)
var bareDomain = regexp.MustCompile(`(?i)^[a-z0-9-]+(?:\.[a-z0-9-]+)+$`)
var opaqueHexID = regexp.MustCompile(`(?i)^[0-9a-f]{32,64}$`)

// PlatformFromSrc classifies a video/channel URL into a short platform name.
func PlatformFromSrc(src string) string {
	s := strings.TrimSpace(src)
	if s == "" {
		return "other"
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return "other"
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch {
	case host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") || host == "youtu.be":
		return "youtube"
	case host == "rumble.com" || strings.HasSuffix(host, ".rumble.com"):
		return "rumble"
	case host == "vimeo.com" || strings.HasSuffix(host, ".vimeo.com"):
		return "vimeo"
	case host == "kick.com" || strings.HasSuffix(host, ".kick.com"):
		return "kick"
	case host == "twitter.com" || strings.HasSuffix(host, ".twitter.com") || host == "x.com" || strings.HasSuffix(host, ".x.com") || host == "t.co":
		return "twitter"
	case host == "twitch.tv" || strings.HasSuffix(host, ".twitch.tv"):
		return "twitch"
	case host == "bitchute.com" || strings.HasSuffix(host, ".bitchute.com"):
		return "bitchute"
	case host == "odysee.com" || strings.HasSuffix(host, ".odysee.com"):
		return "odysee"
	case host == "instagram.com" || strings.HasSuffix(host, ".instagram.com"):
		return "instagram"
	case host == "facebook.com" || strings.HasSuffix(host, ".facebook.com") || host == "fb.watch":
		return "facebook"
	case host == "reddit.com" || strings.HasSuffix(host, ".reddit.com") || host == "redd.it":
		return "reddit"
	default:
		return "other"
	}
}

// Present sanitizes stored channel metadata and reports whether it represents an account.
// It never uses an opaque identity key or media URL as a display name.
func Present(platform, name, identityKey, canonicalURL string) Presentation {
	platform = strings.ToLower(strings.TrimSpace(platform))
	if platform == "" || platform == "other" {
		if inferred := PlatformFromSrc(canonicalURL); inferred != "other" {
			platform = inferred
		} else if platform == "" {
			platform = "other"
		}
	}

	safeName := humanName(name, identityKey, canonicalURL)
	handle := profileHandle(platform, canonicalURL)
	if handle == "" {
		handle = identityHandle(platform, identityKey)
	}
	nativeID := platform == "youtube" && isYouTubeChannelID(identityKey)
	groupable := handle != "" || nativeID || recognizedProfileURL(platform, canonicalURL)
	if safeName != "" {
		groupable = true
	}
	if platform == "youtube" && isYouTubeCatalogURL(canonicalURL) {
		groupable = false
		handle = ""
	}
	return Presentation{Platform: platform, Name: safeName, Handle: handle, Groupable: groupable}
}

// FromMetadata builds an Identity from archived video fields.
func FromMetadata(src, uploader string, channelID, uploaderID *string, channelURL, uploaderURL string) Identity {
	profileURL := firstNonEmpty(channelURL, uploaderURL)
	canonicalURL := firstNonEmpty(profileURL, src)
	platform := PlatformFromSrc(firstNonEmpty(profileURL, src))
	id := Identity{
		Platform:     platform,
		Uploader:     strings.TrimSpace(uploader),
		ChannelID:    deref(channelID),
		CanonicalURL: canonicalURL,
	}
	profileIdentity := ""
	if profileURL != "" {
		profileIdentity = FromURL(profileURL).Key
	}
	id.Key = firstNonEmpty(id.ChannelID, deref(uploaderID), profileIdentity, id.Uploader, canonicalizeURL(id.CanonicalURL))
	if id.Key == "" {
		id.Key = "unknown"
	}
	presentation := Present(id.Platform, id.Uploader, firstNonEmpty(id.ChannelID, deref(uploaderID), profileIdentity), profileURLOrCanonical(profileURL, src))
	id.Platform = presentation.Platform
	id.Groupable = presentation.Groupable
	return id
}

func profileURLOrCanonical(profileURL, src string) string {
	if profileURL != "" {
		return profileURL
	}
	return src
}

func humanName(raw, identityKey, canonicalURL string) string {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, "://") || strings.HasPrefix(strings.ToLower(value), "www.") || rawURLPath.MatchString(strings.ToLower(value)) || (bareDomain.MatchString(value) && matchesSourceHostname(value, identityKey, canonicalURL)) {
		return ""
	}
	if numericIdentity.MatchString(value) || opaqueHexID.MatchString(value) || isYouTubeChannelID(value) || looksLikeUUID(value) || strings.HasPrefix(value, "@") {
		return ""
	}
	return value
}

func matchesSourceHostname(value, identityKey, canonicalURL string) bool {
	name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(value), "www."))
	for _, candidate := range []struct {
		value    string
		identity bool
	}{{value: canonicalURL}, {value: identityKey, identity: true}} {
		source := strings.TrimSpace(candidate.value)
		if source == "" {
			continue
		}
		if candidate.identity && !strings.Contains(source, "://") && !strings.Contains(strings.Trim(source, "/"), "/") {
			continue
		}
		if !strings.Contains(source, "://") {
			source = "https://" + source
		}
		u, err := url.Parse(source)
		if err == nil && u.User == nil && strings.ToLower(strings.TrimPrefix(u.Hostname(), "www.")) == name {
			return true
		}
	}
	return false
}

func identityHandle(platform, raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, "://") || strings.ContainsAny(value, `/\\`) || numericIdentity.MatchString(value) || opaqueHexID.MatchString(value) || isYouTubeChannelID(value) || looksLikeUUID(value) {
		return ""
	}
	if strings.HasPrefix(value, "@") {
		if !supportedPlatform(platform) {
			return ""
		}
		candidate := strings.TrimPrefix(value, "@")
		if candidate != "" && !numericIdentity.MatchString(candidate) && !opaqueHexID.MatchString(candidate) && !isYouTubeChannelID(candidate) && !looksLikeUUID(candidate) {
			return "@" + candidate
		}
		return ""
	}
	return ""
}

func profileHandle(platform, raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || PlatformFromSrc(value) != platform {
		return ""
	}
	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return ""
	}
	name := ""
	switch platform {
	case "youtube":
		if u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		var ok bool
		name, ok = youtubeProfileHandle(segs)
		if !ok {
			return ""
		}
	case "rumble":
		if len(segs) >= 2 && (strings.EqualFold(segs[0], "c") || strings.EqualFold(segs[0], "user")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2])) {
			name = segs[1]
		}
	case "kick", "twitch":
		if len(segs) == 1 && u.RawQuery == "" && !isMediaPath(segs[0]) {
			name = segs[0]
		}
	case "twitter":
		if len(segs) == 1 && u.RawQuery == "" && !isReservedSocialPath(segs[0]) {
			name = segs[0]
		}
	case "instagram":
		if len(segs) == 1 && u.RawQuery == "" && !isInstagramContentPath(segs[0]) {
			name = segs[0]
		}
	case "odysee":
		if strings.HasPrefix(segs[0], "@") {
			name = strings.SplitN(strings.TrimPrefix(segs[0], "@"), ":", 2)[0]
		}
	case "bitchute":
		if len(segs) >= 2 && (strings.EqualFold(segs[0], "channel") || strings.EqualFold(segs[0], "profile")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2])) {
			name = segs[1]
		}
	case "vimeo":
		if len(segs) >= 2 && (strings.EqualFold(segs[0], "user") || strings.EqualFold(segs[0], "channels")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2])) {
			name = segs[1]
		}
	case "facebook":
		if len(segs) == 1 && u.RawQuery == "" && !isFacebookContentPath(segs[0]) && !strings.EqualFold(segs[0], "profile.php") {
			name = segs[0]
		}
	case "reddit":
		if len(segs) >= 2 && (strings.EqualFold(segs[0], "user") || strings.EqualFold(segs[0], "u")) {
			name = segs[1]
		}
	}
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if name == "" || numericIdentity.MatchString(name) || opaqueHexID.MatchString(name) || looksLikeUUID(name) || isYouTubeChannelID(name) {
		return ""
	}
	return "@" + name
}

func isYouTubeCatalogURL(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || PlatformFromSrc(value) != "youtube" {
		return false
	}
	return strings.EqualFold(strings.Trim(u.Path, "/"), "playlist") || u.Query().Get("list") != ""
}

func recognizedProfileURL(platform, raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || PlatformFromSrc(value) != platform {
		return false
	}
	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return false
	}
	switch platform {
	case "youtube":
		if len(segs) >= 2 && strings.EqualFold(segs[0], "channel") && isYouTubeChannelID(segs[1]) {
			return len(segs) == 2 || len(segs) == 3 && isYouTubeProfileTab(segs[2])
		}
		_, ok := youtubeProfileHandle(segs)
		return ok
	case "instagram":
		return len(segs) == 1 && u.RawQuery == "" && !isInstagramContentPath(segs[0]) && strings.EqualFold(u.Hostname(), "instagram.com")
	case "odysee":
		return strings.HasPrefix(segs[0], "@") && strings.Contains(segs[0], ":")
	case "facebook":
		return len(segs) == 1 && u.RawQuery == "" && !isFacebookContentPath(segs[0]) && !strings.EqualFold(segs[0], "profile.php")
	case "twitter":
		return !isReservedSocialPath(segs[0]) && len(segs) == 1 && u.RawQuery == ""
	case "rumble":
		return len(segs) >= 2 && (strings.EqualFold(segs[0], "c") || strings.EqualFold(segs[0], "user")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2]))
	case "kick", "twitch":
		return len(segs) == 1 && u.RawQuery == "" && !isMediaPath(segs[0])
	case "bitchute":
		return len(segs) >= 2 && (strings.EqualFold(segs[0], "channel") || strings.EqualFold(segs[0], "profile")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2]))
	case "vimeo":
		return len(segs) >= 2 && (strings.EqualFold(segs[0], "user") || strings.EqualFold(segs[0], "channels")) && (len(segs) == 2 || len(segs) == 3 && isSupportedProfileTab(segs[2]))
	case "reddit":
		return len(segs) == 2 && (strings.EqualFold(segs[0], "user") || strings.EqualFold(segs[0], "u"))
	default:
		return false
	}
}

func isSupportedProfileTab(value string) bool {
	switch strings.ToLower(value) {
	case "videos", "streams", "shorts", "exclusive", "livestreams", "playlists", "community", "about", "featured", "live", "podcasts", "releases", "membership", "clips", "posts":
		return true
	default:
		return false
	}
}

func youtubeProfileHandle(segs []string) (string, bool) {
	if len(segs) == 0 {
		return "", false
	}
	name := ""
	switch {
	case strings.HasPrefix(segs[0], "@") && (len(segs) == 1 || len(segs) == 2 && isYouTubeProfileTab(segs[1])):
		name = strings.TrimPrefix(segs[0], "@")
	case len(segs) >= 2 && (strings.EqualFold(segs[0], "c") || strings.EqualFold(segs[0], "user")) && (len(segs) == 2 || len(segs) == 3 && isYouTubeProfileTab(segs[2])):
		name = segs[1]
	default:
		return "", false
	}
	if name == "" || numericIdentity.MatchString(name) || opaqueHexID.MatchString(name) || looksLikeUUID(name) || isYouTubeChannelID(name) {
		return "", false
	}
	return name, true
}

func isYouTubeProfileTab(value string) bool {
	switch strings.ToLower(value) {
	case "videos", "streams", "shorts", "livestreams", "playlists", "community", "about", "featured", "live", "podcasts", "releases", "membership":
		return true
	default:
		return false
	}
}

func supportedPlatform(platform string) bool {
	switch platform {
	case "youtube", "rumble", "vimeo", "kick", "twitter", "twitch", "bitchute", "odysee", "instagram", "facebook":
		return true
	default:
		return false
	}
}

func isYouTubeChannelID(value string) bool {
	return strings.HasPrefix(value, "UC") && len(value) >= 20
}

func looksLikeUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func isMediaPath(value string) bool {
	switch strings.ToLower(value) {
	case "video", "videos", "clip", "clips", "category", "categories", "browse", "directory":
		return true
	default:
		return false
	}
}

func isReservedSocialPath(value string) bool {
	switch strings.ToLower(value) {
	case "home", "explore", "search", "i", "intent", "share", "hashtag", "settings", "compose", "status", "statuses":
		return true
	default:
		return false
	}
}

func isInstagramContentPath(value string) bool {
	switch strings.ToLower(value) {
	case "p", "reel", "reels", "tv", "stories", "explore", "accounts", "direct":
		return true
	default:
		return false
	}
}

func isFacebookContentPath(value string) bool {
	switch strings.ToLower(value) {
	case "watch", "reel", "reels", "videos", "video", "photo", "photos", "story.php", "share", "sharer.php", "groups", "events", "marketplace":
		return true
	default:
		return false
	}
}

// FromURL builds an Identity from a user-supplied channel or playlist URL
// when yt-dlp metadata is not yet available. It recognizes YouTube
// /channel/UC…, /@handle, /c/, and /user/ paths, Rumble /c/, Kick channel
// URLs, and falls back to host+path for everything else.
func FromURL(raw string) Identity {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Identity{Platform: "other", Key: "unknown"}
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}

	id := Identity{
		Platform:     PlatformFromSrc(raw),
		CanonicalURL: canonicalizeURL(raw),
	}

	u, err := url.Parse(raw)
	if err != nil {
		id.Key = firstNonEmpty(id.CanonicalURL, "unknown")
		return id
	}

	id.CanonicalURL = stripCanonicalTab(id.CanonicalURL)
	id.CanonicalURL = attachPlaylistList(id.CanonicalURL, u)

	segs := dropTrailingChannelTab(pathSegments(u.Path))
	switch id.Platform {
	case "youtube":
		fillYouTubeIdentity(&id, segs, u)
	case "rumble":
		fillRumbleIdentity(&id, segs)
	case "kick":
		fillKickIdentity(&id, segs)
	case "twitter":
		fillTwitterIdentity(&id, segs)
	}

	if id.Key == "" {
		id.Key = genericHostPathKey(u, id.Platform != "other")
	}
	if id.Key == "" {
		id.Key = firstNonEmpty(id.CanonicalURL, "unknown")
	}
	if id.CanonicalURL == "" {
		id.CanonicalURL = canonicalizeURL(raw)
	}
	return id
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// canonicalizeURL drops tracking query params so @handle and /channel/UC
// variants still differ (those need yt-dlp to collapse) but https/www/trailing
// slash noise does not.
func canonicalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	u.Fragment = ""
	u.RawQuery = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

func fillYouTubeIdentity(id *Identity, segs []string, u *url.URL) {
	if len(segs) >= 2 && strings.EqualFold(segs[0], "channel") {
		id.ChannelID = segs[1]
		id.Key = segs[1]
		return
	}
	if len(segs) >= 1 && strings.HasPrefix(segs[0], "@") {
		id.Key = segs[0]
		id.Uploader = strings.TrimPrefix(segs[0], "@")
		return
	}
	if len(segs) >= 2 && strings.EqualFold(segs[0], "c") {
		id.Key = "c/" + segs[1]
		return
	}
	if len(segs) >= 2 && strings.EqualFold(segs[0], "user") {
		id.Key = "user/" + segs[1]
		return
	}
	if list := strings.TrimSpace(u.Query().Get("list")); list != "" {
		id.Key = list
	}
}

func fillRumbleIdentity(id *Identity, segs []string) {
	if len(segs) >= 2 && strings.EqualFold(segs[0], "c") {
		id.Key = segs[1]
	}
}

func fillTwitterIdentity(id *Identity, segs []string) {
	if len(segs) == 0 {
		return
	}
	h := strings.TrimPrefix(segs[0], "@")
	if h == "" {
		return
	}
	switch strings.ToLower(h) {
	case "home", "explore", "search", "i", "intent", "share", "hashtag", "settings", "compose":
		return
	}
	id.Key = h
	id.CanonicalURL = "https://x.com/" + h
}

func fillKickIdentity(id *Identity, segs []string) {
	if len(segs) == 0 {
		return
	}
	switch strings.ToLower(segs[0]) {
	case "video", "videos", "categories", "clips", "browse":
		return
	}
	id.Key = segs[0]
}

func genericHostPathKey(u *url.URL, dropTab bool) string {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	segs := pathSegments(u.Path)
	if dropTab {
		segs = dropTrailingChannelTab(segs)
	}
	if host == "" {
		return strings.Join(segs, "/")
	}
	if len(segs) == 0 {
		return host
	}
	return host + "/" + strings.Join(segs, "/")
}

func pathSegments(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}
	parts := strings.Split(path, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func dropTrailingChannelTab(segs []string) []string {
	if len(segs) < 2 {
		return segs
	}
	switch strings.ToLower(segs[len(segs)-1]) {
	case "videos", "streams", "shorts", "livestreams", "exclusive", "playlists", "community", "about", "featured", "live", "podcasts", "releases", "membership":
		return segs[:len(segs)-1]
	}
	return segs
}

func stripCanonicalTab(canon string) string {
	u, err := url.Parse(canon)
	if err != nil {
		return canon
	}
	segs := dropTrailingChannelTab(pathSegments(u.Path))
	if len(segs) == 0 {
		u.Path = ""
	} else {
		u.Path = "/" + strings.Join(segs, "/")
	}
	return u.String()
}

func attachPlaylistList(canon string, raw *url.URL) string {
	if raw == nil {
		return canon
	}
	list := strings.TrimSpace(raw.Query().Get("list"))
	if list == "" {
		return canon
	}
	u, err := url.Parse(canon)
	if err != nil {
		return canon
	}
	q := url.Values{}
	q.Set("list", list)
	u.RawQuery = q.Encode()
	return u.String()
}
