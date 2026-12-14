-- 普通投递只保护创建快照中的附件。回调仍由 interaction_attachments 独立保护。
CREATE TABLE delivery_attachments (
    event_id TEXT NOT NULL REFERENCES deliveries(event_id) ON DELETE CASCADE,
    attachment_id TEXT NOT NULL REFERENCES attachments(id),
    PRIMARY KEY(event_id,attachment_id)
) WITHOUT ROWID;
CREATE INDEX delivery_attachments_attachment ON delivery_attachments(attachment_id);

-- 回填与新投递共用同一解析规则。兼容历史省略数组，损坏的数组必须使整笔写入失败，
-- 不允许过滤坏项后仅保护部分附件。顺序和类型仍以原快照为准。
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
WHERE json_extract(d.payload_json,'$.type')='message.created';

CREATE TRIGGER delivery_attachment_validate BEFORE INSERT ON delivery_attachments
WHEN NOT EXISTS (
    SELECT 1 FROM delivery_snapshot_attachments s JOIN attachments a ON a.id=s.attachment_id
    WHERE s.event_id=NEW.event_id AND s.attachment_id=NEW.attachment_id
        AND a.bot_id=s.bot_id AND a.kind=s.kind AND a.state='ready'
)
BEGIN SELECT RAISE(ABORT, 'invalid delivery attachment'); END;

INSERT INTO delivery_attachments SELECT event_id,attachment_id FROM delivery_snapshot_attachments;

CREATE TRIGGER delivery_attachment_capture AFTER INSERT ON deliveries
WHEN json_extract(NEW.payload_json,'$.type')='message.created'
BEGIN
    INSERT INTO delivery_attachments
    SELECT event_id,attachment_id FROM delivery_snapshot_attachments WHERE event_id=NEW.event_id;
END;

-- 四种未完成状态都保留引用。删除投递（含整 Bot 级联）时父行已不存在，允许同步释放。
CREATE TRIGGER delivery_attachment_immutable BEFORE UPDATE ON delivery_attachments
BEGIN SELECT RAISE(ABORT, 'immutable delivery attachment'); END;
CREATE TRIGGER delivery_attachment_protected BEFORE DELETE ON delivery_attachments
WHEN EXISTS (SELECT 1 FROM deliveries WHERE event_id=OLD.event_id)
BEGIN SELECT RAISE(ABORT, 'protected delivery attachment'); END;

-- 允许核对文件时标记 missing，但清理不得在保护期内先行标记 deleting。
CREATE TRIGGER delivery_attachment_owner BEFORE UPDATE OF bot_id,kind,state ON attachments
WHEN (NEW.bot_id IS NOT OLD.bot_id OR NEW.kind IS NOT OLD.kind OR NEW.state IN ('deleting','staging'))
    AND EXISTS (SELECT 1 FROM delivery_attachments WHERE attachment_id=OLD.id)
BEGIN SELECT RAISE(ABORT, 'protected delivery attachment'); END;
