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
