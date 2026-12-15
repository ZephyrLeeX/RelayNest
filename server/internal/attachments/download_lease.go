package attachments

import (
	"database/sql"
	"strings"
	"sync"
)

// 单进程内所有 Store 和卷句柄共享计数。按不可复用的文件键保护，
// 即使 Bot 级联删除了附件行，孤儿扫描也能看到正在传输的文件。
var downloads = struct {
	sync.Mutex
	refs map[string]int
}{refs: make(map[string]int)}

func readyKey(key string) bool {
	return validFile(key) && strings.HasSuffix(key, ".ready")
}

// 仅在授权写事务内调用。互斥锁不跨数据库操作或文件 I/O。
func holdDownload(key string) func() {
	downloads.Lock()
	downloads.refs[key]++
	downloads.Unlock()
	return func() {
		downloads.Lock()
		defer downloads.Unlock()
		downloads.refs[key]--
		if downloads.refs[key] == 0 {
			delete(downloads.refs, key)
		}
	}
}

// DownloadActiveTx 供清理在同一 SQLite 写事务内复查，出错时必须停止清理。
// 返回 false 后仍须核对其它引用并标 deleting，或确认是无元数据的孤儿，
// 提交成功才可删除文件。不可将检查结果跨事务用于仍可获得授权的文件。
func DownloadActiveTx(tx *sql.Tx, key string) (bool, error) {
	if tx == nil || !readyKey(key) {
		return true, ErrInvalid
	}
	downloads.Lock()
	defer downloads.Unlock()
	return downloads.refs[key] > 0, nil
}
