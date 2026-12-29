package channelid

import "testing"

func TestRumbleCatalogTabsRemainGroupable(t *testing.T) {
	for _, tab := range []string{"shorts", "exclusive"} {
		t.Run(tab, func(t *testing.T) {
			profile := "https://rumble.com/c/Example/" + tab
			presented := Present("rumble", "", "", profile)
			if !presented.Groupable || presented.Handle != "@Example" {
				t.Fatalf("profile presentation = %+v", presented)
			}
			identity := FromMetadata("https://rumble.com/v123-video.html", "", nil, nil, profile, "")
			if !identity.Groupable {
				t.Fatalf("metadata identity = %+v", identity)
			}
		})
	}
}

func TestPlatformFromSrc(t *testing.T) {
	if PlatformFromSrc("https://www.youtube.com/watch?v=x") != "youtube" {
		t.Fatal("youtube")
	}
	if PlatformFromSrc("https://rumble.com/v123") != "rumble" {
		t.Fatal("rumble")
	}
	if PlatformFromSrc("https://x.com/SomeHandle/status/1") != "twitter" {
		t.Fatal("x.com")
	}
	if PlatformFromSrc("https://twitter.com/SomeHandle") != "twitter" {
		t.Fatal("twitter.com")
	}
	if PlatformFromSrc("https://evil.example/youtube.com/@foo") != "other" || PlatformFromSrc("https://youtube.com.evil.example/@foo") != "other" {
		t.Fatal("untrusted hostname was classified as a platform")
	}
}

func TestFromMetadataPrefersChannelID(t *testing.T) {
	ch := "UCabc"
	id := FromMetadata("https://youtube.com/watch?v=1", "Joe", &ch, nil, "https://youtube.com/channel/UCabc", "")
	if id.Platform != "youtube" || id.Key != "UCabc" {
		t.Fatalf("%+v", id)
	}
}

