-- 原创建时间对外可见，独立记录最近上传活动的 UTC Unix 纳秒。
ALTER TABLE attachment_uploads ADD COLUMN last_activity_ns INTEGER NOT NULL
 DEFAULT 0 CHECK(typeof(last_activity_ns)='integer');
-- 无法还原旧记录最后一次完成的时间，从升级时起至少再保留一天。
UPDATE attachment_uploads SET last_activity_ns=(CAST(strftime('%s','now') AS INTEGER)+1)*1000000000;

-- 墓碑独立于附件和 Bot 的级联删除，仅保留幂等作用域、请求摘要和到期时间。
CREATE TABLE attachment_upload_tombstones (
 identity TEXT NOT NULL CHECK(length(identity)>0),
 key TEXT NOT NULL CHECK(length(key)=36 AND key=lower(key)),
 digest BLOB NOT NULL CHECK(typeof(digest)='blob' AND length(digest)=32),
 expires_at_ns INTEGER NOT NULL CHECK(typeof(expires_at_ns)='integer'),
 PRIMARY KEY(identity,key)
) WITHOUT ROWID;
CREATE INDEX attachment_upload_tombstones_expiry ON attachment_upload_tombstones(expires_at_ns);
