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

// fieldHelp is each field's help where the CRD's own first sentence is not
// plain language (it opens with the field's Go name, or cites a design
// record): one sentence a person can act on (HIG Writing). By kind, then
// the field's path. A field without an entry here and without a plain
// description shows no help.
var fieldHelp = map[string]map[string]string{
	"rootfolders": {
		"defaults.anime.qualityProfileRef": "The profile an anime series or movie is moved to once it is known to be anime.",
		"defaults.anime.rootFolderRef":     "The anime root folder an anime series is moved to once it is known to be anime; with none, the item stays in this folder.",
		"defaults.anime.seriesType":        "How an anime series is numbered once it is known to be anime.",
		"defaults.delayProfileRef":         "The delay profile new items start with.",
		"defaults.minimumAvailability":     "When a new movie counts as available to search for.",
		"defaults.monitorNewItems":         "Whether newly discovered seasons and episodes are monitored.",
		"defaults.qualityProfileRef":       "The quality profile new items are ranked against.",
		"defaults.region":                  "The Audible store an audiobook search uses, and an added audiobook takes; blank means the US store.",
		"defaults.searchOnAdd":             "Search for an item as soon as it is added.",
		"defaults.seasonFolder":            "Keep each season of a new series in a folder of its own.",
		"defaults.seriesType":              "How a new series is numbered: by season and episode, by date, or in one run.",
		"defaults.subtitleProfileRef":      "The subtitle profile new items start with.",
		"defaults.transcodeProfileRef":     "The transcode profile new items start with.",
		"minFreeBytes":                     "Free space that must remain for an import to go ahead; 0 turns the check off.",
		"naming.colonReplacement":          "What replaces a colon in a title when it is written to disk.",
		"naming.multiEpisodeStyle":         "How a file that holds several episodes is named.",
		"naming.organizeFolders":           "Let a rename move a file that is not a video into the folder its name calls for, under the folder of its artist, author or series.",
		"naming.renameFiles":               "Rename a file in the library to its proper name when it does not have it.",
		"naming.renameTranscoded":          "Rename a transcoded file to its proper name, in the folder it is already in, so a name that described the old codec is dropped.",
		"naming.writeNFO":                  "Write artist and album information files beside music and audiobook folders, for Plex's music agent to read.",
		"permissions.dirMode":              "The octal permissions given to folders the import creates.",
		"permissions.fileMode":             "The octal permissions given to files the import places.",
		"recycleBin.cleanupDays":           "How long a recycled file is kept before it is removed; 0 keeps recycled files until you remove them.",
		"scanSchedule":                     "When the folder is scanned for changes, as a cron expression.",
	},
	"qualityprofiles": {
		"audio.completeFirst":               "Rank a release that carries every wanted audio language above one that does not, before anything else.",
		"audio.graft":                       "Complete a release that lacks a wanted language with the audio of another release.",
		"bitrateLimits":                     "Limits on a file's overall bitrate for each resolution; a resolution not listed is not checked.",
		"cutoffFormatScore":                 "The custom format score at which upgrading for format stops.",
		"enabledFormatGroups":               "Turns on optional families of TRaSH custom formats.",
		"lastResortFormats":                 "Custom formats a release may match and still be taken, as a last resort, when its score is below the minimum.",
		"mediaKind":                         "The kind of media this profile is for.",
		"minFormatScore":                    "The lowest custom format score a release may have.",
		"minUpgradeFormatScore":             "How much the format score must improve for a release to count as an upgrade.",
		"preferSmallest":                    "Among equal releases, take the smallest rather than the one closest to the ideal size.",
		"preferredProtocol":                 "Rank releases of one protocol above the other.",
		"properPolicy":                      "How proper and repack releases are treated.",
		"scoreSet":                          "Which column of TRaSH scores is applied.",
		"sizeLimits":                        "Size limits for each quality, over the size table.",
		"sizeLimits[].maxMBPerMinute":       "The largest size accepted, in MB for each minute of runtime.",
		"sizeLimits[].minMBPerMinute":       "The smallest size accepted, in MB for each minute of runtime.",
		"sizeLimits[].preferredMBPerMinute": "The ideal size, in MB for each minute of runtime.",
		"sizeTable":                         "Which built-in table of size limits applies.",
		"tiers[].lastResort":                "Take this tier only when nothing better exists.",
		"upgradeAllowed":                    "Replace a file already in the library with a better release.",
	},
	"downloadclients": {
		"replicas":                           "How many engine pods share the work.",
		"torrent.downloadLimitBps":           "The most the engine downloads at once, in bytes a second.",
		"torrent.enableDHT":                  "Find peers through the distributed hash table.",
		"torrent.enablePEX":                  "Exchange peers with the peers already connected.",
		"torrent.listenPort":                 "The port the engine listens on for peers.",
		"torrent.maxActive":                  "The most torrents that transfer at once on each engine.",
		"torrent.maxSeeding":                 "The most completed torrents that seed at once on each engine.",
		"torrent.maxUnverifiedBytes":         "How much downloaded data may wait to be checked before the engine stops asking for more.",
		"torrent.proxy.hostnameLookup":       "Resolve names through the proxy, so a name is sent to it unresolved.",
		"torrent.proxy.peerConnections":      "Connect to peers through the proxy.",
		"torrent.proxy.udp":                  "Send UDP traffic, such as trackers and peer discovery, through the proxy.",
		"torrent.publicIP":                   "The address given to peers and trackers when the engine cannot find its own, for example behind NAT.",
		"torrent.publishDir":                 "Where finished torrents are kept, in a folder for each category; blank means /data/torrents.",
		"torrent.removeCompleted":            "Remove a torrent from the engine once it is imported and its seeding goal is met.",
		"torrent.scratch.accessModes":        "How the working area's volume may be mounted.",
		"torrent.scratch.existingClaim":      "Use a volume claim that already exists as the working area.",
		"torrent.scratch.sizeLimit":          "The size of the working area.",
		"torrent.scratch.storageClassName":   "The storage class of the working area's volume.",
		"torrent.scratch.volumeName":         "Bind the working area to a volume that already exists, such as one provisioned by hand.",
		"torrent.seed.inactiveTime":          "How long a finished torrent may seed without uploading before its seeding goal counts as met.",
		"torrent.seed.packSeedTime":          "How long a season or discography torrent seeds before it is removed.",
		"torrent.seed.seedTime":              "How long a torrent of a single item seeds before it is removed.",
		"torrent.stallTimeout":               "How long a torrent may go without downloading a byte before it fails as stalled and its release is blocked.",
		"torrent.uploadLimitBps":             "The most the engine uploads at once, in bytes a second.",
		"usenet.abortHealthPercent":          "The article health, in percent, below which a download is given up.",
		"usenet.autoscale.maxReplicas":       "The most engines that run, one on each node.",
		"usenet.autoscale.minReplicas":       "The fewest engines kept running; 0 lets an idle client run none.",
		"usenet.bandwidth.defaultLinkSpeed":  "The link speed assumed for a node that does not state one.",
		"usenet.bandwidth.limitPercent":      "The share of a node's link an engine never exceeds.",
		"usenet.bandwidth.perTransfer":       "The rate each transfer is planned at.",
		"usenet.bandwidth.requestPercent":    "The share of a node's link an engine is always given.",
		"usenet.connectionPools":             "Connection budgets that several providers share, for an account whose plan caps its servers together.",
		"usenet.downloadTimeout":             "How long a download may take from when it was added, waiting, repair and unpacking included, before it fails.",
		"usenet.healthAction":                "What happens when a download's article health falls too low.",
		"usenet.maxActive":                   "How many downloads transfer at once; the rest wait their turn.",
		"usenet.maxPostProcess":              "How many downloads are checked, repaired, unpacked and published at once.",
		"usenet.postProcess.cleanupPatterns": "File name patterns of junk to remove after unpacking, such as *.nfo.",
		"usenet.postProcess.deleteArchives":  "Remove the archives and repair files after a successful unpack.",
		"usenet.preCheck":                    "Check that the first articles of a release exist before committing to the download.",
		"usenet.propagationDelay":            "How long to wait after a release is posted before starting it, so its articles can spread.",
		"usenet.providers[].pool":            "The shared connection budget this provider draws from.",
		"usenet.providers[].quotaBytes":      "The transfer allowance of the provider's plan, counted across every engine and restart.",
		"usenet.providers[].quotaPeriod":     "When the allowance starts again: each month, or never for a block account.",
		"usenet.publishDir":                  "Where finished downloads are kept, in a folder for each category.",
		"usenet.scratch.accessModes":         "How the working area's volume may be mounted.",
		"usenet.scratch.existingClaim":       "Use a volume claim that already exists as the working area.",
		"usenet.scratch.sizeLimit":           "The size of the working area.",
		"usenet.scratch.storageClassName":    "The storage class of the working area's volume.",
		"usenet.scratch.volumeName":          "Bind the working area to a volume that already exists, such as one provisioned by hand.",
		"usenet.stallTimeout":                "How long a download may go without finishing an article before it fails as stalled and its release is blocked.",
	},
	"importlists": {
		"arr.baseURL":                        "The address of the other instance.",
		"automaticAdd":                       "Add items as they appear on the list; off, the list is only reported.",
		"defaults.delayProfileRef":           "The delay profile added items start with.",
		"defaults.minimumAvailability":       "When an added movie counts as available to search for.",
		"defaults.monitorNewItems":           "Whether new seasons and episodes of added series are monitored.",
		"defaults.qualityProfileRef":         "The quality profile added items are ranked against.",
		"defaults.rootFolderRef":             "The root folder an added item is created under.",
		"defaults.searchOnAdd":               "Search for an item as soon as the list adds it.",
		"defaults.seasonFolder":              "Keep each season of an added series in a folder of its own.",
		"defaults.seriesType":                "How an added series is numbered.",
		"libraries.anime.qualityProfileRef":  "The quality profile this library's items are added with.",
		"libraries.anime.rootFolderRef":      "The root folder this library's items are added under.",
		"libraries.movies.qualityProfileRef": "The quality profile this library's items are added with.",
		"libraries.movies.rootFolderRef":     "The root folder this library's items are added under.",
		"libraries.tv.qualityProfileRef":     "The quality profile this library's items are added with.",
		"libraries.tv.rootFolderRef":         "The root folder this library's items are added under.",
		"refreshInterval":                    "How often the list is checked.",
		"syncLevel":                          "What happens to items that have fallen off the list.",
		"tmdb.listID":                        "The number of the TMDB list.",
		"trakt.listSlug":                     "The short name of the user's list, for a list of their own.",
		"trakt.listType":                     "Which kind of Trakt list to follow.",
	},
	"indexerproxies": {
		"requestTimeout": "How long a request through the proxy may take.",
	},
	"indexers": {
		"animeCategories":           "The category numbers to search for anime.",
		"animeOnly":                 "Ask this indexer only for anime, in automatic and interactive searches alike.",
		"animeStandardFormatSearch": "Also search anime by season and episode number.",
		"baseURL":                   "The address of the indexer.",
		"definition":                "For a tracker, pick a bundled Cardigann definition, or leave it blank for a generic Newznab or Torznab upstream.",
		"definitionRef":             "The name of a definition kept as a cluster object, used in place of a bundled one.",
		"downloadClientRef":         "Send grabs from this indexer to this download client.",
		"enableAutomaticSearch":     "Let automatic searches use this indexer.",
		"enableInteractiveSearch":   "Let interactive searches use this indexer.",
		"enableRss":                 "Check this indexer for new releases on a schedule.",
		"generic.apiPath":           "The path of the API under the base address.",
		"limits.grabLimit":          "The most grabs allowed in each period.",
		"limits.queryLimit":         "The most searches allowed in each period.",
		"minimumSeeders":            "The fewest seeders a torrent may have to be considered; 0 allows releases with none.",
		"proxyRef":                  "Route this indexer's requests through this proxy.",
		"requestDelay":              "The shortest wait between requests to the indexer.",
		"rssInterval":               "How often the indexer is checked for new releases.",
		"seedCriteria.inactiveTime": "How long a finished torrent may seed without uploading before its seeding goal counts as met.",
		"seedCriteria.packSeedTime": "How long a season or discography torrent seeds before it is removed.",
		"seedCriteria.seedTime":     "How long a torrent of a single item seeds before it is removed.",
	},
	"iptvchannels": {
		"epg.channelID":    "The channel's id in the provider's guide.",
		"epg.dummyMinutes": "The length of each block of the dummy guide.",
		"epg.plex.station": "The station's grid key, the same in every Plex lineup: the part of a lineup channel's id after its dash.",
		"number":           "The channel number Plex shows, such as 1001 or 5.1.",
		"providerRef":      "The IPTV provider this channel belongs to.",
		"timeshiftMinutes": "Move this channel's programmes by this many minutes.",
	},
	"iptvproviders": {
		"channelNumberStart":      "The number automatic numbering begins at.",
		"device.friendlyName":     "The name Plex shows, followed by the number of each block's first channel.",
		"device.id":               "Pins the first block's device id when the blocks are first packed: eight upper-case hex digits, unique among all providers.",
		"dvr.maxChannels":         "The most channels in a block.",
		"dvr.single":              "Put every block on one Plex DVR with one guide of the whole lineup, instead of a DVR for each block.",
		"filters[].caseSensitive": "Match upper and lower case as different.",
		"filters[].type":          "Whether the filter matches an entry's group exactly, or its channel name in part.",
		"guideURL":                "An XMLTV guide to use instead of the panel's own.",
		"playlistURL":             "The address of the playlist, http or https; {username} and {password} in it are replaced from the credentials.",
		"plexGuide.lineup":        "A Plex cloud lineup, by its id or its lineup address.",
		"stream.language":         "The language declared for audio and subtitle tracks that name none, as a BCP-47 or ISO 639-2 code; Plex otherwise shows such a track as Unknown.",
		"stream.userAgents":       "A pool of user agents, one for each stream held open at once; the relay streams no more channels at once than the pool holds.",
		"userAgent":               "The user agent sent with playlist, guide and stream requests.",
	},
	"metadataproviders": {
		"baseURL":                     "Use this address instead of the provider's own.",
		"contactUserAgent":            "The contact text sent in the user agent, so the provider can reach you.",
		"mediux.preferredCreators":    "MediUX users whose sets win, in order.",
		"rateLimit.perDay":            "The most requests in a calendar day.",
		"rateLimit.requestsPerSecond": "The steady request rate, as a decimal such as 1.5.",
	},
	"subtitleprofiles": {
		"cutoff":                       "The language that, once it is satisfied, stops further searching for the file.",
		"embedded.ignoreASS":           "Ignore ASS and SSA tracks when looking for embedded subtitles.",
		"embedded.ignorePGS":           "Ignore image-based PGS tracks when looking for embedded subtitles.",
		"embedded.ignoreVobSub":        "Ignore image-based VobSub tracks when looking for embedded subtitles.",
		"embedded.skipCommentary":      "Ignore tracks whose title marks them as commentary.",
		"languageEquals":               "Pairs written from:to that make two language tags interchangeable, such as pt-BR:pt.",
		"languages":                    "The languages wanted.",
		"languages[].audioExclude":     "Skip this language when the file already has an audio track in it.",
		"languages[].audioOnlyInclude": "Want this language only when the file has an audio track in it.",
		"mustContain":                  "Patterns that must all match a subtitle's release information for it to be accepted.",
		"mustNotContain":               "Patterns of which none may match a subtitle's release information for it to be accepted.",
		"originalFormat":               "Keep the subtitle in the format the provider served instead of converting it to SRT.",
		"providers":                    "The subtitle providers to search, in order.",
		"search.adaptiveDelay":         "How long after a file's release date searches keep to the base interval before backing off.",
		"search.adaptiveDelta":         "The interval between searches once that time has passed.",
		"selector.matchLabels":         "Apply this profile only to files with all of these labels.",
		"upgrade.lookbackDays":         "How many days after the original download an upgrade is still tried.",
		"upgrade.minDeltaPoints":       "How many points better a candidate must score to replace the current subtitle.",
	},
	"subtitleproviders": {
		"options":                "Extra settings the provider accepts, as name and value pairs; see the provider's own documentation for the names.",
		"requestsPerSecondMilli": "The request rate in thousandths of a request a second, so 5 a second is 5000.",
	},
	"transcodeprofiles": {
		"activeDeadline":                  "How long a task may run before it is stopped and blocked.",
		"container":                       "Not used: every transcode is written as MP4.",
		"gpu.runtimeClassName":            "The runtime class of the pod that encodes.",
		"maxConcurrent":                   "The most files of this profile that transcode at once, on every kind of hardware together.",
		"policy.keepCodecs":               "Source video codecs that are kept as they are, not encoded.",
		"policy.maxOutputToSourcePercent": "Fail a job whose encode is larger than this share of the source: 100 refuses any encode bigger than the file it replaces.",
		"policy.maxVideoBitrateKbps":      "Encode an HEVC source that would otherwise be copied when its video bitrate, scaled to 1920x1080, is above this.",
		"policy.minDuration":              "The shortest source considered for transcoding; 0s considers every file.",
		"policy.recycleBin":               "Keep the replaced source in the root folder's recycle bin.",
		"policy.replaceSource":            "Replace the source with the output on success; off, the source stays in place.",
		"scratch":                         "The size limit of the encode pod's scratch space.",
		"selector.matchLabels":            "Apply this profile only to files with all of these labels.",
	},
}

// enumLabels are the words a few enumerated values are shown as, where
// [HumanizeValue]'s are not the ones a person means (kind, then path, then
// value).
var enumLabels = map[string]map[string]map[string]string{
	"importlists": {
		"arr.kind": {"radarr": "Movies", "sonarr": "Series", "lidarr": "Music", "readarr": "Books", "clustarr": "Clustarr"},
	},
	"qualityprofiles": {
		"scoreSet": {"default": "Standard", "anime-radarr": "Anime (Movies)", "anime-sonarr": "Anime (Series)"},
	},
}

func init() {
	for i := range kinds {
		kinds[i].FieldHelp = fieldHelp[kinds[i].Slug]
		kinds[i].EnumLabels = enumLabels[kinds[i].Slug]
	}
}
