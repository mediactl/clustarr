/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package forms

import (
	"slices"
	"strings"

	"github.com/mediactl/clustarr/ui/actions"
)

// The overlays: one per Settings kind, in the page's order. Paths are the
// CRD's spec paths; TestEveryConfigKindHasAnOverlayWhosePathsExist holds
// each to the schema, so a typo fails a test rather than dropping a field.

func configKind(slug string) actions.ConfigKind {
	k, ok := actions.ConfigKindBySlug(slug)
	if !ok {
		panic("forms: no config kind " + slug)
	}
	return k
}

// MetaProtocol is the hidden input an Indexer form's definition section
// carries: the chosen definition's protocol, "" with none chosen.
const MetaProtocol = "__meta.protocol"

// when holds while the field at path has one of values.
func when(path string, values ...string) *When { return &When{Path: path, Values: values} }

// unless holds while the field at path has none of values.
func unless(path string, values ...string) *When {
	return &When{Path: path, Values: values, Not: true}
}

// indexerNot holds while the indexer is not known to be of protocol:
// neither its generic upstream nor its chosen definition says so. A generic
// section hidden behind a definition reads as unset.
func indexerNot(protocol string) *When {
	return and(unless("generic.protocol", protocol), unless(MetaProtocol, protocol))
}

// videoKinds are the root folder kinds a video quality profile serves.
var videoKinds = []string{"movie", "series"}

// profileForRoot offers a quality profile of media kind class to a root
// folder of the kinds it serves.
func profileForRoot(class string) *When {
	switch class {
	case "":
		return nil
	case "video":
		return when("kind", videoKinds...)
	}
	return when("kind", class)
}

// rootForRoot offers a root folder of kind class to a root folder of the
// same kind: an anime root is a folder of the form's own kind.
func rootForRoot(class string) *When {
	if class == "" {
		return nil
	}
	return when("kind", class)
}

// profileForList offers a quality profile of media kind class to an import
// list that adds a kind it serves.
func profileForList(class string) *When {
	switch class {
	case "":
		return nil
	case "video":
		return when("kinds", "movie", "series")
	case "music":
		return when("kinds", "album")
	}
	return when("kinds", class)
}

// rootForList offers a root folder of kind class to an import list that
// adds what it holds.
func rootForList(class string) *When {
	switch class {
	case "":
		return nil
	case "music":
		return when("kinds", "album")
	}
	return when("kinds", class)
}

// ofClass offers a reference field only the live objects of classes (a
// list library's root folders of its own kind, profiles of its kind or
// video).
func ofClass(classes ...string) func(string) *When {
	return func(class string) *When {
		if class == "" || slices.Contains(classes, class) {
			return nil
		}
		return never
	}
}

var (
	// never is a condition no import list form holds once its provider,
	// which it requires, is chosen: the provider is none of them.
	never       = &When{Path: "__choice.provider", Values: importListProviders, Not: true}
	whenTorrent = &When{Path: "protocol", Values: []string{"torrent"}}
	whenUsenet  = &When{Path: "protocol", Values: []string{"usenet"}}
	whenDirect  = &When{Path: "protocol", Values: []string{"direct"}}
	// An Indexer's source (its Choice): Library Genesis, or a tracker or
	// Newznab/Torznab server, which is every field the form had before.
	whenLibgen = &When{Path: "__choice.source", Values: []string{indexerSourceLibgen}}
	notLibgen  = &When{Path: "__choice.source", Values: []string{indexerSourceLibgen}, Not: true}
	// importListProviders are ImportListSpec's provider sub-objects, exactly
	// one of which the CRD requires; the form's Choice offers them in this
	// order, and only these credentials are read: import's provider.go
	// takes clientID and clientSecret for Trakt (the device flow writes the
	// tokens itself), token and an optional clientID for Plex, apiKey for
	// MDBList; TMDB, StevenLu, IMDb CSV, custom, *arr, Letterboxd lists need none, and an LLM list takes an optional apiKey.
	importListProviders = []string{"trakt", "plex", "tmdb", "mdblist", "stevenLu", "imdbCSV", "custom", "arr", "letterboxd", "llm", "recommended"}
)

