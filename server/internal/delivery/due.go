package delivery

import (
	"context"
	"database/sql"
	"strings"
)

// 与 0019 索引保持一致。旧 RFC3339Nano 省略尾零及整秒小数，补齐九位后再比较。
const dueTimeSQL = "substr(next_attempt_at,1,19)||'.'||substr(" +
	"CASE WHEN substr(next_attempt_at,20,1)='.' THEN substr(next_attempt_at,21,length(next_attempt_at)-21) ELSE '' END" +
	"|| '000000000',1,9)||'Z'"

// 左连接保留缺失交互记录的坏行，防止跳过队首。两个状态独立走索引，再按共同入队序归并。
const dueColumns = `SELECT d.delivery_id,d.event_id,d.payload_json,d.state_version,d.attempt,d.retry_generation,d.enqueue_seq,d.next_attempt_at,d.state,
        e.bot_id,e.message_id,e.message_revision,e.button_id,e.callback_data,e.administrator_id,e.device_id,e.created_at
        FROM deliveries d INDEXED BY `
const dueFilter = ` LEFT JOIN interaction_events e ON e.event_id=d.event_id
        WHERE d.bot_id=?1 AND ` + dueTimeSQL + ` <= ?2 AND d.state=`
const fifoArm = dueColumns + "deliveries_pending" + dueFilter
const sparseArm = dueColumns + "deliveries_due" + dueFilter
const dueOrder = " ORDER BY enqueue_seq,delivery_id LIMIT ?3"
const pendingQuery = fifoArm + "'pending'" + dueOrder

// 就绪积压时 FIFO 只需读取队首。仅少量到期时改走时间范围索引，
// 避免每次空轮询都遍历未来队列。按第一个与第 101 个索引项区分空队、稀疏和积压。
const dueRange = `SELECT 1 FROM deliveries INDEXED BY deliveries_due
 WHERE bot_id=?1 AND state=?2 AND ` + dueTimeSQL + `<=?3`
const dueProbe = `SELECT CASE WHEN NOT EXISTS(` + dueRange + `) THEN 0
 WHEN EXISTS(` + dueRange + ` LIMIT 1 OFFSET 100) THEN 2 ELSE 1 END`

func dueQuery(ctx context.Context, tx *sql.Tx, botID, now string) (string, error) {
	var arms []string
	for _, state := range []string{"pending", "retry_wait"} {
		var density int
		if err := tx.QueryRowContext(ctx, dueProbe, botID, state, now).Scan(&density); err != nil {
			return "", err
		}
		if density == 0 {
			continue
		}
		arm := fifoArm
		if density == 1 {
			arm = sparseArm
		}
		arms = append(arms, arm+"'"+state+"'")
	}
	if len(arms) == 0 {
		return "", nil
	}
	return strings.Join(arms, " UNION ALL ") + dueOrder, nil
}
