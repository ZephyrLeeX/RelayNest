-- 无记录继续使用创建时的引用；空记录表示编辑明确清除。
-- 展示 ID 在目标清理后仍保留，活动外键不延长目标保留期。
CREATE TABLE message_reply_overrides (
    message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
    display_reply_id TEXT CHECK (display_reply_id IS NULL OR typeof(display_reply_id) = 'text'),
    live_reply_id TEXT REFERENCES messages(id) ON DELETE SET NULL,
    CHECK (live_reply_id IS NULL OR (display_reply_id IS NOT NULL AND live_reply_id = display_reply_id))
) WITHOUT ROWID;
CREATE INDEX message_reply_overrides_live ON message_reply_overrides(live_reply_id);

CREATE TRIGGER message_reply_overrides_insert BEFORE INSERT ON message_reply_overrides
WHEN NOT EXISTS (
    SELECT 1 FROM messages WHERE id = NEW.message_id AND sender = 'application'
) OR (NEW.display_reply_id IS NOT NULL AND (
    NEW.live_reply_id IS NOT NEW.display_reply_id OR NOT EXISTS (
        SELECT 1 FROM messages AS owner JOIN messages AS target ON target.bot_id = owner.bot_id
        WHERE owner.id = NEW.message_id AND target.id = NEW.live_reply_id
    )
))
BEGIN SELECT RAISE(ABORT, 'invalid current message reference'); END;

CREATE TRIGGER message_reply_overrides_update BEFORE UPDATE ON message_reply_overrides
WHEN NEW.message_id IS NOT OLD.message_id
    OR (NEW.live_reply_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM messages AS owner JOIN messages AS target ON target.bot_id = owner.bot_id
        WHERE owner.id = NEW.message_id AND owner.sender = 'application' AND target.id = NEW.live_reply_id
    ))
    OR (NEW.live_reply_id IS NULL AND NEW.display_reply_id IS NOT NULL AND (
        NEW.display_reply_id IS NOT OLD.display_reply_id OR EXISTS (
            SELECT 1 FROM messages WHERE id = NEW.display_reply_id
        )
    ))
BEGIN SELECT RAISE(ABORT, 'invalid current message reference'); END;
