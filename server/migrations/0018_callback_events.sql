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
-- 0017 的十五列顺序不变，包含所有在租信息及原始 JSON 字节。
INSERT INTO deliveries_next SELECT * FROM deliveries;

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

-- 单例登录名及凭据代次均可变，应用看到的管理员标识独立持久化。
CREATE TABLE administrator_identity (
    administrator INTEGER PRIMARY KEY REFERENCES administrator(id) ON DELETE CASCADE CHECK(administrator=1),
    public_id TEXT NOT NULL UNIQUE CHECK (
        length(public_id)=36 AND substr(public_id,9,1)='-' AND substr(public_id,14,1)='-'
        AND substr(public_id,19,1)='-' AND substr(public_id,24,1)='-'
        AND length(replace(public_id,'-',''))=32 AND replace(public_id,'-','') NOT GLOB '*[^0-9a-f]*'
        AND substr(public_id,15,1)='4' AND substr(public_id,20,1) IN ('8','9','a','b')
    )
);
CREATE TRIGGER administrator_identity_immutable BEFORE UPDATE ON administrator_identity
BEGIN SELECT RAISE(ABORT, 'immutable administrator identity'); END;

-- 先保存交互，再排队。延迟外键保证提交时存在对应投递，整 Bot 删除仍可级联。
CREATE UNIQUE INDEX messages_bot_message ON messages(bot_id,id);
CREATE TABLE interaction_events (
    event_id TEXT PRIMARY KEY NOT NULL REFERENCES deliveries(event_id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    bot_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    message_revision INTEGER NOT NULL CHECK(typeof(message_revision)='integer' AND message_revision>=1),
    button_id TEXT NOT NULL CHECK(length(CAST(button_id AS BLOB))>0),
    callback_data TEXT NOT NULL CHECK(length(CAST(callback_data AS BLOB))<=4096),
    administrator_id TEXT NOT NULL REFERENCES administrator_identity(public_id),
    device_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    FOREIGN KEY(bot_id,message_id) REFERENCES messages(bot_id,id)
);
CREATE INDEX interaction_parent ON interaction_events(bot_id,message_id);
CREATE TRIGGER interaction_immutable BEFORE UPDATE ON interaction_events
BEGIN SELECT RAISE(ABORT, 'immutable interaction'); END;
CREATE TRIGGER interaction_protected BEFORE DELETE ON interaction_events
WHEN EXISTS (SELECT 1 FROM deliveries WHERE event_id=OLD.event_id)
BEGIN SELECT RAISE(ABORT, 'protected interaction'); END;

-- 保护点击时的关系，编辑当前附件不得解除保护。此表不授予下载权限。
CREATE TABLE interaction_attachments (
    event_id TEXT NOT NULL REFERENCES interaction_events(event_id) ON DELETE CASCADE,
    attachment_id TEXT NOT NULL REFERENCES attachments(id),
    PRIMARY KEY(event_id,attachment_id)
) WITHOUT ROWID;
CREATE INDEX interaction_attachment ON interaction_attachments(attachment_id);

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
