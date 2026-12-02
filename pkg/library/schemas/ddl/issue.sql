CREATE TABLE IF NOT EXISTS library.issue (
  "uid" uuid NOT NULL,
  "namespace" text NOT NULL,
  "name" text NOT NULL,
  "generate_name" text,
  "version" bigint NOT NULL,
  "generation" bigint,
  "creation_timestamp" timestamptz,
  "deletion_timestamp" timestamptz,
  "deletion_grace_period_seconds" bigint,
  "finalizers" text[],
  "deleted_seq" bigint,
  "spec" boolean,
  "spec_calculated_number_centis" integer,
  "spec_comic_ref" text,
  "spec_monitored" boolean DEFAULT true,
  "spec_number" text,
  "status" boolean,
  "status_active_download_ref" text,
  "status_conditions" integer,
  "status_cover_url" text,
  "status_credits" integer,
  "status_cutoff_met" boolean,
  "status_cutoff_reason" text,
  "status_date" timestamptz,
  "status_download_phase" text,
  "status_file_format" text,
  "status_file_format_score" integer,
  "status_file_quality" boolean,
  "status_file_quality_modifier" text,
  "status_file_quality_name" text,
  "status_file_quality_resolution" integer,
  "status_file_quality_source" text,
  "status_file_ref" text,
  "status_has_file" boolean,
  "status_last_live_search_at" timestamptz,
  "status_last_searched_at" timestamptz,
  "status_observed_generation" bigint,
  "status_overview" text,
  "status_pending_grab" boolean,
  "status_pending_grab_candidate" boolean,
  "status_pending_grab_candidate_grabbed_by" text,
  "status_pending_grab_candidate_manual" boolean,
  "status_pending_grab_candidate_purpose" text,
  "status_pending_grab_candidate_release" boolean,
  "status_pending_grab_candidate_release_edition" text,
  "status_pending_grab_candidate_release_format_score" integer,
  "status_pending_grab_candidate_release_guid" text,
  "status_pending_grab_candidate_release_indexer_languages" text[],
  "status_pending_grab_candidate_release_indexer_name" text,
  "status_pending_grab_candidate_release_indexer_ref" text,
  "status_pending_grab_candidate_release_info_hash" text,
  "status_pending_grab_candidate_release_languages" text[],
  "status_pending_grab_candidate_release_protocol" text,
  "status_pending_grab_candidate_release_quality" boolean,
  "status_pending_grab_candidate_release_quality_modifier" text,
  "status_pending_grab_candidate_release_quality_name" text,
  "status_pending_grab_candidate_release_quality_resolution" integer,
  "status_pending_grab_candidate_release_quality_source" text,
  "status_pending_grab_candidate_release_release_group" text,
  "status_pending_grab_candidate_release_revision" boolean,
  "status_pending_grab_candidate_release_revision_real" integer DEFAULT 0,
  "status_pending_grab_candidate_release_revision_repack" boolean DEFAULT false,
  "status_pending_grab_candidate_release_revision_version" integer DEFAULT 1,
  "status_pending_grab_candidate_release_size_bytes" bigint,
  "status_pending_grab_candidate_release_title" text,
  "status_pending_grab_candidate_score" integer,
  "status_pending_grab_candidate_source" boolean,
  "status_pending_grab_candidate_source_expected_info_hash" text,
  "status_pending_grab_candidate_source_indexer_download" boolean,
  "status_pending_grab_candidate_source_indexer_download_guid" text,
  "status_pending_grab_candidate_source_indexer_download__0bcbe5c7" text,
  "status_pending_grab_candidate_source_indexer_download_url" text,
  "status_pending_grab_candidate_source_magnet_url" text,
  "status_pending_grab_candidate_source_nzb_url" text,
  "status_pending_grab_candidate_source_torrent_url" text,
  "status_pending_grab_episodes" integer,
  "status_pending_grab_grab_at" timestamptz,
  "status_pending_grab_issues" text[],
  "status_pending_grab_protocol" text,
  "status_pending_grab_release_title" text,
  "status_phase" text,
  "status_search_attempts" boolean,
  "status_search_attempts_count" integer,
  "status_search_attempts_initial" timestamptz,
  "status_search_attempts_latest" timestamptz,
  "status_search_dispatch" boolean,
  "status_search_dispatch_answered_seq" bigint,
  "status_search_dispatch_delivery" boolean,
  "status_search_dispatch_delivery_attempts" integer,
  "status_search_dispatch_delivery_dead_lettered_at" timestamptz,
  "status_search_dispatch_delivery_last_nak_at" timestamptz,
  "status_search_dispatch_delivery_message" text,
  "status_search_dispatch_delivery_reason" text,
  "status_search_dispatch_delivery_state" text,
  "status_search_dispatch_destination" text,
  "status_search_dispatch_dispatched_at" timestamptz,
  "status_search_dispatch_seq" bigint,
  "status_search_dispatch_withdrawn" boolean,
  "status_source_id" text,
  "status_source_ids" integer,
  "status_store_date" timestamptz,
  "status_title" text,
  "status_volume" text,
  PRIMARY KEY ("uid")
);

CREATE TABLE IF NOT EXISTS library.issue__status_conditions (
  "uid" uuid NOT NULL,
  "ord" integer NOT NULL,
  "last_transition_time" timestamptz,
  "message" text,
  "observed_generation" bigint,
  "reason" text,
  "status" text,
  "type" text,
  PRIMARY KEY ("uid", "ord"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__status_credits (
  "uid" uuid NOT NULL,
  "ord" integer NOT NULL,
  "name" text NOT NULL,
  "role" text,
  PRIMARY KEY ("uid", "ord"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__status_pending_grab_episodes (
  "uid" uuid NOT NULL,
  "ord" integer NOT NULL,
  "number" integer,
  "season" integer,
  PRIMARY KEY ("uid", "ord"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__status_source_ids (
  "uid" uuid NOT NULL,
  "key" text NOT NULL,
  "value" text,
  PRIMARY KEY ("uid", "key"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__labels (
  "uid" uuid NOT NULL,
  "key" text NOT NULL,
  "value" text,
  PRIMARY KEY ("uid", "key"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__annotations (
  "uid" uuid NOT NULL,
  "key" text NOT NULL,
  "value" text,
  PRIMARY KEY ("uid", "key"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS library.issue__owner_references (
  "uid" uuid NOT NULL,
  "ord" integer NOT NULL,
  "api_version" text,
  "kind" text,
  "name" text NOT NULL,
  "owner_uid" uuid,
  "controller" boolean,
  "block_owner_deletion" boolean,
  PRIMARY KEY ("uid", "ord"),
  FOREIGN KEY (uid) REFERENCES library.issue (uid) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS issue_live ON library.issue (namespace, name) WHERE deleted_seq IS NULL;

CREATE INDEX IF NOT EXISTS issue_version ON library.issue (version);

CREATE INDEX IF NOT EXISTS issue_sel_spec_comic_ref ON library.issue ("spec_comic_ref") WHERE deleted_seq IS NULL;

CREATE INDEX IF NOT EXISTS issue_sel_status_download_phase ON library.issue ("status_download_phase") WHERE deleted_seq IS NULL;

CREATE INDEX IF NOT EXISTS issue__labels_kv ON library.issue__labels (key, value);

CREATE INDEX IF NOT EXISTS issue__owner_references_owner ON library.issue__owner_references (owner_uid);
