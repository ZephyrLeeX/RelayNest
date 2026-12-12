-- 原始快照与已有 pending 数据逐列保留。暂拆引用旧表的 Bot 墓碑触发器，
-- 表名恢复后按 0007 原定义重建，整个升级共用一个迁移事务。
DROP TRIGGER idempotency_bot_delete;

CREATE TABLE deliveries_next (
    delivery_id TEXT PRIMARY KEY NOT NULL CHECK (length(delivery_id) > 0),
    event_id TEXT NOT NULL UNIQUE CHECK (length(event_id) > 0),
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    payload_json TEXT NOT NULL CHECK (
        json_valid(payload_json) AND json_type(payload_json) = 'object'
        AND json_extract(payload_json,'$.type') IS 'message.created'
        AND json_type(payload_json,'$.message') IS 'object'
        AND json_extract(payload_json,'$.message.bot_id') IS bot_id
        AND json_extract(payload_json,'$.message.sender') IS 'administrator'
    ),
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','leased')),
    state_version INTEGER NOT NULL DEFAULT 1 CHECK (typeof(state_version) = 'integer' AND state_version >= 1),
    attempt INTEGER NOT NULL DEFAULT 0 CHECK (typeof(attempt) = 'integer' AND attempt >= 0),
    retry_generation INTEGER NOT NULL DEFAULT 0 CHECK (typeof(retry_generation) = 'integer' AND retry_generation >= 0),
    enqueue_seq INTEGER NOT NULL CHECK (typeof(enqueue_seq) = 'integer' AND enqueue_seq >= 1),
    next_attempt_at TEXT NOT NULL,
    lease_consumer_id TEXT,
    lease_token_hash BLOB,
    lease_started_at TEXT,
    lease_until TEXT,
    lease_credential_generation INTEGER,
    CHECK (
        (state = 'pending' AND lease_consumer_id IS NULL AND lease_token_hash IS NULL
         AND lease_started_at IS NULL AND lease_until IS NULL AND lease_credential_generation IS NULL)
        OR
        (state = 'leased' AND typeof(lease_consumer_id) = 'text' AND lease_consumer_id <> ''
         AND typeof(lease_token_hash) = 'blob' AND length(lease_token_hash) = 32
         AND typeof(lease_started_at) = 'text' AND typeof(lease_until) = 'text'
         AND lease_started_at < lease_until AND typeof(lease_credential_generation) = 'integer'
         AND lease_credential_generation >= 1)
    )
);
INSERT INTO deliveries_next(delivery_id,event_id,bot_id,payload_json,state,state_version,
    attempt,retry_generation,enqueue_seq,next_attempt_at)
SELECT delivery_id,event_id,bot_id,payload_json,state,state_version,attempt,retry_generation,
    enqueue_seq,next_attempt_at FROM deliveries;

DROP TABLE deliveries;
ALTER TABLE deliveries_next RENAME TO deliveries;

-- 先按 Bot 与 pending 状态定位，再按 FIFO 遍历。资格判定仍精确比较旧纳秒时间。
CREATE INDEX deliveries_pending ON deliveries(bot_id, state, enqueue_seq, delivery_id);
CREATE TRIGGER deliveries_snapshot_immutable BEFORE UPDATE OF delivery_id, event_id, bot_id, payload_json, enqueue_seq ON deliveries
WHEN NEW.delivery_id IS NOT OLD.delivery_id OR NEW.event_id IS NOT OLD.event_id
    OR NEW.bot_id IS NOT OLD.bot_id OR NEW.payload_json IS NOT OLD.payload_json OR NEW.enqueue_seq IS NOT OLD.enqueue_seq
BEGIN SELECT RAISE(ABORT, 'immutable delivery snapshot'); END;

CREATE UNIQUE INDEX deliveries_lease_token_hash ON deliveries(lease_token_hash) WHERE state = 'leased';

CREATE TRIGGER idempotency_bot_delete BEFORE DELETE ON bots
BEGIN
    UPDATE idempotency SET result_json=NULL,expired_at=strftime('%Y-%m-%dT%H:%M:%fZ','now')
    WHERE expired_at IS NULL AND (
        message_id IN (SELECT id FROM messages WHERE bot_id=OLD.id) OR
        delivery_id IN (SELECT delivery_id FROM deliveries WHERE bot_id=OLD.id)
    );
END;
