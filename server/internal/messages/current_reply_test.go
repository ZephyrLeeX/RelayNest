package messages

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/storage"
)

func currentReplyOwned(ctx context.Context, s *storage.Store, r *Repository, identity bots.Identity, in EditCurrentReplyInput) (Edited, error) {
	var candidate Edited
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		candidate, err = r.EditApplicationCurrentReplyTx(ctx, tx, identity, in)
		return err
	}); err != nil {
		return Edited{}, err
	}
	return candidate, nil
}

func TestCurrentReplyReplacesClearsAndPreservesCreation(t *testing.T) {
	f := setupMessages(t)
	original, in := editSeed(t, f)
	replacement, err := f.r.CreateIdempotentApplication(messageContext, f.identity, "11111111-1111-4111-8111-111111111111", request(), nil)
	if err != nil {
		t.Fatal(err)
	}
	const key = "22222222-2222-4222-8222-222222222222"
	create := replyRequest(original.Message.ID)
	posted, err := f.r.CreateIdempotentApplication(messageContext, f.identity, key, create, f.input().PushTargets)
	if err != nil {
		t.Fatal(err)
	}
	in.MessageID = posted.Message.ID
	link := "https://example.test/"
	in.Buttons = [][]Button{{{ID: "new", Label: "链接", URL: &link}}}
	before, unread := editSnapshot(t, f.other), editReadState(t, f)

	id := strings.ToUpper(replacement.Message.ID)
	out, err := currentReplyOwned(messageContext, f.s, f.r, f.identity, EditCurrentReplyInput{in, &id})
	if err != nil {
		t.Fatal(err)
	}
	assertReply := func(m Message, display, live *string, revision int64) {
		t.Helper()
		if !reflect.DeepEqual(m.CurrentReplyToMessageID(), display) || !reflect.DeepEqual(m.ReplyToMessageID, live) ||
			!reflect.DeepEqual(m.OriginalReplyToMessageID, &original.Message.ID) || m.Revision != revision ||
			m.BotSeq != posted.Message.BotSeq || !m.CreatedAt.Equal(posted.Message.CreatedAt) ||
			!reflect.DeepEqual(m.CreatedChangeSeq, posted.Message.CreatedChangeSeq) || m.Text != in.Text {
			t.Fatalf("错误的当前快照: %+v", m)
		}
	}
	assertReply(out.Message, &replacement.Message.ID, &replacement.Message.ID, 2)
	after := editSnapshot(t, f.other)
	for table, rows := range before {
		switch table {
		case "messages", "changes", "sqlite_sequence", "message_reply_overrides":
		default:
			if !reflect.DeepEqual(rows, after[table]) {
				t.Fatalf("编辑改写了 %s", table)
			}
		}
	}
	if len(after["changes"]) != len(before["changes"])+1 || len(after["message_reply_overrides"]) != 1 ||
		!reflect.DeepEqual(unread, editReadState(t, f)) {
		t.Fatal("错误的 changes 或共享已读状态")
	}
	receipt, err := f.r.CreateIdempotentApplication(messageContext, f.identity, key, create, f.input().PushTargets)
	if err != nil || !reflect.DeepEqual(receipt, posted) {
		t.Fatalf("创建回执改变: %v", err)
	}

	execMessages(t, f.other, `DELETE FROM messages WHERE id=?`, replacement.Message.ID)
	load := func(s *storage.Store) Message {
		t.Helper()
		var m Message
		if err := s.Read(messageContext, func(tx *sql.Tx) error {
			var err error
			m, err = f.r.GetHistoryMessageTx(messageContext, tx, in.BotID, in.MessageID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	assertReply(load(f.other), &replacement.Message.ID, nil, 2)

	// 原有调用者默认保留当前回复，不能隐式恢复原回复或清除已过期的展示 ID。
	in.ExpectedRevision = 2
	in.Buttons = nil
	out, err = editOwned(messageContext, f.s, f.r, f.identity, in)
	if err != nil {
		t.Fatal(err)
	}
	assertReply(out.Message, &replacement.Message.ID, nil, 3)
	in.ExpectedRevision = 3
	out, err = currentReplyOwned(messageContext, f.s, f.r, f.identity, EditCurrentReplyInput{EditTextButtonsInput: in})
	if err != nil {
		t.Fatal(err)
	}
	assertReply(out.Message, nil, nil, 4)
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open(messageContext, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	assertReply(load(reopened), nil, nil, 4)
}

func TestCurrentReplyInvalidReferencesAndCAS(t *testing.T) {
	f := setupMessages(t)
	_, in := editSeed(t, f)
	foreignIn := f.input()
	foreignIn.BotID = f.bbot.Bot.ID
	foreign, err := adminWrite(f, foreignIn)
	if err != nil {
		t.Fatal(err)
	}
	local, err := adminWrite(f, f.input())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, reply string
		revision    int64
		want        error
	}{
		{"malformed", "", 1, ErrInvalid},
		{"foreign", foreign.Message.ID, 1, ErrReplyUnavailable},
		{"missing", "99999999-9999-4999-8999-999999999999", 1, ErrReplyUnavailable},
		{"stale", local.Message.ID, 2, ErrRevisionConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in.ExpectedRevision = tc.revision
			before := editSnapshot(t, f.other)
			out, err := currentReplyOwned(messageContext, f.s, f.r, f.identity, EditCurrentReplyInput{in, &tc.reply})
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(out, Edited{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatalf("拒绝请求产生了副作用: %v", err)
			}
		})
	}

	in.ExpectedRevision = 1
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, s := range []*storage.Store{f.s, f.other} {
		go func() {
			<-start
			_, err := currentReplyOwned(messageContext, s, New(s), f.identity, EditCurrentReplyInput{in, &local.Message.ID})
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrRevisionConflict) {
		t.Fatalf("同 revision 应恰有一次写入: %v / %v", first, second)
	}
	if err := f.other.Read(messageContext, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM changes WHERE entity_id=? AND revision=2`, in.MessageID).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			t.Fatalf("CAS changes=%d", n)
		}
		m, err := f.r.GetHistoryMessageTx(messageContext, tx, in.BotID, in.MessageID)
		if err == nil && (m.Revision != 2 || !reflect.DeepEqual(m.CurrentReplyToMessageID(), &local.Message.ID)) {
			t.Fatalf("CAS 当前快照错误: %+v", m)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCurrentReplyRollback(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"sql-ignore", `CREATE TRIGGER reply_fault BEFORE INSERT ON message_reply_overrides BEGIN SELECT RAISE(IGNORE); END`},
		{"changes-mutation", `CREATE TRIGGER reply_fault AFTER INSERT ON changes BEGIN UPDATE message_reply_overrides SET display_reply_id=NULL, live_reply_id=NULL WHERE message_id=NEW.entity_id; END`},
		{"final-authorization", `CREATE TRIGGER reply_fault AFTER INSERT ON message_reply_overrides BEGIN UPDATE bot_credentials SET generation=generation+1; END`},
		{"commit", `CREATE TABLE reply_fault_parent(id PRIMARY KEY); CREATE TABLE reply_fault_child(id REFERENCES reply_fault_parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER reply_fault AFTER INSERT ON message_reply_overrides BEGIN INSERT INTO reply_fault_child VALUES(1); END`},
		{"cancel", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupMessages(t)
			_, in := editSeed(t, f)
			target, err := adminWrite(f, f.input())
			if err != nil {
				t.Fatal(err)
			}
			if tc.sql != "" {
				execMessages(t, f.s, tc.sql)
			}
			before := editSnapshot(t, f.other)
			ctx, cancel := context.WithCancel(messageContext)
			defer cancel()
			candidateReady := false
			err = f.s.Write(ctx, func(tx *sql.Tx) error {
				_, err := f.r.EditApplicationCurrentReplyTx(ctx, tx, f.identity, EditCurrentReplyInput{in, &target.Message.ID})
				candidateReady = err == nil
				if tc.name == "cancel" {
					cancel()
				}
				return err
			})
			if err == nil || candidateReady != (tc.name == "cancel" || tc.name == "commit") ||
				!reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatalf("故障未正确回滚: candidate=%v err=%v", candidateReady, err)
			}
		})
	}
}
