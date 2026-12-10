package messages

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"relaynest/server/internal/storage"
	"relaynest/server/migrations"
)

func TestCurrentReplyMigrationPreservesLegacyReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prior.sqlite")
	checks := attachmentOldEleven(t, path, false)
	const (
		present = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		expired = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		reply1  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		reply2  = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") || name < "0012" || name >= "0016" {
			continue
		}
		data, err := fs.ReadFile(migrations.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(string(data)); err != nil {
			t.Fatal(err)
		}
		checks[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		if _, err = tx.Exec(`INSERT INTO schema_migrations VALUES(?,?,?,'old-ledger')`, len(checks), name, checks[name]); err != nil {
			t.Fatal(err)
		}
	}
	if len(checks) != 15 {
		t.Fatalf("旧库迁移数=%d", len(checks))
	}
	for i, row := range []struct {
		id             string
		live, original any
	}{
		{present, nil, nil}, {reply1, present, present}, {reply2, nil, expired},
	} {
		if _, err := tx.Exec(`INSERT INTO messages(id,bot_id,bot_seq,created_change_seq,sender,revision,format,text,
			buttons_json,reply_to_message_id,original_reply_to_message_id,created_at,updated_at)
			VALUES(?,'old-bot',?,?,'application',1,'plain','旧记录','[]',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
			row.id, 8+i, 8+i, row.live, row.original); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := storage.Open(messageContext, storage.Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repository := New(s)
	liveRef := present
	if err = s.Read(messageContext, func(tx *sql.Tx) error {
		for name, checksum := range checks {
			var got, stamp string
			if err := tx.QueryRow(`SELECT checksum,applied_at FROM schema_migrations WHERE name=?`, name).Scan(&got, &stamp); err != nil {
				return err
			}
			if got != checksum || stamp != "old-ledger" {
				t.Fatalf("迁移改写了旧元数据: %s", name)
			}
		}
		for _, row := range []struct {
			id, display string
			live        *string
		}{{reply1, present, &liveRef}, {reply2, expired, nil}} {
			m, err := repository.GetHistoryMessageTx(messageContext, tx, "old-bot", row.id)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(m.CurrentReplyToMessageID(), &row.display) ||
				!reflect.DeepEqual(m.OriginalReplyToMessageID, &row.display) || !reflect.DeepEqual(m.ReplyToMessageID, row.live) {
				t.Fatalf("迁移改变了旧回复: %+v", m)
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM message_reply_overrides`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatal("迁移补造了编辑记录")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
