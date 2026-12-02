-- library_v1: the contract cluster-plex reads (the native-columns design,
-- section 4). Views and nothing else, each naming its columns. A change a
-- reader would notice is a library_v2, served beside v1 until no reader is
-- left on v1; a column a v1 view reads is never dropped without that.
--
-- The contract: changes commit in seq order; a row's version is its last
-- change's seq; a reader below floor lists again; each column holds the
-- API object's value at its path, absent is NULL and an absent list has no
-- rows; a delete's last state stays readable in *_gone, children included,
-- while its change row is in the window.

CREATE SCHEMA IF NOT EXISTS library_v1;

CREATE OR REPLACE VIEW library_v1.mediafile AS
SELECT namespace, name, uid, version, creation_timestamp AS created_at,
       spec_path AS path, spec_media_ref_kind AS media_kind, spec_media_ref_name AS media_name,
       spec_size_bytes AS size_bytes, spec_mod_time AS mod_time, spec_edition AS edition,
       status_probe_hash AS probe_hash,
       coalesce(status_media_info, false) AS media_info,
       status_media_info_container AS container, status_media_info_video_codec AS video_codec,
       status_media_info_video_profile AS video_profile, status_media_info_pixel_format AS pixel_format,
       status_media_info_video_bit_depth AS video_bit_depth, status_media_info_width AS width,
       status_media_info_height AS height, status_media_info_fps_milli AS fps_milli,
       status_media_info_video_bitrate_kbps AS video_bitrate_kbps,
       status_media_info_runtime_millis AS runtime_millis, status_media_info_hdr AS hdr,
       coalesce(status_markers, false) AS markers,
       status_markers_result AS markers_result, status_markers_analysis_result AS markers_analysis_result
FROM library.mediafile
WHERE deleted_seq IS NULL;

CREATE OR REPLACE VIEW library_v1.mediafile_gone AS
SELECT namespace, name, uid, version, creation_timestamp AS created_at,
       spec_path AS path, spec_media_ref_kind AS media_kind, spec_media_ref_name AS media_name,
       spec_size_bytes AS size_bytes, spec_mod_time AS mod_time, spec_edition AS edition,
       status_probe_hash AS probe_hash,
       coalesce(status_media_info, false) AS media_info,
       status_media_info_container AS container, status_media_info_video_codec AS video_codec,
       status_media_info_video_profile AS video_profile, status_media_info_pixel_format AS pixel_format,
       status_media_info_video_bit_depth AS video_bit_depth, status_media_info_width AS width,
       status_media_info_height AS height, status_media_info_fps_milli AS fps_milli,
       status_media_info_video_bitrate_kbps AS video_bitrate_kbps,
       status_media_info_runtime_millis AS runtime_millis, status_media_info_hdr AS hdr,
       coalesce(status_markers, false) AS markers,
       status_markers_result AS markers_result, status_markers_analysis_result AS markers_analysis_result,
       deleted_seq
FROM library.mediafile
WHERE deleted_seq IS NOT NULL;

-- The child views answer a gone file's uid too.
CREATE OR REPLACE VIEW library_v1.mediafile_key AS
SELECT m.uid, (k.ord - 1)::integer AS ord, k.key
FROM library.mediafile m, unnest(m.spec_media_ref_keys) WITH ORDINALITY AS k(key, ord);

CREATE OR REPLACE VIEW library_v1.mediafile_audio AS
SELECT uid, ord, "index", codec, profile, language, title, channels, channel_layout, bitrate_kbps,
       "default" AS is_default, commentary
FROM library.mediafile__status_media_info_audio;

CREATE OR REPLACE VIEW library_v1.mediafile_subtitle AS
SELECT uid, ord, "index", codec, language, title, forced, hearing_impaired, bitmap
FROM library.mediafile__status_media_info_subtitles;

CREATE OR REPLACE VIEW library_v1.mediafile_segment AS
SELECT uid, ord, kind, start_ms, end_ms, source, confidence
FROM library.mediafile__status_markers_segments;

CREATE OR REPLACE VIEW library_v1.mediafile_sidecar AS
SELECT uid, ord, name, language, forced, hi
FROM library.mediafile__status_sidecars;

CREATE OR REPLACE VIEW library_v1.episode AS
SELECT namespace, name, uid, version, creation_timestamp AS created_at,
       spec_series_ref AS series_ref, spec_season_number AS season_number, spec_episode_number AS episode_number,
       status_plex_id AS plex_id, status_title AS title, status_overview AS overview, status_air_date AS air_date
FROM library.episode
WHERE deleted_seq IS NULL;

CREATE OR REPLACE VIEW library_v1.episode_gone AS
SELECT namespace, name, uid, version, creation_timestamp AS created_at,
       spec_series_ref AS series_ref, spec_season_number AS season_number, spec_episode_number AS episode_number,
       status_plex_id AS plex_id, status_title AS title, status_overview AS overview, status_air_date AS air_date,
       deleted_seq
FROM library.episode
WHERE deleted_seq IS NOT NULL;

CREATE OR REPLACE VIEW library_v1.head AS
SELECT kind, seq, floor FROM library.head;

CREATE OR REPLACE VIEW library_v1.change AS
SELECT kind, seq, namespace, name, uid, op FROM library.change;
