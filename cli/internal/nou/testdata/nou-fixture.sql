-- nou の書き出し(D1 → sqlite)の形をまねた試験用の fixture。本物の中身ではない。
CREATE TABLE items (
  id TEXT PRIMARY KEY, title TEXT, markdown TEXT, url TEXT, thumbnail_url TEXT, youtube_video_id TEXT,
  source_entity TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'inbox', archived_at TEXT, tagging_status TEXT NOT NULL DEFAULT 'pending',
  is_collection INTEGER NOT NULL DEFAULT 0, collection_kind TEXT, collection_order INTEGER, published_at TEXT
);
CREATE TABLE item_relations (
  source_item_id TEXT NOT NULL, target_item_id TEXT NOT NULL, relation_type TEXT NOT NULL, position INTEGER,
  status TEXT NOT NULL DEFAULT 'inbox', archived_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1, PRIMARY KEY (source_item_id, target_item_id, relation_type)
);
CREATE TABLE tags (id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE item_tags (item_id TEXT NOT NULL, tag_id TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY (item_id, tag_id));
CREATE TABLE item_playback_progress (
  item_id TEXT PRIMARY KEY, position_seconds REAL NOT NULL, duration_seconds REAL NOT NULL, completed INTEGER NOT NULL DEFAULT 0,
  device_id TEXT, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE item_attachments (
  id TEXT PRIMARY KEY, item_id TEXT NOT NULL, object_key TEXT NOT NULL UNIQUE, filename TEXT NOT NULL, content_type TEXT NOT NULL,
  byte_size INTEGER NOT NULL, position INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE feed_subscriptions (
  id TEXT PRIMARY KEY, source_url TEXT NOT NULL, feed_url TEXT NOT NULL, source_kind TEXT NOT NULL DEFAULT 'note',
  name TEXT NOT NULL, folder_id TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, last_checked_at TEXT, last_success_at TEXT,
  last_error TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, sync_lease_until TEXT, version INTEGER NOT NULL DEFAULT 1,
  videos_folder_id TEXT, shorts_folder_id TEXT, next_sync_at TEXT, consecutive_failures INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE feed_entries (subscription_id TEXT NOT NULL, article_url TEXT NOT NULL, item_id TEXT, first_seen_at TEXT NOT NULL, PRIMARY KEY (subscription_id, article_url));
CREATE TABLE youtube_feed_preferences (root_item_id TEXT PRIMARY KEY, channel_ids_json TEXT NOT NULL DEFAULT '[]', include_shorts INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE classification_rules (id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE item_tag_suggestions (id TEXT PRIMARY KEY, item_id TEXT NOT NULL, kind TEXT NOT NULL, tag_id TEXT, proposed_name TEXT, confidence REAL NOT NULL, reason TEXT, status TEXT NOT NULL DEFAULT 'pending', created_at TEXT NOT NULL, resolved_at TEXT);

INSERT INTO items(id,title,markdown,url,thumbnail_url,youtube_video_id,source_entity,created_at,updated_at,status,archived_at,is_collection,collection_kind,collection_order,published_at) VALUES
 ('col-ml','機械学習','機械学習の資料。',NULL,NULL,NULL,'native','2026-01-01T00:00:00.000Z','2026-01-01T00:00:00.000Z','inbox',NULL,1,'normal',3,NULL),
 ('col-sub','深層学習',NULL,NULL,NULL,NULL,'native','2026-01-02T00:00:00.000Z','2026-01-02T00:00:00.000Z','inbox',NULL,1,'normal',1,NULL),
 ('col-ch','某チャンネル',NULL,'https://www.youtube.com/@mou',NULL,NULL,'native','2026-01-03T00:00:00.000Z','2026-01-03T00:00:00.000Z','inbox',NULL,1,'normal',NULL,NULL),
 ('col-chv','通常動画',NULL,NULL,NULL,NULL,'native','2026-01-03T00:00:01.000Z','2026-01-03T00:00:01.000Z','inbox',NULL,1,'youtube_playlist',NULL,NULL),
 ('col-chs','Shorts',NULL,NULL,NULL,NULL,'native','2026-01-03T00:00:02.000Z','2026-01-03T00:00:02.000Z','inbox',NULL,1,'youtube_playlist',NULL,NULL),
 ('c1','Transformer/推論: 速くする','本文です。

二段落目。','https://Example.com/articles/fast','https://example.com/og.png',NULL,'clip','2026-12-07T00:12:33.000Z','2026-12-07T00:12:33.000Z','inbox',NULL,0,NULL,NULL,'2026-12-05T00:00:00.000Z'),
 ('c2','アーカイブ済みの記事','memo','https://example.org/a',NULL,NULL,'clip','2026-11-30T01:00:00.000Z','2026-12-01T01:00:00.000Z','archived','2026-12-01T01:00:00.000Z',0,NULL,NULL,NULL),
 ('c3','本文の無いクリップ',NULL,'https://example.org/empty',NULL,NULL,'clip','2026-11-30T02:00:00.000Z','2026-11-30T02:00:00.456Z','inbox',NULL,0,NULL,NULL,NULL),
 ('n1','','メモだけ',NULL,NULL,NULL,'native','2026-12-02T03:00:00.000Z','2026-12-02T03:00:00.000Z','inbox',NULL,0,NULL,NULL,NULL),
 ('v1','動画その1','見たメモ','https://www.youtube.com/watch?v=aaaaaaaaaaa',NULL,'aaaaaaaaaaa','clip','2026-12-03T03:00:00.000Z','2026-12-03T03:00:00.000Z','inbox',NULL,0,NULL,NULL,'2026-12-01T00:00:00.000Z'),
 ('v2','ショート動画',NULL,'https://www.youtube.com/shorts/bbbbbbbbbbb',NULL,'bbbbbbbbbbb','clip','2026-12-04T03:00:00.000Z','2026-12-04T03:00:00.000Z','inbox',NULL,0,NULL,NULL,NULL),
 ('v3','チャンネル不明の動画',NULL,'https://www.youtube.com/watch?v=ccccccccccc',NULL,'ccccccccccc','clip','2026-12-05T03:00:00.000Z','2026-12-05T03:00:00.000Z','inbox',NULL,0,NULL,NULL,NULL);

INSERT INTO item_relations(source_item_id,target_item_id,relation_type,position,status,created_at,updated_at) VALUES
 ('col-ml','col-sub','contains',1,'inbox','x','x'),
 ('col-ml','c1','contains',1,'inbox','x','x'),
 ('col-sub','c1','contains',1,'inbox','x','x'),
 ('col-ml','c2','contains',2,'archived','x','x'),
 ('col-sub','c2','contains',2,'inbox','x','x'),
 ('col-chv','v1','contains',1,'inbox','x','x'),
 ('col-chs','v2','contains',1,'inbox','x','x'),
 ('col-ch','col-chv','contains',1,'inbox','x','x'),
 ('col-ch','col-chs','contains',2,'inbox','x','x'),
 ('c1','c2','references',NULL,'inbox','x','x');

INSERT INTO tags(id,name,created_at,updated_at) VALUES
 ('t1','機械学習','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
 ('t2','Rust','2026-01-02T00:00:00Z','2026-01-02T00:00:00Z'),
 ('t3','rust','2026-01-03T00:00:00Z','2026-01-03T00:00:00Z');
INSERT INTO item_tags VALUES ('c1','t1','x'),('c1','t2','x'),('c2','t3','x');

INSERT INTO item_playback_progress VALUES ('v1',500,512.4,1,'dev','2026-12-03T05:00:00.000Z',1),('v2',3,30,0,'dev','2026-12-04T05:00:00.000Z',1);
INSERT INTO item_attachments VALUES ('a1','c1','attachments/c1/figure-1.png','figure-1.png','image/png',4,1,'x','x',1),('a2','c1','attachments/c1/gone.png','gone.png','image/png',4,2,'x','x',1);

INSERT INTO feed_subscriptions(id,source_url,feed_url,source_kind,name,folder_id,enabled,last_success_at,created_at,updated_at,videos_folder_id,shorts_folder_id) VALUES
 ('s1','https://www.youtube.com/@mou','https://www.youtube.com/feeds/videos.xml?channel_id=UCmou','youtube_channel','某チャンネル','col-ch',1,'2026-12-06T00:00:00Z','2026-01-03T00:00:00Z','2026-01-03T00:00:00Z','col-chv','col-chs'),
 ('s2','https://blog.example.com','https://blog.example.com/feed','note','ブログ','col-ml',1,NULL,'2026-01-04T00:00:00Z','2026-01-04T00:00:00Z',NULL,NULL);
INSERT INTO feed_entries VALUES ('s2','https://blog.example.com/p1','c1','2026-12-01T00:00:00Z');
INSERT INTO youtube_feed_preferences VALUES ('col-ml','["UCmou"]',1,'x','x',1);
INSERT INTO classification_rules VALUES ('r1','規則','requires_membership_under',1,'x','x',1);
INSERT INTO item_tag_suggestions VALUES ('g1','c1','new',NULL,'提案',0.9,'理由','pending','x',NULL),('g2','c1','new',NULL,'済み',0.8,'理由','accepted','x','y');