func TestPresentUsesOnlyHumanNamesAndAccountEvidence(t *testing.T) {
	cases := []struct {
		name, platform, display, identity, url string
		wantName, wantHandle, wantPlatform     string
		groupable                              bool
	}{
		{"human YouTube channel", "youtube", "Lemon Hedz!", "UCabcdefghijklmnopqrstuv", "https://youtube.com/channel/UCabcdefghijklmnopqrstuv", "Lemon Hedz!", "", "youtube", true},
		{"native ID is not a name", "youtube", "", "UCabcdefghijklmnopqrstuv", "https://youtube.com/channel/UCabcdefghijklmnopqrstuv", "", "", "youtube", true},
		{"instagram post with recovered name", "other", "zurkie_", "10001234", "https://instagram.com/p/AbCd/", "zurkie_", "", "instagram", true},
		{"odysee recovered handle", "other", "Melonie Mac Go Boom", "@meloniemacgoboom", "https://odysee.com/@meloniemacgoboom:abc", "Melonie Mac Go Boom", "@meloniemacgoboom", "odysee", true},
		{"upload URL", "other", "", "upload://local/file", "upload://local/file", "", "", "other", false},
		{"CDN media URL", "other", "", "cdn.example/video.mp4", "https://cdn.example/video.mp4", "", "", "other", false},
		{"article page", "other", "", "bbc.co.uk/news/story", "https://bbc.co.uk/news/story", "", "", "other", false},
		{"numeric uploader is not a name", "youtube", "1234567", "1234567", "https://youtube.com/watch?v=1", "", "", "youtube", false},
		{"opaque ID is not a handle", "youtube", "", "opaque-native-id", "https://youtube.com/watch?v=1", "", "", "youtube", false},
		{"unsupported @ identity is not a profile", "other", "", "@gatohedonista", "https://reddit.com/r/gatohedonista", "", "", "reddit", false},
		{"@ native YouTube ID is not a handle", "youtube", "", "@UCabcdefghijklmnopqrstuv", "https://youtube.com/watch?v=1", "", "", "youtube", false},
		{"@ UUID is not a handle", "youtube", "", "@123e4567-e89b-12d3-a456-426614174000", "https://youtube.com/watch?v=1", "", "", "youtube", false},
		{"supported profile host must match platform", "twitter", "", "https://youtube.com/@foo", "https://youtube.com/@foo", "", "", "twitter", false},
		{"named unsupported source remains useful", "other", "Ben Avery", "benavery.live", "https://benavery.live", "Ben Avery", "", "other", true},
		{"dotted display name preserved", "youtube", "Fixture.Creator", "@fixture.creator", "https://youtube.com/@fixture.creator", "Fixture.Creator", "@fixture.creator", "youtube", true},
		{"dotted display name with bare uploader ID preserved", "kick", "Fixture.Creator", "fixture.creator", "https://kick.com/fixture.creator", "Fixture.Creator", "@fixture.creator", "kick", true},
		{"dotted brand name preserved", "youtube", "Mr.Beast", "@MrBeast", "https://youtube.com/@MrBeast", "Mr.Beast", "@MrBeast", "youtube", true},
		{"bare source host rejected contextually", "other", "bbc.co.uk", "bbc.co.uk/news/story", "https://bbc.co.uk/news/story", "", "", "other", false},
		{"slashes can be human punctuation", "other", "Fighter / Kid", "", "", "Fighter / Kid", "", "other", true},
		{"named Reddit owner remains useful", "other", "The Fighter / Kid", "r/thefighterandthekid", "https://reddit.com/r/thefighterandthekid", "The Fighter / Kid", "", "reddit", true},
		{"unnamed subreddit is not an owner", "other", "", "r/thefighterandthekid", "https://reddit.com/r/thefighterandthekid", "", "", "reddit", false},
		{"playlist is not a YouTube profile", "youtube", "", "PL01234567890123456789", "https://youtube.com/playlist?list=PL01234567890123456789", "", "", "youtube", false},
		{"X status is not a profile", "twitter", "", "foo", "https://x.com/foo/status/123", "", "", "twitter", false},
		{"Twitch clip is not a profile", "twitch", "", "foo", "https://twitch.tv/foo/clip/AbCd", "", "", "twitch", false},
		{"YouTube handle cannot be a native id", "youtube", "", "", "https://youtube.com/@UCabcdefghijklmnopqrstuv/videos", "", "", "youtube", false},
		{"YouTube channel tabs remain valid", "youtube", "", "UCabcdefghijklmnopqrstuv", "https://youtube.com/channel/UCabcdefghijklmnopqrstuv/videos", "", "", "youtube", true},
		{"YouTube arbitrary nested route is not a profile", "youtube", "", "", "https://youtube.com/c/Creator/not-a-tab", "", "", "youtube", false},
		{"YouTube nested tab is not a profile", "youtube", "", "", "https://youtube.com/@Creator/evil/videos", "", "", "youtube", false},
		{"Rumble media route is not a profile", "rumble", "", "", "https://rumble.com/c/Creator/video/123", "", "", "rumble", false},
		{"Bitchute media route is not a profile", "bitchute", "", "", "https://bitchute.com/channel/Creator/video/abc", "", "", "bitchute", false},
		{"Vimeo media route is not a profile", "vimeo", "", "", "https://vimeo.com/user/Creator/videos/123", "", "", "vimeo", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Present(tc.platform, tc.display, tc.identity, tc.url)
			if got.Name != tc.wantName || got.Handle != tc.wantHandle || got.Platform != tc.wantPlatform || got.Groupable != tc.groupable {
				t.Fatalf("Present() = %+v", got)
			}
		})
	}
}

func TestFromMetadataRecoversHumanChannelAndRejectsSourceOnly(t *testing.T) {
	infoName := "zurkie_"
	got := FromMetadata("https://instagram.com/p/AbCd/", "", nil, nil, "", "")
	if got.Platform != "instagram" || got.Groupable {
		t.Fatalf("Instagram identity = %+v", got)
	}
	got = FromMetadata("upload://local/video.mp4", "", nil, nil, "", "")
	if got.Groupable {
		t.Fatalf("source-only identity became groupable: %+v", got)
	}
	got = FromMetadata("https://instagram.com/p/AbCd/", infoName, nil, nil, "", "")
	if !got.Groupable || got.Uploader != infoName {
		t.Fatalf("recovered metadata identity = %+v", got)
	}
}

