-- 删除旧父表会级联删除两层交互记录。事务内暂存，换表后按父子顺序还原。
CREATE TEMP TABLE saved_interactions AS SELECT * FROM interaction_events;
CREATE TEMP TABLE saved_attachments AS SELECT * FROM interaction_attachments;
-- 旧附件可能已被标记 missing，不可重新按 ready 状态回填。
CREATE TEMP TABLE saved_delivery_refs AS SELECT * FROM delivery_attachments;
DROP TRIGGER delivery_attachment_validate;
DROP TRIGGER delivery_attachment_protected;
DROP VIEW delivery_snapshot_attachments;
DROP TRIGGER interaction_protected;
DROP TRIGGER idempotency_bot_delete;

CREATE TABLE deliveries_next (
    delivery_id TEXT PRIMARY KEY NOT NULL CHECK (length(delivery_id) > 0),
    event_id TEXT NOT NULL UNIQUE CHECK (length(event_id) > 0),
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    payload_json TEXT NOT NULL CHECK (
        json_valid(payload_json) AND json_type(payload_json) = 'object'
        AND ((json_extract(payload_json,'$.type') IS 'message.created'
        AND json_type(payload_json,'$.message') IS 'object'
        AND json_extract(payload_json,'$.message.bot_id') IS bot_id
        AND json_extract(payload_json,'$.message.sender') IS 'administrator') OR json_extract(payload_json,'$.type') IS 'button.callback')
    ),
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','leased','retry_wait','failed','acked')),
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
    acked_at TEXT,
    ack_consumer_id TEXT,
    ack_token_hash BLOB,
    ack_credential_generation INTEGER,
    CHECK (
        (state <> 'acked' AND acked_at IS NULL AND ack_consumer_id IS NULL
         AND ack_token_hash IS NULL AND ack_credential_generation IS NULL)
        OR
        (state = 'acked' AND typeof(acked_at)='text' AND acked_at <> ''
         AND typeof(ack_consumer_id)='text' AND ack_consumer_id <> ''
         AND typeof(ack_token_hash)='blob' AND length(ack_token_hash)=32
         AND typeof(ack_credential_generation)='integer' AND ack_credential_generation>=1)
    ),
    CHECK (
        (state IN ('pending','retry_wait','failed','acked') AND lease_consumer_id IS NULL AND lease_token_hash IS NULL
         AND lease_started_at IS NULL AND lease_until IS NULL AND lease_credential_generation IS NULL)
        OR
        (state = 'leased' AND typeof(lease_consumer_id) = 'text' AND lease_consumer_id <> ''
         AND typeof(lease_token_hash) = 'blob' AND length(lease_token_hash) = 32
         AND typeof(lease_started_at) = 'text' AND typeof(lease_until) = 'text'
         AND lease_started_at < lease_until AND typeof(lease_credential_generation) = 'integer'
         AND lease_credential_generation >= 1)
    )
);
-- 0021 的原十五列顺序不变，包含所有在租信息及原始 JSON 字节。
INSERT INTO deliveries_next SELECT *,NULL,NULL,NULL,NULL FROM deliveries;

DROP TABLE deliveries;
ALTER TABLE deliveries_next RENAME TO deliveries;

INSERT INTO delivery_attachments SELECT * FROM saved_delivery_refs;
DROP TABLE temp.saved_delivery_refs;
INSERT INTO interaction_events SELECT * FROM saved_interactions;
INSERT INTO interaction_attachments SELECT * FROM saved_attachments;
DROP TABLE temp.saved_attachments;
DROP TABLE temp.saved_interactions;
CREATE TRIGGER interaction_protected BEFORE DELETE ON interaction_events
WHEN EXISTS (SELECT 1 FROM deliveries WHERE event_id=OLD.event_id AND state<>'acked')
BEGIN SELECT RAISE(ABORT, 'protected interaction'); END;