var kinds = []Kind{
	{
		ConfigKind: configKind("rootfolders"),
		Title:      "Root folders", Singular: "root folder",
		Help: "A directory under /data/media that holds one kind of media.",
		Groups: []Group{
			{Title: "Folder", Footer: "It must already exist and be writable. The path and kind cannot change once created.", Paths: []string{"path", "kind", "scanSchedule", "minFreeBytes"}},
			{Title: "Defaults for new items", Paths: []string{
				"defaults.qualityProfileRef", "defaults.transcodeProfileRef", "defaults.subtitleProfileRef", "defaults.delayProfileRef",
				"defaults.monitored", "defaults.monitorNewItems", "defaults.searchOnAdd", "defaults.minimumAvailability",
				"defaults.seriesType", "defaults.seasonFolder", "defaults.region", "defaults.tags",
			}},
			{Title: "Anime", Help: "What an item is moved to once its metadata shows it is anime; no profile, no detection.", When: when("kind", videoKinds...), Paths: []string{
				"defaults.anime.qualityProfileRef", "defaults.anime.rootFolderRef", "defaults.anime.seriesType",
			}, Advanced: true},
			{Title: "Naming", Paths: []string{
				"naming.dialect", "naming.colonReplacement", "naming.multiEpisodeStyle", "naming.overrides", "naming.renameFiles",
				"naming.renameTranscoded", "naming.organizeFolders", "naming.writeNFO",
			}, Advanced: true},
			{Title: "Recycle bin", Paths: []string{"recycleBin.path", "recycleBin.cleanupDays"}, Advanced: true},
			{Title: "Permissions", Paths: []string{"permissions.fileMode", "permissions.dirMode", "permissions.group"}, Advanced: true},
		},
		Labels: map[string]string{
			"scanSchedule": "Scan schedule (cron)", "minFreeBytes": "Minimum free bytes", "naming.overrides": "Naming token overrides",
			"naming.renameFiles":               "Rename files to their canonical names",
			"naming.renameTranscoded":          "Rename transcoded files",
			"naming.organizeFolders":           "Move renamed files into their canonical folders",
			"naming.writeNFO":                  "Write NFO files for Plex",
			"defaults.region":                  "Audible region",
			"defaults.anime.qualityProfileRef": "Anime quality profile", "defaults.anime.seriesType": "Anime series type",
			"defaults.anime.rootFolderRef": "Anime root folder",
		},
		Refs: map[string]Ref{
			"defaults.qualityProfileRef": RefQualityProfiles, "defaults.transcodeProfileRef": RefTranscodeProfiles,
			"defaults.subtitleProfileRef": RefSubtitleProfiles, "defaults.delayProfileRef": RefDelayProfiles,
			"defaults.anime.qualityProfileRef": RefQualityProfiles, "defaults.anime.rootFolderRef": RefRootFolders,
		},
		// What a root folder's kind makes meaningless is not drawn for it.
		Only: map[string]*When{
			"defaults.minimumAvailability": when("kind", "movie"),
			"defaults.seriesType":          when("kind", "series"),
			"defaults.seasonFolder":        when("kind", "series"),
			"defaults.anime.seriesType":    when("kind", "series"),
			"defaults.monitorNewItems":     when("kind", "series", "music", "book", "comic"),
			"defaults.transcodeProfileRef": when("kind", videoKinds...),
			"defaults.subtitleProfileRef":  when("kind", videoKinds...),
			"defaults.region":              when("kind", "audiobook"),
			"naming.multiEpisodeStyle":     when("kind", "series"),
			"naming.renameTranscoded":      when("kind", videoKinds...),
			"naming.organizeFolders":       when("kind", "music", "book", "audiobook", "comic"),
			"naming.writeNFO":              when("kind", "music", "audiobook"),
		},
		RefOptions: map[string]func(string) *When{
			"defaults.qualityProfileRef":       profileForRoot,
			"defaults.anime.qualityProfileRef": profileForRoot,
			"defaults.anime.rootFolderRef":     rootForRoot,
		},
		ReadOnlyOnEdit: []string{"path", "kind"},
		// The anime series type alone is no anime defaults (the CRD wants
		// its profile): without a profile there is no detection.
		Ensure: func(spec map[string]any) {
			d, _ := spec["defaults"].(map[string]any)
			a, _ := d["anime"].(map[string]any)
			if a == nil {
				return
			}
			if p, _ := a["qualityProfileRef"].(string); p == "" {
				delete(d, "anime")
			}
		},
	},
	{
		ConfigKind: configKind("qualityprofiles"),
		Title:      "Quality profiles", Singular: "quality profile",
		Help: "Tiers of qualities, best first, and the cutoff tier that stops upgrades.",
		Groups: []Group{
			{Title: "Profile", Footer: "Custom format scoring comes from TRaSH and is not editable here.", Paths: []string{"mediaKind", "cutoff", "upgradeAllowed", "language", "preferredProtocol", "preferSmallest", "properPolicy", "sizeTable", "scoreSet"}},
			{Title: "Tiers", Help: "Best first. Each tier lists the quality names it accepts, one per line. A last-resort tier, below the cutoff, is taken only when a search finds no release of a better tier; a file of it is replaced by one, even after a transcode.", Paths: []string{"tiers"}},
			{Title: "Custom formats", Paths: []string{"minFormatScore", "cutoffFormatScore", "minUpgradeFormatScore", "enabledFormatGroups"}, Advanced: true},
			{Title: "Size and bitrate limits", Paths: []string{"sizeLimits", "bitrateLimits"}, Advanced: true},
			{Title: "Audio", When: when("mediaKind", "video"), Help: "Audio languages a file must carry (BCP-47 tags, or original for the item's own language), one per line; when set it replaces Language. The default, if set, must be one of them. Graft completes a file missing one with another release's audio.", Paths: []string{"audio.languages", "audio.graft", "audio.default", "audio.completeFirst"}, Advanced: true},
		},
		// The TRaSH tables, score sets and format families are video's.
		Only: map[string]*When{
			"sizeTable":           when("mediaKind", "video"),
			"scoreSet":            when("mediaKind", "video"),
			"enabledFormatGroups": when("mediaKind", "video"),
			"bitrateLimits":       when("mediaKind", "video"),
		},
		Checks:         []string{"enabledFormatGroups"},
		Hidden:         []string{"builtIn", "formatScores"},
		Labels:         map[string]string{"cutoff": "Cutoff tier", "scoreSet": "Score set", "sizeTable": "Size table", "audio.languages": "Audio languages", "audio.graft": "Graft missing audio", "audio.default": "Default audio language", "audio.completeFirst": "Rank complete audio first", "bitrateLimits": "Bitrate limits (bytes/s)"},
		ReadOnlyOnEdit: []string{"mediaKind"},
		// The graft checkbox always posts, so an untouched Audio group decodes
		// to {graft: false} with no languages, which the CRD refuses: drop it.
		Ensure: func(spec map[string]any) {
			a, ok := spec["audio"].(map[string]any)
			if !ok {
				return
			}
			if l, _ := a["languages"].([]any); len(l) == 0 {
				if ls, _ := a["languages"].([]string); len(ls) == 0 {
					delete(spec, "audio")
				}
			}
		},
	},
	{
		ConfigKind: configKind("metadataproviders"),
		Title:      "Metadata providers", Singular: "metadata provider",
		Help: "A source of titles, artwork and ratings.",
		Groups: []Group{
			{Title: "Provider", Footer: "The type cannot change once created. A new or changed provider is used once the metadata agent restarts.", Paths: []string{"type", "enabled", "priority", "baseURL", "language", "region", "contactUserAgent"}},
			{Title: "Credentials", When: when("type", "tmdb", "tvdb", "comicvine", "fanart", "mdblist", "omdb", "theintrodb", "hardcover", "metron", "plex"), Paths: []string{"secretRef"}},
			{Title: "MediUX", Help: "How an item's image sets are chosen.", When: when("type", "mediux"), Paths: []string{"mediux.preferredCreators", "mediux.languages", "mediux.quality", "mediux.refresh"}},
			{Title: "Rate limit", Paths: []string{"rateLimit.requestsPerSecond", "rateLimit.burst", "rateLimit.perDay"}, Advanced: true},
			{Title: "Cache", Paths: []string{"cacheTTL"}, Advanced: true},
		},
		Labels: map[string]string{
			"contactUserAgent": "Contact user agent", "rateLimit.perDay": "Requests per day",
			"mediux.preferredCreators": "Preferred creators", "mediux.languages": "Image languages",
			"mediux.quality": "Image quality", "mediux.refresh": "Reconsider every",
		},
		Secrets: []Secret{{Path: "secretRef", Keys: []Key{
			{Key: "apiKey", Label: "API key", When: when("type", "tmdb", "tvdb", "comicvine", "fanart", "mdblist", "omdb", "theintrodb")},
			{Key: "apiKeySecondary", Label: "Second API key", Help: "Spent once the first key's daily quota is out.", When: when("type", "mdblist")},
			{Key: "pin", Label: "PIN", Help: "TVDB subscriber PIN, if any.", When: when("type", "tvdb")},
			{Key: "bearer", Label: "Bearer token", When: when("type", "hardcover", "metron")},
			{Key: "token", Label: "Token", Help: "A Plex account token.", When: when("type", "plex")},
		}}},
		// A region and a language are read only by the providers that
		// localise their answers.
		Only: map[string]*When{
			"region":   when("type", "tmdb", "tvdb", "audible", "audnexus"),
			"language": unless("type", "coverart", "fanart", "animelists", "theintrodb", "mdblist", "omdb", "plex", "listenbrainz"),
		},
		ReadOnlyOnEdit: []string{"type"},
	},
	{
		ConfigKind: configKind("importlists"),
		Title:      "Import lists", Singular: "import list",
		Help: "A list whose titles are added to the library on every refresh.",
		Choice: &Choice{
			Name: "provider", Label: "Provider", Help: "Where the list comes from.",
			Options: []Option{
				{Value: "trakt", Label: "Trakt"},
				{Value: "plex", Label: "Plex watchlist"},
				{Value: "tmdb", Label: "TMDB list or discover"},
				{Value: "mdblist", Label: "MDBList"},
				{Value: "stevenLu", Label: "StevenLu popular movies"},
				{Value: "imdbCSV", Label: "IMDb CSV (from a config map)"},
				{Value: "custom", Label: "Custom URL"},
				{Value: "letterboxd", Label: "Letterboxd list or watchlist"},
				{Value: "llm", Label: "AI (LLM) suggestions"},
				{Value: "recommended", Label: "Recommended for one person"},
				{Value: "arr", Label: "Another Clustarr or compatible instance"},
			},
			ReadOnlyOnEdit: true,
			Current:        importListProvider,
			Shape:          shapeImportListProvider,
		},
		Groups: []Group{
			{Title: "Libraries", Help: "Which libraries the list adds to, and where: each library's root folder and quality profile, over the defaults below. With TV Shows or Anime switched off, or Anime given its own root folder, a series is looked up first and sorted by its genres (TheTVDB's Anime); otherwise an anime is added as TV Shows' and moved by that root folder's anime defaults. Anime films stay in Movies.", When: when("kinds", "movie", "series"), Paths: []string{
				"libraries.movies.enabled", "libraries.movies.rootFolderRef", "libraries.movies.qualityProfileRef",
				"libraries.tv.enabled", "libraries.tv.rootFolderRef", "libraries.tv.qualityProfileRef",
				"libraries.anime.enabled", "libraries.anime.rootFolderRef", "libraries.anime.qualityProfileRef",
			}},
			{Title: "List", Paths: []string{"kinds", "enabled", "refreshInterval", "syncLevel", "automaticAdd"}},
			{Title: "Trakt", When: whenProvider("trakt"), Paths: []string{"trakt.listType", "trakt.username", "trakt.listSlug", "trakt.limit"}},
			{Title: "Plex watchlist", When: whenProvider("plex"), Help: "Whose watchlists the list follows, on the token below. Your own is the token's account. Managed members are the profiles of your Plex Home that have no sign-in: the list asks plex.tv for each one's token, as the profile picker of a Plex app does, and reads them all into one list. Name members to follow only those. A member behind a PIN needs it under Credentials. A title's page says who asked for it.", Paths: []string{"plex.accounts", "plex.members"}},
			{Title: "TMDB", When: whenProvider("tmdb"), Paths: []string{"tmdb.listID", "tmdb.discover"}},
			{Title: "MDBList", When: whenProvider("mdblist"), Paths: []string{"mdblist.url"}},
			{Title: "IMDb CSV", When: whenProvider("imdbCSV"), Paths: []string{"imdbCSV.configMapRef.name"}},
			{Title: "Custom", When: whenProvider("custom"), Paths: []string{"custom.url", "custom.format"}},
			{Title: "Other instance", When: whenProvider("arr"), Paths: []string{"arr.baseURL", "arr.kind"}},
			{Title: "Letterboxd", When: whenProvider("letterboxd"), Help: "A public list or watchlist, read from its pages: films only. The first sync reads each film's page for its TMDB id, one page every 15 seconds and slower when Letterboxd asks (250 films take an hour or more, maybe over several syncs); later syncs read only the films new to the list.", Paths: []string{"letterboxd.url"}},
			{Title: "AI (LLM)", When: whenProvider("llm"), Help: "A language model is asked for films and shows that fit the prompt and adds those the library lacks. By default it chooses among what TMDB recommends beside what the users watched; Freeform lets it name titles of its own, and Ignore history shows it only the prompt.", Paths: []string{"llm.prompt", "llm.users", "llm.freeform", "llm.ignoreHistory", "llm.limit", "llm.url", "llm.model"}},
			{Title: "Recommended", When: whenProvider("recommended"), Help: "The films and shows the server lacks that the recommender found for one person: those their taste scores at the bar or more. One list for each person.", Paths: []string{"recommended.user", "recommended.minScore"}},
			{Title: "Credentials", When: whenProvider("trakt", "plex", "mdblist", "llm"), Paths: []string{"secretRef"}},
			{Title: "Defaults", Help: "What an added item gets; a library above sets its own root folder and quality profile.", Paths: []string{
				"defaults.qualityProfileRef", "defaults.rootFolderRef", "defaults.delayProfileRef", "defaults.monitored", "defaults.monitorNewItems",
				"defaults.minimumAvailability", "defaults.seriesType", "defaults.seasonFolder", "defaults.searchOnAdd", "defaults.tags",
			}},
			{Title: "Plex collection", When: when("kinds", "movie", "series"), Help: "Keeps a Plex collection of the list's films and shows that are in the library, in each library that holds them, after every sync. A title keeps it; clear the title to remove it.", Paths: []string{
				"collection.title", "collection.summary",
				"collection.visibility.libraryRecommended", "collection.visibility.home", "collection.visibility.friendsHome",
			}},
			{Title: "Listed items", Advanced: true, Help: "What every item the list names carries, whoever added it, until the list no longer names it. A tag is the item's Plex label, so a smart collection filtering on it gathers the list.", Paths: []string{
				"listed.tags", "listed.labels", "listed.annotations",
			}},
		},
		Checks:    []string{"kinds"},
		Multiline: []string{"llm.prompt"},
		Ensure:    ensureListCollection,
		// What a provider can yield (the CRD's own rules), and what each
		// kind of item takes.
		OptionsWhen: map[string]map[string]*When{"kinds": {
			"movie":     unless("arr.kind", "sonarr", "lidarr", "readarr"),
			"series":    and(unless("__choice.provider", "stevenLu", "letterboxd"), unless("arr.kind", "radarr", "lidarr", "readarr")),
			"album":     and(whenProvider("custom", "arr"), unless("arr.kind", "radarr", "sonarr", "readarr")),
			"book":      and(whenProvider("custom", "arr"), unless("arr.kind", "radarr", "sonarr", "lidarr")),
			"audiobook": and(whenProvider("custom", "arr"), unless("arr.kind", "radarr", "sonarr", "lidarr")),
			"comic":     and(whenProvider("custom", "arr"), unless("arr.kind", "radarr", "sonarr", "lidarr", "readarr")),
		}},
		// A provider's own fields are drawn, and required, only while it
		// is the chosen one: its sub-object exists exactly then.
		Only: map[string]*When{
			"trakt.listType":               whenProvider("trakt"),
			"mdblist.url":                  whenProvider("mdblist"),
			"imdbCSV.configMapRef.name":    whenProvider("imdbCSV"),
			"custom.url":                   whenProvider("custom"),
			"letterboxd.url":               whenProvider("letterboxd"),
			"llm.prompt":                   whenProvider("llm"),
			"recommended.user":             whenProvider("recommended"),
			"plex.members":                 when("plex.accounts", "managed"),
			"arr.baseURL":                  whenProvider("arr"),
			"arr.kind":                     whenProvider("arr"),
			"trakt.username":               when("trakt.listType", "watchlist", "list", "collection"),
			"trakt.listSlug":               when("trakt.listType", "list"),
			"defaults.minimumAvailability": when("kinds", "movie"),
			"defaults.seriesType":          when("kinds", "series"),
			"defaults.seasonFolder":        when("kinds", "series"),
			"defaults.monitorNewItems":     when("kinds", "series", "album", "book", "comic"),
			"libraries.movies":             when("kinds", "movie"),
			"libraries.tv":                 when("kinds", "series"),
			"libraries.anime":              when("kinds", "series"),
		},
		RefOptions: map[string]func(string) *When{
			"defaults.qualityProfileRef":         profileForList,
			"defaults.rootFolderRef":             rootForList,
			"libraries.movies.rootFolderRef":     ofClass("movie"),
			"libraries.movies.qualityProfileRef": ofClass("movie", "video"),
			"libraries.tv.rootFolderRef":         ofClass("series"),
			"libraries.tv.qualityProfileRef":     ofClass("series", "video"),
			"libraries.anime.rootFolderRef":      ofClass("series"),
			"libraries.anime.qualityProfileRef":  ofClass("series", "video"),
		},
		Labels: map[string]string{
			"kinds": "Kinds", "imdbCSV.configMapRef.name": "Config map name",
			"plex.accounts": "Whose watchlists", "plex.members": "Managed members",
			"llm.prompt": "Prompt", "llm.users": "Plex users", "llm.freeform": "Freeform", "llm.ignoreHistory": "Ignore history",
			"llm.limit": "Titles of each kind", "llm.url": "API server URL", "llm.model": "Model",
			"collection.title": "Collection title", "collection.summary": "Collection summary",
			"collection.visibility.libraryRecommended": "Show in the library's Recommended", "collection.visibility.home": "Show on your Home", "collection.visibility.friendsHome": "Show on friends' Home",
			"tmdb.listID": "List ID", "tmdb.discover": "Discover parameters", "mdblist.url": "List URL", "custom.url": "List URL", "letterboxd.url": "List URL", "arr.baseURL": "Base URL",
			"libraries.movies.enabled": "Add movies", "libraries.movies.rootFolderRef": "Movies root folder", "libraries.movies.qualityProfileRef": "Movies quality profile",
			"libraries.tv.enabled": "Add TV shows", "libraries.tv.rootFolderRef": "TV Shows root folder", "libraries.tv.qualityProfileRef": "TV Shows quality profile",
			"libraries.anime.enabled": "Add anime", "libraries.anime.rootFolderRef": "Anime root folder", "libraries.anime.qualityProfileRef": "Anime quality profile",
		},
		Refs: map[string]Ref{
			"defaults.qualityProfileRef": RefQualityProfiles, "defaults.rootFolderRef": RefRootFolders, "defaults.delayProfileRef": RefDelayProfiles,
			"libraries.movies.rootFolderRef": RefRootFolders, "libraries.movies.qualityProfileRef": RefQualityProfiles,
			"libraries.tv.rootFolderRef": RefRootFolders, "libraries.tv.qualityProfileRef": RefQualityProfiles,
			"libraries.anime.rootFolderRef": RefRootFolders, "libraries.anime.qualityProfileRef": RefQualityProfiles,
		},
		Secrets: []Secret{{Path: "secretRef", Keys: []Key{
			{Key: "clientID", Label: "Client ID", When: whenProvider("trakt", "plex")},
			{Key: "clientSecret", Label: "Client secret", When: whenProvider("trakt")},
			{Key: "token", Label: "Plex token", When: whenProvider("plex")},
			{
				Key: "pins", Label: "Member PINs", When: and(whenProvider("plex"), when("plex.accounts", "managed")),
				Help: "Only for members whose profile has a PIN: each one's name and four digits, as in Robin: 1234, with commas between.",
			},
			{Key: "apiKey", Label: "API key", When: whenProvider("mdblist", "llm")},
			{Key: "apiKeySecondary", Label: "Second API key", Help: "Spent once the first key's daily quota is out.", When: whenProvider("mdblist")},
		}}},
	},
	{
		ConfigKind: configKind("indexers"),
		Title:      "Indexers", Singular: "indexer",
		Help: "A tracker or Newznab/Torznab server, or Library Genesis.",
		Choice: &Choice{
			Name: "source", Label: "Source", Help: "What the indexer searches. It cannot change once created.",
			Options: []Option{
				{Value: indexerSourceTracker, Label: "Tracker or Newznab/Torznab server"},
				{Value: indexerSourceLibgen, Label: "Library Genesis (books and comics)"},
			},
			ReadOnlyOnEdit: true,
			Current:        indexerSource,
			Shape:          shapeIndexerSource,
		},
		Groups: []Group{
			{Title: "Indexer", Paths: []string{"definition", "baseURL", "enabled", "priority", "downloadClientRef", "proxyRef", "tags"}},
			{Title: "Library Genesis", When: whenLibgen, Help: "The library is one catalogue served under several domains that come and go. Set the base URL above to the domain to ask first. With no mirrors listed here, the alternative domains that site's own page names are asked in turn when it does not answer. Its releases are files fetched over HTTP, so a grab needs a download client of protocol direct.", Paths: []string{"libgen.mirrors"}},
			{Title: "Generic Newznab/Torznab", Help: "For an upstream with no definition.", Paths: []string{"generic.protocol", "generic.apiPath"}, When: and(when("definition", ""), notLibgen)},
			{Title: "Credentials", Help: "The Secret the indexer's credentials are kept in: a generic upstream's API key here, a definition's own under Definition.", When: notLibgen, Paths: []string{"secretRef"}},
			{Title: "Search", Paths: []string{"enableRss", "enableAutomaticSearch", "enableInteractiveSearch", "rssInterval", "categories", "animeCategories", "animeOnly", "animeStandardFormatSearch", "minimumSeeders"}},
			{Title: "Limits", Paths: []string{"limits.queryLimit", "limits.grabLimit", "limits.unit", "requestDelay", "timeout"}, Advanced: true},
			{Title: "Seeding", When: and(indexerNot("usenet"), notLibgen), Paths: []string{"seedCriteria"}, Advanced: true},
			{Title: "Custom definition", When: and(when("definition", ""), notLibgen), Paths: []string{"definitionRef"}, Advanced: true},
		},
		// The settings are the definition's: the section it fills draws them.
		External: []string{"settings"},
		// Seeders are a torrent's, and a grab goes to a client of the
		// indexer's own protocol. Library Genesis has no definition, no
		// feed to poll and nothing that is anime's.
		Only: map[string]*When{
			"minimumSeeders": and(indexerNot("usenet"), notLibgen),
			"definition":     notLibgen,
			// A generic upstream is the one a tracker with no definition
			// names: its protocol is drawn, and required, only then.
			"generic.protocol": and(when("definition", ""), notLibgen),
			"enableRss":        notLibgen, "rssInterval": notLibgen, "categories": notLibgen,
			"animeCategories": notLibgen, "animeOnly": notLibgen, "animeStandardFormatSearch": notLibgen,
		},
		// A generic upstream is a Torznab or a Newznab server: the direct
		// protocol is Library Genesis's, whose form shows no generic section.
		OptionsWhen: map[string]map[string]*When{"generic.protocol": {"direct": whenLibgen}},
		RefOptions: map[string]func(string) *When{"downloadClientRef": func(protocol string) *When {
			switch protocol {
			case "torrent":
				return and(indexerNot("usenet"), notLibgen)
			case "usenet":
				return and(indexerNot("torrent"), notLibgen)
			case "direct":
				return whenLibgen
			}
			return nil
		}},
		Labels: map[string]string{
			"definition": "Cardigann definition", "definitionRef": "Definition name", "enableRss": "Enable RSS",
			"enableAutomaticSearch": "Enable automatic search", "enableInteractiveSearch": "Enable interactive search",
			"rssInterval": "RSS interval", "categories": "Categories", "animeCategories": "Anime categories",
			"settings": "Definition settings", "limits.unit": "Limit window",
			"libgen.mirrors": "Other mirrors",
		},
		Refs: map[string]Ref{"definition": RefIndexerDefinitions, "downloadClientRef": RefDownloadClients, "proxyRef": RefIndexerProxies},
		// A definition's credentials are its own settings, drawn with them.
		Secrets: []Secret{{Path: "secretRef", Help: "The Secret the credentials are written to, each under its setting's name (apikey for a generic upstream); created or updated from them. Blank names it after this indexer.", Keys: []Key{
			{Key: "apikey", Label: "API key", When: when("definition", "")},
		}}},
		Ensure: func(spec map[string]any) {
			if _, ok := spec["libgen"]; ok {
				return // shapeIndexerSource has made it the only source
			}
			if d, _ := spec["definition"].(string); d != "" {
				delete(spec, "generic")
				delete(spec, "definitionRef")
			}
		},
	},
	{
		ConfigKind: configKind("indexerproxies"),
		Title:      "Indexer proxies", Singular: "indexer proxy",
		Help: "An HTTP, SOCKS or FlareSolverr proxy indexer traffic goes through.",
		Groups: []Group{
			{Title: "Proxy", Footer: "Attach it by choosing it as an indexer's Proxy.", Paths: []string{"type", "host", "port", "requestTimeout", "secretRef"}},
		},
		Hidden: []string{"selector"},
		Labels: map[string]string{"requestTimeout": "Request timeout", "secretRef": "Authentication"},
		Secrets: []Secret{{Path: "secretRef", Keys: []Key{
			{Key: "username", Label: "Username", Help: "A SOCKS4 proxy takes it as its user id."},
			{Key: "password", Label: "Password", When: when("type", "http", "socks5")},
		}}},
		// FlareSolverr takes no credentials.
		Only: map[string]*When{"secretRef": when("type", "http", "socks4", "socks5")},
	},
	{
		ConfigKind: configKind("downloadclients"),
		Title:      "Download clients", Singular: "download client",
		Help: "An embedded torrent, usenet or direct (HTTP) engine the grab controller runs for you.",
		Groups: []Group{
			{Title: "Client", Footer: "The protocol cannot change once created.", Paths: []string{"protocol", "enabled", "priority", "categories"}},
			{Title: "Torrent", When: whenTorrent, Paths: []string{
				"torrent.listenPort", "torrent.publicIP", "torrent.maxActive", "torrent.maxSeeding", "torrent.downloadLimitBps", "torrent.uploadLimitBps",
				"torrent.enableDHT", "torrent.enablePEX", "torrent.removeCompleted", "torrent.stallTimeout", "torrent.maxUnverifiedBytes", "torrent.seed",
			}},
			{Title: "Storage", When: whenTorrent, Help: "Keep incomplete torrents in a working area and move each to the publish directory when complete; with no working area a torrent downloads and seeds in the publish directory.", Paths: []string{
				"torrent.publishDir", "torrent.scratch",
			}},
			{Title: "Proxy", When: whenTorrent, Paths: []string{
				"torrent.proxy.type", "torrent.proxy.host", "torrent.proxy.port", "torrent.proxy.secretRef",
				"torrent.proxy.hostnameLookup", "torrent.proxy.dnsServer", "torrent.proxy.peerConnections", "torrent.proxy.udp",
			}},
			{Title: "Usenet", When: whenUsenet, Paths: []string{
				"usenet.providers", "usenet.connectionPools", "usenet.postProcess", "usenet.propagationDelay", "usenet.preCheck", "usenet.abortHealthPercent",
				"usenet.healthAction", "usenet.downloadTimeout", "usenet.stallTimeout", "usenet.publishDir", "usenet.scratch",
				"usenet.maxActive", "usenet.maxPostProcess",
			}},
			{Title: "Direct", When: whenDirect, Help: "Files fetched over HTTP from the sources an indexer names for them: Library Genesis and its mirrors. One engine; a file no source serves a byte of within the stall timeout is given up and another release searched.", Paths: []string{
				"direct.maxActive", "direct.maxFileSize", "direct.sourceTimeout", "direct.stallTimeout", "direct.downloadTimeout", "direct.publishDir", "direct.scratch",
			}},
			{Title: "Bandwidth", When: whenUsenet, Advanced: true, Help: "Budget what the engines download by their nodes' links, in bits per second (250M, 4G). A node states its link in the annotation download.clustarr.io/link-speed. With a budget, a download is given to an engine only when it has a transfer slot for it.", Paths: []string{
				"usenet.bandwidth",
			}},
			{Title: "Engines", Advanced: true, When: unless("protocol", "direct"), Help: "How many engine pods run. Usenet engines run one a node, each with its own working area; with autoscale the count follows the downloads waiting for a slot.", Paths: []string{"replicas", "usenet.autoscale"}},
		},
		Hidden:    []string{"resources", "nodeSelector", "tolerations"},
		MapLabels: map[string][2]string{"categories": {"Kind", "Folder"}},
		Labels: map[string]string{
			"categories": "Category folders", "torrent.listenPort": "Listen port", "torrent.publicIP": "Public IP",
			"torrent.downloadLimitBps": "Download limit (bytes/s)", "torrent.uploadLimitBps": "Upload limit (bytes/s)",
			"usenet.providers": "Servers", "usenet.providers[].quotaBytes": "Quota (bytes)", "usenet.providers[].backup": "Backup server",
			"usenet.providers[].pool": "Connection pool", "usenet.providers[].quotaPeriod": "Quota starts again",
			"usenet.connectionPools": "Connection pools",
			"usenet.bandwidth.total": "Total for every engine", "usenet.bandwidth.perTransfer": "Rate planned for one download",
			"usenet.bandwidth.requestPercent": "Always given (%)", "usenet.bandwidth.limitPercent": "Never exceeded (%)",
			"usenet.bandwidth.defaultLinkSpeed": "Link of a node that states none",
			"usenet.autoscale.minReplicas":      "Fewest engines", "usenet.autoscale.maxReplicas": "Most engines",
			"usenet.abortHealthPercent": "Abort below health (%)", "usenet.scratch.sizeLimit": "Scratch size",
			"usenet.publishDir": "Publish directory", "usenet.scratch.path": "Scratch path",
			"torrent.publishDir": "Publish directory", "torrent.scratch.path": "Scratch path",
			"torrent.scratch.sizeLimit": "Scratch size", "torrent.scratch.existingClaim": "Existing claim",
			"torrent.scratch.volumeName":   "Persistent volume",
			"usenet.scratch.existingClaim": "Existing claim", "usenet.scratch.volumeName": "Persistent volume",
			"usenet.stallTimeout": "Stall timeout",
			"usenet.maxActive":    "Downloads at once", "usenet.maxPostProcess": "Repairs and unpacks at once",
			"torrent.maxSeeding": "Seeding at once",
			"direct.maxActive":   "Downloads at once", "direct.maxFileSize": "Largest file",
			"direct.sourceTimeout": "Source timeout", "direct.stallTimeout": "Stall timeout",
			"direct.publishDir": "Publish directory", "direct.scratch.path": "Scratch path",
			"direct.scratch.sizeLimit": "Scratch size", "direct.scratch.existingClaim": "Existing claim", "direct.scratch.volumeName": "Persistent volume",
			"torrent.proxy.type": "Type", "torrent.proxy.host": "Host", "torrent.proxy.port": "Port",
			"torrent.proxy.secretRef":       "Authentication",
			"torrent.proxy.hostnameLookup":  "Perform hostname lookup via proxy",
			"torrent.proxy.dnsServer":       "DNS server",
			"torrent.proxy.peerConnections": "Use proxy for peer connections",
			"torrent.proxy.udp":             "Proxy UDP traffic",
		},
		// The direct engine's own defaults, which its CRD leaves unset.
		Placeholders: map[string]string{
			"direct.maxActive": "2", "direct.maxFileSize": "8Gi", "direct.sourceTimeout": "60s", "direct.stallTimeout": "30m",
		},
		// A proxy's settings are drawn once a proxy type is chosen, and
		// its host and port are required then, as the CRD wants; with
		// none chosen they are hidden, disabled and post nothing.
		Only: map[string]*When{
			"torrent.proxy.host":            unless("torrent.proxy.type", ""),
			"torrent.proxy.port":            unless("torrent.proxy.type", ""),
			"torrent.proxy.secretRef":       unless("torrent.proxy.type", ""),
			"torrent.proxy.hostnameLookup":  unless("torrent.proxy.type", ""),
			"torrent.proxy.dnsServer":       unless("torrent.proxy.type", ""),
			"torrent.proxy.peerConnections": unless("torrent.proxy.type", ""),
			"torrent.proxy.udp":             unless("torrent.proxy.type", ""),
		},
		Secrets: []Secret{{Path: "usenet.providers[].secretRef", Keys: []Key{
			{Key: "username", Label: "Username", Required: true},
			{Key: "password", Label: "Password", Required: true},
		}}, {Path: "torrent.proxy.secretRef", Keys: []Key{
			{Key: "username", Label: "Username"},
			{Key: "password", Label: "Password"},
		}}},
		ReadOnlyOnEdit: []string{"protocol"},
		Ensure: func(spec map[string]any) {
			switch spec["protocol"] {
			case "torrent":
				delete(spec, "usenet")
				delete(spec, "direct")
				if _, ok := spec["torrent"]; !ok {
					spec["torrent"] = map[string]any{}
				}
				// The proxy's switches post true on every save, so a client
				// without a proxy decodes one with no host, which the CRD
				// refuses; no host is no proxy, and clearing it removes one.
				if t, ok := spec["torrent"].(map[string]any); ok {
					if p, ok := t["proxy"].(map[string]any); ok && p["host"] == nil {
						delete(t, "proxy")
					}
				}
			case "usenet":
				delete(spec, "torrent")
				delete(spec, "direct")
				if _, ok := spec["usenet"]; !ok {
					spec["usenet"] = map[string]any{}
				}
			case "direct":
				delete(spec, "torrent")
				delete(spec, "usenet")
				// One engine: the CRD refuses another count.
				delete(spec, "replicas")
				if _, ok := spec["direct"]; !ok {
					spec["direct"] = map[string]any{}
				}
			}
		},
	},
	{
		ConfigKind: configKind("subtitleproviders"),
		Title:      "Subtitle providers", Singular: "subtitle provider",
		Help: "A subtitle source the caption service searches.",
		Groups: []Group{
			{Title: "Provider", Footer: "The type cannot change once created.", Paths: []string{"type", "enabled", "priority", "endpoint", "languages", "requestsPerSecondMilli"}},
			{Title: "Credentials", When: when("type", "opensubtitlescom", "subdl", "subsource"), Paths: []string{"secretRef"}},
			{Title: "Options", When: unless("type", "embedded", "ocr"), Paths: []string{"options"}, Advanced: true},
		},
		// A file's own tracks have no address and are never paced.
		Only: map[string]*When{
			"endpoint":               unless("type", "embedded", "ocr"),
			"requestsPerSecondMilli": unless("type", "embedded", "ocr"),
		},
		Labels: map[string]string{"requestsPerSecondMilli": "Request rate", "languages": "Languages"},
		Secrets: []Secret{{Path: "secretRef", Keys: []Key{
			{Key: "apiKey", Label: "API key", When: &When{Path: "type", Values: []string{"opensubtitlescom", "subdl", "subsource"}}},
			{Key: "username", Label: "Username", When: &When{Path: "type", Values: []string{"opensubtitlescom"}}},
			{Key: "password", Label: "Password", When: &When{Path: "type", Values: []string{"opensubtitlescom"}}},
		}}},
		ReadOnlyOnEdit: []string{"type"},
	},
	{
		ConfigKind: configKind("subtitleprofiles"),
		Title:      "Subtitle profiles", Singular: "subtitle profile",
		Help: "Which languages to want and how hard to look.",
		Groups: []Group{
			{Title: "Profile", Footer: "Only one profile may be the default.", Paths: []string{"default", "cutoff", "hiExtension", "originalFormat", "providers", "selector.matchLabels"}},
			{Title: "Languages", Paths: []string{"languages", "languageEquals"}},
			{Title: "Matching", Paths: []string{"minScorePercent", "mustContain", "mustNotContain", "mods"}, Advanced: true},
			{Title: "Embedded tracks", Paths: []string{"embedded"}, Advanced: true},
			{Title: "Search and upgrades", Paths: []string{"search", "upgrade"}, Advanced: true},
		},
		Hidden: []string{"sync", "whisper", "selector.matchExpressions"},
		Labels: map[string]string{"default": "Cluster default", "cutoff": "Cutoff language key", "hiExtension": "Hearing-impaired infix", "providers": "Providers", "selector.matchLabels": "Applies to files labelled"},
	},
	{
		ConfigKind: configKind("transcodeprofiles"),
		Title:      "Transcode profiles", Singular: "transcode profile",
		Help: "Which files the transcode controller transcodes to its fixed HEVC standard, and where.",
		Groups: []Group{
			{Title: "Profile", Footer: "Changing the quality, audio languages or never-transcode modifiers plans files not yet transcoded under the new settings; a transcoded file is never encoded again.", Paths: []string{"default", "priority", "maxConcurrent", "hardware", "container", "quality", "selector.matchLabels"}},
			{Title: "Audio and subtitles", Paths: []string{"audio.languages", "subtitles.languages"}},
			{Title: "Policy", Paths: []string{"policy"}, Advanced: true},
			{Title: "Resources", Paths: []string{"resources.limits", "resources.requests", "scratch", "activeDeadline", "gpu.count", "gpu.runtimeClassName"}, Advanced: true},
		},
		Hidden: []string{"chunking", "ttlSecondsAfterFinished", "gpu.nodeSelector", "gpu.tolerations", "selector.matchExpressions"},
		Labels: map[string]string{"default": "Cluster default", "maxConcurrent": "Max concurrent jobs", "selector.matchLabels": "Applies to files labelled", "audio.languages": "Keep audio languages", "subtitles.languages": "Keep subtitle languages", "policy.keepCodecs": "Keep codecs"},
		Checks: []string{"policy.keepCodecs"},
		// A CPU profile schedules no GPU.
		Only: map[string]*When{"gpu": unless("hardware", "cpu")},
	},
	{
		ConfigKind: configKind("models"),
		Title:      "Models", Singular: "model",
		Help: "A language model served inside the cluster.",
		Groups: []Group{
			{Title: "Model", Footer: "In mode Auto the model wakes when something needs it. Awake and Asleep set it by hand.", Paths: []string{"source", "contextTokens", "slots", "mode", "sleepAfter", "wakeAhead", "wakeDeadline"}},
			{Title: "Engine", Footer: "Leave blank what the engine can decide.", Paths: []string{"threads", "gpuLayers", "cpuExpertLayers", "cpuTensors", "lazyLoad"}, Advanced: true},
			{Title: "Gated repository", Help: "Only an hf:// source that needs a token.", Paths: []string{"sourceSecretRef"}, Advanced: true},
			{Title: "Resources", Footer: "The memory limit covers the weights as well as the process.", Paths: []string{"resources.limits", "resources.requests"}},
			{Title: "GPU", Footer: "Leave both blank to run on the CPU.", Paths: []string{"gpu.count", "gpu.runtimeClassName"}},
			{Title: "Placement", Paths: []string{"placement.nodeSelector", "placement.tolerations", "placement.priorityClassName"}, Advanced: true},
			{Title: "Cache", Footer: "The claim an hf:// source is downloaded to. It cannot be changed once the model exists; delete the model and its claim to move the weights.", Paths: []string{"cache.storageClassName", "cache.size"}},
		},
		// One engine: nothing to choose, and an edit keeps the stored one.
		Hidden: []string{"engine"},
		Labels: map[string]string{
			"source": "Source", "contextTokens": "Context tokens", "mode": "Mode",
			"sleepAfter": "Sleep after", "wakeAhead": "Wake ahead", "wakeDeadline": "Wake deadline", "sourceSecretRef": "Token Secret",
			"resources.limits": "Limits", "resources.requests": "Requests",
			"gpu.count": "GPUs", "gpu.runtimeClassName": "GPU runtime class",
			"placement.nodeSelector": "Node selector", "placement.tolerations": "Tolerations",
			"placement.priorityClassName": "Priority class",
			"cache.storageClassName":      "Storage class", "cache.size": "Size",
		},
		Placeholders: map[string]string{"source": "hf://owner/repository:quant", "gpuLayers": "Automatic"},
		MapLabels: map[string][2]string{
			"resources.limits": {"Resource", "Quantity"}, "resources.requests": {"Resource", "Quantity"},
			"placement.nodeSelector": {"Label", "Value"},
		},
		// The CRD refuses a change of the cache (a claim cannot follow it).
		// A read-only input still posts, so a save keeps what is stored.
		ReadOnlyOnEdit: []string{"cache.storageClassName", "cache.size"},
		Secrets: []Secret{{Path: "sourceSecretRef", Keys: []Key{
			{Key: "token", Label: "Hugging Face token"},
		}}},
	},
	{
		ConfigKind: configKind("iptvproviders"),
		Title:      "IPTV providers", Singular: "IPTV provider",
		Help: "An IPTV source whose live channels become Plex Live TV: an Xtream Codes account, or a plain M3U playlist URL.",
		Groups: []Group{
			{Title: "Provider", Footer: "An Xtream guide is the panel's own unless Guide URL names another XMLTV; an M3U provider has only its Guide URL, or dummy guides. {username} and {password} in a URL take the account's.", Paths: []string{"type", "enabled", "credentialsRef", "tuners", "refresh", "userAgent"}},
			{Title: "Xtream", When: &When{Path: "type", Values: []string{"Xtream"}}, Paths: []string{"server"}},
			{Title: "M3U", When: &When{Path: "type", Values: []string{"M3U"}}, Paths: []string{"playlistURL"}},
			{Title: "Guide", Paths: []string{"guideURL"}},
			{Title: "Plex guide", Paths: []string{"plexGuide.lineup", "plexGuide.enabled", "plexGuide.credentialsRef.name", "plexGuide.credentialsRef.key"}, Advanced: true},
			{Title: "Channels", Paths: []string{"filters", "channelNumberStart"}},
			{Title: "Automatic lineup", Help: "Rules that sort the playlist into categories and number them; until enabled the plan is only shown.", Paths: []string{"lineup.enabled", "lineup.trim", "lineup.exclude", "lineup.categories"}, Advanced: true},
			{Title: "Plex guide grids", Help: "Plex's own grids as a guide source for the channels paired with stations.", Paths: []string{"guideSources.plex.credentialsRef.name", "guideSources.plex.credentialsRef.key", "guideSources.plex.lineups", "guideSources.plex.refresh", "guideSources.plex.rate"}, Advanced: true},
			{Title: "Plex", Paths: []string{"device.friendlyName", "device.id", "dvr.maxChannels", "dvr.single"}, Advanced: true},
			{Title: "Stream", Paths: []string{"stream.buffer", "stream.linger", "stream.language"}, Advanced: true},
		},
		Labels: map[string]string{
			"guideURL": "Guide URL", "channelNumberStart": "First channel number",
			"dvr.maxChannels": "Channels per Plex DVR", "credentialsRef": "Account", "playlistURL": "Playlist URL",
			"plexGuide.lineup": "Plex lineup id", "plexGuide.enabled": "Channels on Plex's guide",
			"plexGuide.credentialsRef.name": "Plex token Secret", "plexGuide.credentialsRef.key": "Plex token key",
			"lineup.enabled": "Lineup numbers and retires channels", "lineup.trim": "Trim from names",
			"lineup.exclude": "Leave out", "lineup.categories": "Categories",
			"guideSources.plex.credentialsRef.name": "Plex token Secret", "guideSources.plex.credentialsRef.key": "Plex token key",
			"guideSources.plex.lineups": "Plex lineup ids", "guideSources.plex.refresh": "Fetch every",
			"guideSources.plex.rate": "Requests per second", "dvr.single": "One Plex DVR for every block",
		},
		// The lineup numbers its own channels.
		Only: map[string]*When{"channelNumberStart": unless("lineup.enabled", "true")},
		// Not required here: an M3U provider names a Secret only when its
		// URLs need one, and an Xtream provider without both keys reads
		// Valid=False, SecretKeyNotFound.
		Secrets: []Secret{{Path: "credentialsRef", Keys: []Key{
			{Key: "username", Label: "Username"},
			{Key: "password", Label: "Password"},
		}}},
		// The Plex guide's checkbox always posts plexGuide.enabled, which
		// alone is a plexGuide the CRD refuses (lineup and credentialsRef
		// are required): without a lineup there is no Plex guide.
		Ensure: func(spec map[string]any) {
			g, _ := spec["plexGuide"].(map[string]any)
			if l, _ := g["lineup"].(string); l == "" {
				delete(spec, "plexGuide")
			}
			// Likewise the lineup's switch alone, off, is no lineup; and a
			// guide source without its token's Secret is none.
			if l, ok := spec["lineup"].(map[string]any); ok && len(l) == 1 {
				if on, isBool := l["enabled"].(bool); isBool && !on {
					delete(spec, "lineup")
				}
			}
			if gs, ok := spec["guideSources"].(map[string]any); ok {
				p, _ := gs["plex"].(map[string]any)
				ref, _ := p["credentialsRef"].(map[string]any)
				if n, _ := ref["name"].(string); n == "" {
					delete(spec, "guideSources")
				}
			}
		},
	},
	{
		ConfigKind: configKind("iptvchannels"),
		Title:      "IPTV channels", Singular: "channel",
		Help: "One playlist entry in the lineup.",
		Groups: []Group{
			{Title: "Channel", Footer: "The provider and key cannot change once created.", Paths: []string{"providerRef", "key", "active", "number", "name", "group", "logo", "language"}},
			{Title: "Guide", Help: "A guide channel id, or a dummy guide; neither maps it by its tvg-id.", Paths: []string{"epg.channelID", "epg.dummy", "epg.dummyMinutes", "timeshiftMinutes"}},
			{Title: "Plex station", Help: "Overrides the automatic pairing with the provider's Plex lineup: a station, or off Plex.", Paths: []string{"epg.plex.station", "epg.plex.off"}, Advanced: true},
		},
		Labels: map[string]string{
			"providerRef": "Provider", "key": "Playlist key", "epg.channelID": "Guide channel id", "epg.dummy": "Dummy guide", "epg.dummyMinutes": "Dummy block minutes",
			"epg.plex.station": "Station", "epg.plex.off": "Keep off Plex",
		},
		// A dummy guide has a block length and no channel id; a channel
		// kept off Plex has no station.
		Only: map[string]*When{
			"epg.channelID":    unless("epg.dummy", "true"),
			"epg.dummyMinutes": when("epg.dummy", "true"),
			"epg.plex.station": unless("epg.plex.off", "true"),
		},
		ReadOnlyOnEdit: []string{"providerRef", "key"},
		// The category override is the Channels page's (Automatic, Off, a
		// category): the form does not draw it, and a save must carry the
		// stored value, the empty string of "off every DVR" included --
		// without this a save cleared it and turned an Off channel back on.
		Hidden: []string{"category"},
		// The dummy checkbox always posts, so an untouched Guide group
		// decodes to {dummy: false}, which the CRD refuses (exactly one of
		// channelID and dummy): no channel id and no dummy is no epg.
		// The Plex switch posts the same way: a station set means on Plex,
		// neither a station nor off is no override; and an epg left with
		// nothing is none.
		Ensure: func(spec map[string]any) {
			e, ok := spec["epg"].(map[string]any)
			if !ok {
				return
			}
			if p, ok := e["plex"].(map[string]any); ok {
				off, _ := p["off"].(bool)
				station, _ := p["station"].(string)
				switch {
				case off:
					delete(p, "station")
				case station != "":
					delete(p, "off")
				default:
					delete(e, "plex")
				}
			}
			if id, _ := e["channelID"].(string); id != "" {
				delete(e, "dummy")
			} else if d, _ := e["dummy"].(bool); !d {
				delete(e, "dummy")
				delete(e, "dummyMinutes")
			}
			if len(e) == 0 {
				delete(spec, "epg")
			}
		},
	},
}