func TestFromURL(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		platform     string
		key          string
		channelID    string
		canonicalURL string
	}{
		{
			name:         "youtube channel id",
			raw:          "https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv",
			platform:     "youtube",
			key:          "UCabcdefghijklmnopqrstuv",
			channelID:    "UCabcdefghijklmnopqrstuv",
			canonicalURL: "https://youtube.com/channel/UCabcdefghijklmnopqrstuv",
		},
		{
			name:         "youtube channel id videos tab",
			raw:          "https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv/videos",
			platform:     "youtube",
			key:          "UCabcdefghijklmnopqrstuv",
			channelID:    "UCabcdefghijklmnopqrstuv",
			canonicalURL: "https://youtube.com/channel/UCabcdefghijklmnopqrstuv",
		},
		{
			name:         "youtube handle",
			raw:          "https://www.youtube.com/@SomeHandle",
			platform:     "youtube",
			key:          "@SomeHandle",
			canonicalURL: "https://youtube.com/@SomeHandle",
		},
		{
			name:         "youtube handle videos tab",
			raw:          "https://www.youtube.com/@SomeHandle/videos",
			platform:     "youtube",
			key:          "@SomeHandle",
			canonicalURL: "https://youtube.com/@SomeHandle",
		},
		{
			name:         "youtube handle schemeless",
			raw:          "youtube.com/@SomeHandle",
			platform:     "youtube",
			key:          "@SomeHandle",
			canonicalURL: "https://youtube.com/@SomeHandle",
		},
		{
			name:         "youtube custom c/",
			raw:          "https://www.youtube.com/c/SomeName",
			platform:     "youtube",
			key:          "c/SomeName",
			canonicalURL: "https://youtube.com/c/SomeName",
		},
		{
			name:         "youtube user/",
			raw:          "https://www.youtube.com/user/SomeUser",
			platform:     "youtube",
			key:          "user/SomeUser",
			canonicalURL: "https://youtube.com/user/SomeUser",
		},
		{
			name:         "youtube playlist",
			raw:          "https://www.youtube.com/playlist?list=PLabc123",
			platform:     "youtube",
			key:          "PLabc123",
			canonicalURL: "https://youtube.com/playlist?list=PLabc123",
		},
		{
			name:         "rumble c/",
			raw:          "https://rumble.com/c/ChannelName",
			platform:     "rumble",
			key:          "ChannelName",
			canonicalURL: "https://rumble.com/c/ChannelName",
		},
		{
			name:         "rumble numeric c/",
			raw:          "https://www.rumble.com/c/c-123456",
			platform:     "rumble",
			key:          "c-123456",
			canonicalURL: "https://rumble.com/c/c-123456",
		},
		{
			name:         "rumble livestreams tab",
			raw:          "https://rumble.com/c/TheQuartering/livestreams",
			platform:     "rumble",
			key:          "TheQuartering",
			canonicalURL: "https://rumble.com/c/TheQuartering",
		},
		{
			name:         "rumble exclusive tab",
			raw:          "https://www.rumble.com/c/TheQuartering/exclusive",
			platform:     "rumble",
			key:          "TheQuartering",
			canonicalURL: "https://rumble.com/c/TheQuartering",
		},
		{
			name:         "kick channel",
			raw:          "https://kick.com/coolstreamer",
			platform:     "kick",
			key:          "coolstreamer",
			canonicalURL: "https://kick.com/coolstreamer",
		},
		{
			name:         "kick channel videos tab",
			raw:          "https://www.kick.com/coolstreamer/videos",
			platform:     "kick",
			key:          "coolstreamer",
			canonicalURL: "https://kick.com/coolstreamer",
		},
		{
			name:         "x.com profile",
			raw:          "https://x.com/LuisJGomez",
			platform:     "twitter",
			key:          "LuisJGomez",
			canonicalURL: "https://x.com/LuisJGomez",
		},
		{
			name:         "twitter.com profile",
			raw:          "https://twitter.com/LuisJGomez",
			platform:     "twitter",
			key:          "LuisJGomez",
			canonicalURL: "https://x.com/LuisJGomez",
		},
		{
			name:         "generic host+path",
			raw:          "https://www.example.com/foo/bar/",
			platform:     "other",
			key:          "example.com/foo/bar",
			canonicalURL: "https://example.com/foo/bar",
		},
		{
			name:     "empty",
			raw:      "",
			platform: "other",
			key:      "unknown",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := FromURL(tc.raw)
			if id.Platform != tc.platform || id.Key != tc.key || id.ChannelID != tc.channelID {
				t.Fatalf("identity: %+v", id)
			}
			if tc.canonicalURL != "" && id.CanonicalURL != tc.canonicalURL {
				t.Fatalf("canonical url: got %q want %q", id.CanonicalURL, tc.canonicalURL)
			}
		})
	}
}