-- 在租时间固定九位。旧 next_attempt_at 是 RFC3339Nano，索引表达式补齐尾零，不改原文。
CREATE INDEX deliveries_expiry ON deliveries(bot_id,lease_credential_generation,lease_until,delivery_id) WHERE state='leased';
CREATE INDEX deliveries_due ON deliveries(bot_id,state,
    substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',enqueue_seq,delivery_id);
-- FIFO 扫过未来前缀时直接比较索引尾列，跳过回表及重复字符串运算。
CREATE INDEX deliveries_pending ON deliveries(bot_id,state,enqueue_seq,delivery_id,
    substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z');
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

CREATE TRIGGER callback_delivery_snapshot BEFORE INSERT ON deliveries
WHEN json_extract(NEW.payload_json,'$.type') IS 'button.callback' AND NOT EXISTS (
    SELECT 1 FROM interaction_events e WHERE e.event_id=NEW.event_id AND e.bot_id=NEW.bot_id
        AND json_extract(NEW.payload_json,'$.message_id') IS e.message_id
        AND json_extract(NEW.payload_json,'$.message_revision') IS e.message_revision
        AND json_extract(NEW.payload_json,'$.button_id') IS e.button_id
        AND json_extract(NEW.payload_json,'$.callback_data') IS e.callback_data
        AND json_extract(NEW.payload_json,'$.administrator_id') IS e.administrator_id
        AND json_extract(NEW.payload_json,'$.device_id') IS e.device_id
        AND json_extract(NEW.payload_json,'$.created_at') IS e.created_at
)
BEGIN SELECT RAISE(ABORT, 'invalid callback snapshot'); END;

-- 完成后仅允许正常清理，不再允许改写成功摘要或重开租约。
CREATE TRIGGER delivery_ack_immutable BEFORE UPDATE ON deliveries
WHEN OLD.state='acked'
BEGIN SELECT RAISE(ABORT, 'immutable acknowledged delivery'); END;

CREATE VIEW delivery_snapshot_attachments AS
SELECT d.event_id, d.bot_id,
    CASE WHEN ref.type='object' AND json_type(ref.value,'$.id')='text'
        THEN json_extract(ref.value,'$.id') END AS attachment_id,
    CASE WHEN ref.type='object' THEN json_extract(ref.value,'$.kind') END AS kind
FROM deliveries d CROSS JOIN json_each(
    CASE WHEN json_type(d.payload_json,'$.message.attachments') IS NULL THEN '[]'
         WHEN json_type(d.payload_json,'$.message.attachments')='array'
             AND json_array_length(d.payload_json,'$.message.attachments')<=10
         THEN json_extract(d.payload_json,'$.message.attachments')
         ELSE '[null]' END
) ref
WHERE d.state<>'acked' AND json_extract(d.payload_json,'$.type')='message.created';

CREATE TRIGGER delivery_attachment_validate BEFORE INSERT ON delivery_attachments
WHEN NOT EXISTS (
    SELECT 1 FROM delivery_snapshot_attachments s JOIN attachments a ON a.id=s.attachment_id
    WHERE s.event_id=NEW.event_id AND s.attachment_id=NEW.attachment_id
        AND a.bot_id=s.bot_id AND a.kind=s.kind AND a.state='ready'
)
BEGIN SELECT RAISE(ABORT, 'invalid delivery attachment'); END;

CREATE TRIGGER delivery_attachment_capture AFTER INSERT ON deliveries
WHEN json_extract(NEW.payload_json,'$.type')='message.created'
BEGIN
    INSERT INTO delivery_attachments
    SELECT event_id,attachment_id FROM delivery_snapshot_attachments WHERE event_id=NEW.event_id;
END;

CREATE TRIGGER delivery_attachment_protected BEFORE DELETE ON delivery_attachments
WHEN EXISTS (SELECT 1 FROM deliveries WHERE event_id=OLD.event_id AND state<>'acked')
BEGIN SELECT RAISE(ABORT, 'protected delivery attachment'); END;

-- 按补齐纳秒的 UTC 时间切分互斥的已到期区间。每个前缀内共用两种状态的 FIFO，
-- 因此即使大量记录具有相同的入队序号，也能直接定位到第一项。
-- 仅索引候选状态，领取时 SQLite 同步移除，保持 total_changes() 只计业务行。
CREATE INDEX deliveries_due_3 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,3),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_8 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,8),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_13 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,13),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_16 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,16),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_19 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,19),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_23 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,23),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_26 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,26),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');

CREATE INDEX deliveries_due_30 ON deliveries(bot_id,
    substr(substr(next_attempt_at,1,19)||'.'||substr(
        CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END
        || '000000000',1,9)||'Z',1,30),enqueue_seq,delivery_id)
WHERE state IN ('pending','retry_wait');