// whenProvider is a condition on the ImportList form's provider choice.
func whenProvider(values ...string) *When {
	return &When{Path: "__choice.provider", Values: values}
}

// An Indexer's sources, as its Choice offers them.
const (
	indexerSourceTracker = "tracker"
	indexerSourceLibgen  = "libgen"
)

// indexerSource is the source a stored Indexer spec carries: Library
// Genesis when it has the libgen sub-object, else a tracker or
// Newznab/Torznab server -- which is also what a new form opens on.
func indexerSource(spec map[string]any) string {
	if _, ok := spec["libgen"]; ok {
		return indexerSourceLibgen
	}
	return indexerSourceTracker
}

// shapeIndexerSource shapes a decoded spec to the chosen source. Library
// Genesis is the libgen sub-object and nothing of a tracker's: no
// definition, no generic upstream, no credentials, no seeding. Its base URL
// is the person's to give, as a tracker's is: the form names no site's
// address (owner, 2026-12-29). A tracker has no libgen.
func shapeIndexerSource(spec map[string]any, value string) {
	switch value {
	case indexerSourceLibgen:
		for _, k := range []string{"definition", "definitionRef", "generic", "settings", "secretRef", "seedCriteria", "minimumSeeders", "animeCategories"} {
			delete(spec, k)
		}
		if _, ok := spec["libgen"].(map[string]any); !ok {
			spec["libgen"] = map[string]any{}
		}
	case indexerSourceTracker:
		delete(spec, "libgen")
	}
}

