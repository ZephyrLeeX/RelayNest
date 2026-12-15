package delivery

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// 与 0021 的部分索引严格对应。每次只展开与 now 相等的前缀，较小的
// 整段都已到期。末层还要纳入恰好等于 now 的记录，不能舍入纳秒。
// 每层最多 1000 个合法值（年份前三位、年个位和月、日和小时、分、秒、三组纳秒数字）。
var dueWidths = [...]int{3, 8, 13, 16, 19, 23, 26, 30}

const eligibleStates = "state IN ('pending','retry_wait')"

type duePrefix struct {
	width      int
	prefix, id string
	seq        int64
}

func prefixIndex(width int) (string, string) {
	return fmt.Sprintf("substr(%s,1,%d)", dueTimeSQL, width), fmt.Sprintf(
		" FROM deliveries INDEXED BY deliveries_due_%d WHERE bot_id=?1 AND "+eligibleStates+" AND ", width)
}

// 每次通过索引严格跳过整个前缀，绝不按行 DISTINCT。只读索引中的队首键。
// 非法时间可能破坏前缀基数上界，多读一个用于报错，不能静默截断。
func prefixQuery(width int) string {
	key, from := prefixIndex(width)
	seek := "SELECT " + key + from + key
	order := " AND " + key + "<=?3 ORDER BY " + key + " LIMIT 1"
	head := from + key + "=p ORDER BY enqueue_seq,delivery_id LIMIT 1"
	return `WITH RECURSIVE prefixes(p) AS (
 SELECT (` + seek + ">=?2" + order + `)
 UNION ALL SELECT (` + seek + ">p" + order + `) FROM prefixes WHERE p<?3 LIMIT 1001
) SELECT p,(SELECT enqueue_seq` + head + `),(SELECT delivery_id` + head + `)
 FROM prefixes WHERE p IS NOT NULL`
}

func prefixHeads(ctx context.Context, tx *sql.Tx, botID, start, end string) ([]duePrefix, bool, error) {
	width := len(end)
	rows, err := tx.QueryContext(ctx, prefixQuery(width), botID, start, end)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var heads []duePrefix
	var descend bool
	for rows.Next() {
		h := duePrefix{width: width}
		if err := rows.Scan(&h.prefix, &h.seq, &h.id); err != nil {
			return nil, false, err
		}
		if len(heads) >= 1000 || len(h.prefix) != width {
			return nil, false, ErrUnavailable
		}
		if h.prefix == end && width < len(fixedUTC) {
			descend = true
			continue
		}
		heads = append(heads, h)
	}
	return heads, descend, rows.Err()
}

func indexedDueQuery(ctx context.Context, tx *sql.Tx, botID, now string, limit int) (string, []any, error) {
	var heads []duePrefix
	start := ""
	for _, width := range dueWidths {
		level, descend, err := prefixHeads(ctx, tx, botID, start, now[:width])
		if err != nil {
			return "", nil, err
		}
		heads = append(heads, level...)
		if !descend {
			break
		}
		start = now[:width]
	}
	// 此路径至少有一个状态超过 100 项到期。
	if len(heads) == 0 {
		return "", nil, ErrUnavailable
	}
	// 队首已排在 limit 之后的整段都不可能入选。SQLite 归并至多 100 个
	// 有序流，外层只回表读取最终入选项，避免复制各段未入选的完整快照。
	slices.SortFunc(heads, func(a, b duePrefix) int {
		return cmp.Or(cmp.Compare(a.seq, b.seq), cmp.Compare(a.id, b.id))
	})
	args := []any{botID, now, limit}
	var arms []string
	for _, h := range heads[:min(limit, len(heads))] {
		key, from := prefixIndex(h.width)
		args = append(args, h.prefix)
		arms = append(arms, "SELECT rowid AS rid,enqueue_seq,delivery_id"+from+key+fmt.Sprintf("=?%d", len(args)))
	}
	query := dueColumns + `NOT INDEXED LEFT JOIN interaction_events e ON e.event_id=d.event_id
 WHERE d.bot_id=?1 AND d.state IN ('pending','retry_wait') AND ` + dueTimeSQL + `<=?2
 AND d.rowid IN (SELECT rid FROM (` + strings.Join(arms, " UNION ALL ") + dueOrder + "))" + dueOrder
	return query, args, nil
}
