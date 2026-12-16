-- 旧行以最小整数标识，避免 ADD COLUMN CHECK 扫全表或在迁移锁内回填。
-- 保留原创建时间；升级时间向上取整，无法还原最近上传时间时至少再保留一天。
ALTER TABLE attachment_uploads ADD COLUMN last_activity_ns INTEGER NOT NULL DEFAULT -9223372036854775808;
CREATE TABLE attachment_upload_upgrade (
 id INTEGER PRIMARY KEY CHECK(id=1),
 upgraded_at_ns INTEGER NOT NULL CHECK(typeof(upgraded_at_ns)='integer' AND upgraded_at_ns>0)
);
INSERT INTO attachment_upload_upgrade VALUES(1,(CAST(strftime('%s','now') AS INTEGER)+1)*1000000000);

-- 在写入时校验类型，保留标识只允许出现在旧行。
CREATE TRIGGER attachment_activity_insert BEFORE INSERT ON attachment_uploads
WHEN typeof(NEW.last_activity_ns)!='integer' OR NEW.last_activity_ns=-9223372036854775808
BEGIN
 SELECT RAISE(ABORT,'invalid upload activity');
END;
CREATE TRIGGER attachment_activity_update BEFORE UPDATE OF last_activity_ns ON attachment_uploads
WHEN typeof(NEW.last_activity_ns)!='integer' OR NEW.last_activity_ns=-9223372036854775808
BEGIN
 SELECT RAISE(ABORT,'invalid upload activity');
END;

-- 首次重试可能遇到时钟回拨，沿用原先回填后的 max(升级时间,活动时间)。
CREATE TRIGGER attachment_activity_floor AFTER UPDATE OF last_activity_ns ON attachment_uploads
WHEN OLD.last_activity_ns=-9223372036854775808
BEGIN
 UPDATE attachment_uploads
 SET last_activity_ns=max(NEW.last_activity_ns,(SELECT upgraded_at_ns FROM attachment_upload_upgrade WHERE id=1))
 WHERE identity=NEW.identity AND key=NEW.key;
END;

-- 墓碑独立于附件和 Bot 的级联删除，仅保留幂等作用域、请求摘要和到期时间。
CREATE TABLE attachment_upload_tombstones (
 identity TEXT NOT NULL CHECK(length(identity)>0),
 key TEXT NOT NULL CHECK(length(key)=36 AND key=lower(key)),
 digest BLOB NOT NULL CHECK(typeof(digest)='blob' AND length(digest)=32),
 expires_at_ns INTEGER NOT NULL CHECK(typeof(expires_at_ns)='integer'),
 PRIMARY KEY(identity,key)
) WITHOUT ROWID;
CREATE INDEX attachment_upload_tombstones_expiry ON attachment_upload_tombstones(expires_at_ns);