// ensureListCollection drops an ImportList's collection the form gave no
// title: the form's title is the collection's switch, since its
// visibility's checkboxes always decode to an object.
func ensureListCollection(spec map[string]any) {
	c, ok := spec["collection"].(map[string]any)
	if !ok {
		return
	}
	if t, _ := c["title"].(string); strings.TrimSpace(t) == "" {
		delete(spec, "collection")
	}
}

// importListProvider is the provider a stored ImportList spec carries:
// the one sub-object of importListProviders that exists.
func importListProvider(spec map[string]any) string {
	for _, p := range importListProviders {
		if _, ok := spec[p]; ok {
			return p
		}
	}
	return ""
}

// shapeImportListProvider shapes a decoded spec to the chosen provider:
// the others are dropped (a hidden section's stale inputs included) and
// the chosen one exists, as the empty object Plex and StevenLu are. A Plex
// list keeps the members it names only while it follows its Home's managed
// members: the field is hidden for a list of its own account, a hidden
// field still posts what it held, and the CRD refuses names without
// managed.
func shapeImportListProvider(spec map[string]any, value string) {
	if !slices.Contains(importListProviders, value) {
		return
	}
	for _, p := range importListProviders {
		if p != value {
			delete(spec, p)
		}
	}
	chosen, ok := spec[value].(map[string]any)
	if !ok {
		chosen = map[string]any{}
		spec[value] = chosen
	}
	if value == "plex" && chosen["accounts"] != "managed" {
		delete(chosen, "members")
	}
}
