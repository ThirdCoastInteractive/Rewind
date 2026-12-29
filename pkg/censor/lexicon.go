package censor

// Whole-token lexicon. Matching never searches inside a longer word, so
// "class", "cocktail", and "scunthorpe" stay clean. Short compounds that
// would otherwise hide ("jackass", "bullshit") are listed on their own.
// A trailing suffix is stripped only when the stem is itself listed.

// These are Rewind's English speech defaults. YouTube gives examples, not
// an exhaustive word list. Review titles, thumbnails and context separately.
// https://support.google.com/youtube/answer/6162278#Inappropriate_language
var strongList = []string{
	"fuck", "motherfucker", "motherfuck", "clusterfuck", "fuckwit", "fuckface",
	"fuckboy", "fuckboi", "fuckhead", "fuckup", "fuckoff", "fuckery",
	"fk", "fck", "fuq", "fuk", "phuck", "phuk",
	"cunt", "cocksucker", "pussy", "jizz", "cum", "blowjob", "handjob",
}

// Moderate includes common insults, ambiguous terms and abbreviations.
// Keep them available for stricter edits without muting names like Dick.
var moderateList = []string{
	"shit", "bitch", "asshole", "douchebag", "dick", "cock", "bastard",
	"jackass", "bullshit", "goddamn", "goddamnit", "goddammit",
	"shitty", "shithead", "shithole", "dickhead", "cockhead",
	"dumbass", "smartass", "badass", "ass", "arse", "arsehole",
	"whore", "slut", "twat", "wank", "wanker", "bollocks", "prick",
	"tit", "tits", "titty", "boner", "hoe", "piss", "bugger",
	"dickwad", "shitface", "asswipe", "assclown", "ballsack", "nutsack",
	"dipshit", "shitbag", "thot", "skank", "slag",
	"ahole", "wtf", "stfu", "mfer", "mfers",
}

// mildList stays off unless the export asks for it.
var mildList = []string{
	"hell", "damn", "crap", "crappy", "bloody", "suck",
	"dammit", "damnit",
}

// Only derive plurals for slurs. General verb stemming also matches ordinary
// words such as "spiced" and "spicing".
var slurList = []string{
	"nigger", "nigga", "faggot", "fag", "dyke", "kike", "spic", "chink", "gook",
	"wetback", "towelhead", "tranny", "retard", "retarded", "beaner", "coon", "honky", "honkey",
	"paki", "raghead", "jap", "redskin", "gyp", "gypsy", "squaw",
}
