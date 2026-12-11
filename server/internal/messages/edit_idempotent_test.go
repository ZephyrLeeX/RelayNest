package messages

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/storage"
)

const (
	editImageID   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	editFileID    = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	editOtherID   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	editSecondKey = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
)

func readyEditAttachment(t *testing.T, f *fixture, botID, id, kind string) AttachmentReference {
	t.Helper()
	// 只构造 ready 的元数据。真实上传入口与卷在 HTTP 组合验收覆盖。
	execMessages(t, f.s, `INSERT INTO attachments(id,bot_id,kind,filename,media_type,storage_key,state,size,sha256,created_at)
		VALUES(?,?,?,'fixture-name','application/octet-stream',?,'ready',3,zeroblob(32),'2026-01-01T00:00:00Z')`,
		id, botID, kind, id+".ready")
	return AttachmentReference{ID: id, Kind: kind}
}

func fullEditInput(in EditTextButtonsInput, refs ...AttachmentReference) EditApplicationInput {
	return EditApplicationInput{EditCurrentReplyInput: EditCurrentReplyInput{EditTextButtonsInput: in}, Attachments: refs}
}

func loadEditedMessage(t *testing.T, store *storage.Store, botID, id string) Message {
	t.Helper()
	var out Message
	if err := store.Read(messageContext, func(tx *sql.Tx) error {
		var err error
		out, err = New(store).GetHistoryMessageTx(messageContext, tx, botID, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEditIdempotentReplacementAndStableReceipt(t *testing.T) {
	f := setupMessages(t)
	original, _ := editSeed(t, f)
	targetRequest := replyRequest(original.Message.ID)
	created, err := f.r.CreateIdempotentApplication(messageContext, f.identity, editSecondKey, targetRequest, f.input().PushTargets)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := adminWrite(f, f.input())
	if err != nil {
		t.Fatal(err)
	}
	image := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
	file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
	attachmentRefLink(t, f, created.Message.ID, image.ID, image.Kind, 9)
	attachmentRefLink(t, f, original.Message.ID, file.ID, file.Kind, 0)
	before, unread := editSnapshot(t, f.other), editReadState(t, f)
	in := fullEditInput(EditTextButtonsInput{BotID: f.a.Bot.ID, MessageID: strings.ToUpper(created.Message.ID),
		ExpectedRevision: 1, Format: "markdown"}, file, image)
	in.Attachments[0].ID = strings.ToUpper(file.ID)
	reply := strings.ToUpper(replacement.Message.ID)
	in.ReplyToMessageID = &reply

	// 与创建使用同一个 UUID，操作类别不共享幂等记录。
	first, err := f.r.EditIdempotentApplication(messageContext, f.identity, strings.ToUpper(editSecondKey), in)
	if err != nil {
		t.Fatal(err)
	}
	m := first.Message
	if m.Revision != 2 || m.Text != "" || string(m.ButtonsJSON) != "[]" ||
		!reflect.DeepEqual(m.AttachmentRefs, []AttachmentReference{file, image}) ||
		!reflect.DeepEqual(m.CurrentReplyToMessageID(), &replacement.Message.ID) ||
		!reflect.DeepEqual(m.OriginalReplyToMessageID, &original.Message.ID) ||
		m.BotSeq != created.Message.BotSeq || !m.CreatedAt.Equal(created.Message.CreatedAt) ||
		!reflect.DeepEqual(m.CreatedChangeSeq, created.Message.CreatedChangeSeq) {
		t.Fatalf("编辑未按有效载荷完整替换: %+v", m)
	}
	if got := loadEditedMessage(t, f.other, m.BotID, m.ID); !reflect.DeepEqual(got, m) {
		t.Fatalf("读取当前消息与提交回执不一致: %+v", got)
	}
	after := editSnapshot(t, f.other)
	for table, rows := range before {
		switch table {
		case "messages", "message_attachments", "message_reply_overrides", "idempotency", "changes", "sqlite_sequence":
		default:
			if !reflect.DeepEqual(rows, after[table]) {
				t.Fatalf("编辑改写了 %s", table)
			}
		}
	}
	if len(after["changes"]) != len(before["changes"])+1 ||
		len(after["idempotency"]) != len(before["idempotency"])+1 ||
		!reflect.DeepEqual(unread, editReadState(t, f)) {
		t.Fatal("变更数、回执数或共享已读语义不符")
	}

	normalized := in
	normalized.MessageID = created.Message.ID
	normalized.ReplyToMessageID = &replacement.Message.ID
	normalized.Attachments = []AttachmentReference{file, image}
	normalized.Buttons = [][]Button{}
	replay, err := New(f.other).EditIdempotentApplication(messageContext, f.identity, editSecondKey, normalized)
	if err != nil || !reflect.DeepEqual(replay, first) || !reflect.DeepEqual(after, editSnapshot(t, f.other)) {
		t.Fatalf("等价归一或精确重放失败: %v", err)
	}
	for _, variant := range []struct {
		name string
		edit func(*EditApplicationInput)
	}{
		{"revision", func(v *EditApplicationInput) { v.ExpectedRevision++ }},
		{"target", func(v *EditApplicationInput) { v.MessageID = original.Message.ID }},
		{"text", func(v *EditApplicationInput) { v.Text = " " }},
		{"format", func(v *EditApplicationInput) { v.Format = "plain" }},
		{"attachments", func(v *EditApplicationInput) { v.Attachments = []AttachmentReference{image, file} }},
		{"reply", func(v *EditApplicationInput) { v.ReplyToMessageID = nil }},
		{"buttons", func(v *EditApplicationInput) {
			link := "https://example.test"
			v.Buttons = [][]Button{{{ID: "new", Label: "链接", URL: &link}}}
		}},
	} {
		t.Run(variant.name, func(t *testing.T) {
			changed := normalized
			variant.edit(&changed)
			got, err := f.r.EditIdempotentApplication(messageContext, f.identity, editSecondKey, changed)
			if !errors.Is(err, idempotency.ErrConflict) || !reflect.DeepEqual(got, Edited{}) ||
				!reflect.DeepEqual(after, editSnapshot(t, f.other)) {
				t.Fatalf("不同有效载荷未冲突: %+v %v", got, err)
			}
		})
	}

	clear := fullEditInput(in.EditTextButtonsInput)
	clear.Text, clear.ExpectedRevision = "清除当前关系", 2
	cleared, err := f.r.EditIdempotentApplication(messageContext, f.identity, idemKey, clear)
	if err != nil || cleared.Message.Revision != 3 || len(cleared.Message.AttachmentRefs) != 0 ||
		cleared.Message.CurrentReplyToMessageID() != nil || !reflect.DeepEqual(cleared.Message.OriginalReplyToMessageID, &original.Message.ID) {
		t.Fatalf("省略附件和回复后的清除失败: %+v %v", cleared, err)
	}
	if got := loadEditedMessage(t, f.s, m.BotID, original.Message.ID); !reflect.DeepEqual(got.AttachmentRefs, []AttachmentReference{file}) {
		t.Fatalf("共享附件在其他消息中的关系被改写: %+v", got)
	}
	// 当前版本清除后单独删除旧附件元数据和旧回复目标，历史成功回执仍可重放。
	execMessages(t, f.s, "DELETE FROM attachments WHERE id=?", image.ID)
	execMessages(t, f.s, "DELETE FROM messages WHERE id=?", replacement.Message.ID)
	beforeRestart := editSnapshot(t, f.other)
	reopened, err := storage.Open(messageContext, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	replay, err = New(reopened).EditIdempotentApplication(messageContext, f.identity, editSecondKey, normalized)
	if err != nil || !reflect.DeepEqual(replay, first) || !reflect.DeepEqual(beforeRestart, editSnapshot(t, reopened)) {
		t.Fatalf("重开或目标清理后未恢复原回执: %+v %v", replay, err)
	}
	clear.Attachments = []AttachmentReference{}
	if replay, err := New(reopened).EditIdempotentApplication(messageContext, f.identity, idemKey, clear); err != nil || !reflect.DeepEqual(replay, cleared) {
		t.Fatalf("空数组和省略没有归一: %+v %v", replay, err)
	}
	sameCreation, err := f.r.CreateIdempotentApplication(messageContext, f.identity, editSecondKey, targetRequest, f.input().PushTargets)
	if err != nil || !reflect.DeepEqual(sameCreation, created) {
		t.Fatalf("旧创建回执改变: %v", err)
	}
}

func TestEditIdempotentReferenceAndAuthorizationBoundaries(t *testing.T) {
	f := setupMessages(t)
	_, in := editSeed(t, f)
	image := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
	foreign := readyEditAttachment(t, f, f.bbot.Bot.ID, editOtherID, "file")
	attachmentRefSeed(t, f, editFileID, f.a.Bot.ID, "file")
	nonEditable, err := adminWrite(f, f.input())
	if err != nil {
		t.Fatal(err)
	}
	foreignApp, err := f.b.Authenticate(messageContext, f.bbot.Bot.ID, bots.APIToken, f.bbot.APIToken.Token)
	if err != nil {
		t.Fatal(err)
	}
	foreignMsg, err := f.r.CreateApplication(messageContext, foreignApp, TextInput{BotID: f.bbot.Bot.ID, Format: "plain", Text: "foreign"})
	if err != nil {
		t.Fatal(err)
	}
	webhook, err := f.b.Authenticate(messageContext, f.a.Bot.ID, bots.WebhookKey, f.a.WebhookKey.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want error
		mod  func(*EditApplicationInput, *bots.Identity)
	}{
		{"foreign-attachment", ErrEditAttachmentUnavailable, func(i *EditApplicationInput, _ *bots.Identity) { i.Attachments = []AttachmentReference{foreign} }},
		{"missing-attachment", ErrEditAttachmentUnavailable, func(i *EditApplicationInput, _ *bots.Identity) {
			i.Attachments = []AttachmentReference{{ID: editSecondKey, Kind: "file"}}
		}},
		{"non-ready", ErrEditAttachmentUnavailable, func(i *EditApplicationInput, _ *bots.Identity) {
			i.Attachments = []AttachmentReference{{ID: editFileID, Kind: "file"}}
		}},
		{"kind", ErrInvalid, func(i *EditApplicationInput, _ *bots.Identity) { i.Attachments[0].Kind = "file" }},
		{"duplicate", ErrInvalid, func(i *EditApplicationInput, _ *bots.Identity) {
			i.Attachments = append(i.Attachments, AttachmentReference{ID: strings.ToUpper(image.ID), Kind: image.Kind})
		}},
		{"invalid-id", ErrInvalid, func(i *EditApplicationInput, _ *bots.Identity) { i.Attachments[0].ID = "invalid" }},
		{"limit", ErrInvalid, func(i *EditApplicationInput, _ *bots.Identity) { i.Attachments = make([]AttachmentReference, 11) }},
		{"no-content", ErrInvalid, func(i *EditApplicationInput, _ *bots.Identity) { i.Attachments, i.Text = nil, "" }},
		{"administrator-message", ErrHistoryNotFound, func(i *EditApplicationInput, _ *bots.Identity) { i.MessageID = nonEditable.Message.ID }},
		{"cross-bot", ErrHistoryNotFound, func(i *EditApplicationInput, _ *bots.Identity) { i.MessageID = foreignMsg.Message.ID }},
		{"cross-reply", ErrReplyUnavailable, func(i *EditApplicationInput, _ *bots.Identity) { i.ReplyToMessageID = &foreignMsg.Message.ID }},
		{"stale-revision", ErrRevisionConflict, func(i *EditApplicationInput, _ *bots.Identity) { i.ExpectedRevision++ }},
		{"webhook", bots.ErrForbidden, func(_ *EditApplicationInput, id *bots.Identity) { *id = webhook }},
		{"administrator-identity", bots.ErrForbidden, func(_ *EditApplicationInput, id *bots.Identity) { *id = bots.Identity{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			full, identity := fullEditInput(in, image), f.identity
			tc.mod(&full, &identity)
			before := editSnapshot(t, f.other)
			got, err := f.r.EditIdempotentApplication(messageContext, identity, editSecondKey, full)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(got, Edited{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatalf("%s did not fail without side effects: %+v, %v", tc.name, got, err)
			}
		})
	}
}

func TestEditIdempotentReplayFencesAndTombstone(t *testing.T) {
	f := setupMessages(t)
	_, raw := editSeed(t, f)
	payload := " 业务参数 \n"
	raw.Buttons = [][]Button{{{ID: "callback", Label: "回调", CallbackData: &payload}}}
	in := fullEditInput(raw)
	first, err := f.r.EditIdempotentApplication(messageContext, f.identity, editSecondKey, in)
	if err != nil {
		t.Fatal(err)
	}
	issued, _, err := f.b.RotateAPIToken(messageContext, f.a.Bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := f.b.Authenticate(messageContext, f.a.Bot.ID, bots.APIToken, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.r.EditIdempotentApplication(messageContext, f.identity, editSecondKey, in); !errors.Is(err, bots.ErrUnauthorized) || !reflect.DeepEqual(got, Edited{}) {
		t.Fatalf("旧凭据重放结果: %+v %v", got, err)
	}
	if got, err := f.r.EditIdempotentApplication(messageContext, identity, editSecondKey, in); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("新凭据未恢复回执: %+v %v", got, err)
	}
	execMessages(t, f.s, "UPDATE bots SET can_receive=0 WHERE id=?", in.BotID)
	if got, err := f.r.EditIdempotentApplication(messageContext, identity, editSecondKey, in); !errors.Is(err, bots.ErrForbidden) || !reflect.DeepEqual(got, Edited{}) {
		t.Fatalf("已失去 callback 权限却回放了结果: %+v %v", got, err)
	}
	execMessages(t, f.s, "UPDATE bots SET can_receive=1 WHERE id=?", in.BotID)

	// 只构造未来保留任务调用已有墓碑原语的效果。
	if err := f.s.Write(messageContext, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM messages WHERE id=?", in.MessageID); err != nil {
			return err
		}
		return idempotency.TombstoneTx(messageContext, tx, idempotency.Scope{Identity: "bot:" + in.BotID,
			Operation: editBotMessageOperation, Key: editSecondKey}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	before := editSnapshot(t, f.other)
	if got, err := f.r.EditIdempotentApplication(messageContext, identity, editSecondKey, in); !errors.Is(err, idempotency.ErrExpired) ||
		!reflect.DeepEqual(got, Edited{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
		t.Fatalf("有效凭据未命中墓碑或复活资源: %+v %v", got, err)
	}
}

func TestEditIdempotentFaultsRollbackAllState(t *testing.T) {
	faults := []struct {
		name string
		ddl  string
		want error
	}{
		{"attachment-insert", `CREATE TRIGGER full_edit_fail BEFORE INSERT ON message_attachments BEGIN SELECT RAISE(ABORT,'test'); END`, nil},
		{"attachment-delete", `CREATE TRIGGER full_edit_fail BEFORE DELETE ON message_attachments BEGIN SELECT RAISE(IGNORE); END`, ErrAffectedRows},
		{"changes", `CREATE TRIGGER full_edit_fail BEFORE INSERT ON changes BEGIN SELECT RAISE(IGNORE); END`, ErrAffectedRows},
		{"receipt-insert", `CREATE TRIGGER full_edit_fail BEFORE INSERT ON idempotency BEGIN SELECT RAISE(ABORT,'test'); END`, nil},
		{"receipt-corrupted", `CREATE TRIGGER full_edit_fail AFTER INSERT ON idempotency
			BEGIN UPDATE idempotency SET result_json='{}' WHERE identity=NEW.identity AND operation=NEW.operation AND key=NEW.key; END`, ErrAffectedRows},
		{"receipt-changes-deleted", `CREATE TRIGGER full_edit_fail AFTER INSERT ON idempotency
			BEGIN DELETE FROM changes WHERE entity_id=NEW.message_id AND revision=2 AND type='message.upsert'; END`, ErrAffectedRows},
		{"receipt-credentials", `CREATE TRIGGER full_edit_fail AFTER INSERT ON idempotency
			BEGIN UPDATE bot_credentials SET generation=generation+1 WHERE bot_id=(SELECT bot_id FROM messages WHERE id=NEW.message_id); END`, bots.ErrUnauthorized},
		{"receipt-attachment-no-longer-ready", `CREATE TRIGGER full_edit_fail AFTER INSERT ON idempotency
			BEGIN UPDATE attachments SET state='missing' WHERE id IN (SELECT attachment_id FROM message_attachments WHERE message_id=NEW.message_id); END`, ErrEditAttachmentUnavailable},
		{"commit", `CREATE TABLE full_edit_parent(id PRIMARY KEY);
			CREATE TABLE full_edit_child(id REFERENCES full_edit_parent(id) DEFERRABLE INITIALLY DEFERRED);
			CREATE TRIGGER full_edit_fail AFTER INSERT ON idempotency BEGIN INSERT INTO full_edit_child VALUES(1); END`, nil},
	}
	for _, tc := range faults {
		t.Run(tc.name, func(t *testing.T) {
			f := setupMessages(t)
			_, in := editSeed(t, f)
			old := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
			replacement := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
			attachmentRefLink(t, f, in.MessageID, old.ID, old.Kind, 0)
			full := fullEditInput(in, replacement)
			execMessages(t, f.s, tc.ddl)
			before := editSnapshot(t, f.other)
			if tc.name == "commit" {
				staged := false
				err := f.s.Write(messageContext, func(tx *sql.Tx) error {
					candidate, err := f.r.EditIdempotentApplicationTx(messageContext, tx, f.identity, editSecondKey, full)
					if err != nil {
						return err
					}
					var child, receipts int
					if err := tx.QueryRow("SELECT (SELECT count(*) FROM full_edit_child),(SELECT count(*) FROM idempotency WHERE operation=?)",
						editBotMessageOperation).Scan(&child, &receipts); err != nil {
						return err
					}
					staged = candidate.Message.Revision == 2 && child == 1 && receipts == 1 &&
						reflect.DeepEqual(candidate.Message.AttachmentRefs, []AttachmentReference{replacement})
					return nil
				})
				if !staged || err == nil || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
					t.Fatalf("未命中真实 COMMIT 失败：staged=%v err=%v", staged, err)
				}
			}
			out, err := f.r.EditIdempotentApplication(messageContext, f.identity, editSecondKey, full)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || !reflect.DeepEqual(out, Edited{}) ||
				!reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatalf("故障未完整回滚：%+v, %v", out, err)
			}
			execMessages(t, f.s, "DROP TRIGGER full_edit_fail")
			retry, err := f.r.EditIdempotentApplication(messageContext, f.identity, editSecondKey, full)
			if err != nil || retry.Message.Revision != 2 || !reflect.DeepEqual(retry.Message.AttachmentRefs, []AttachmentReference{replacement}) {
				t.Fatalf("回滚后原键无法正常编辑: %+v %v", retry, err)
			}
		})
	}
}

func TestEditIdempotentCancellationAfterCandidate(t *testing.T) {
	f := setupMessages(t)
	_, in := editSeed(t, f)
	ref := readyEditAttachment(t, f, in.BotID, editFileID, "file")
	full := fullEditInput(in, ref)
	before := editSnapshot(t, f.other)
	ctx, cancel := context.WithCancel(messageContext)
	defer cancel()
	staged := false
	err := f.s.Write(ctx, func(tx *sql.Tx) error {
		out, err := f.r.EditIdempotentApplicationTx(ctx, tx, f.identity, editSecondKey, full)
		if err != nil {
			return err
		}
		staged = out.Message.Revision == 2
		cancel()
		return ctx.Err()
	})
	if !staged || !errors.Is(err, context.Canceled) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
		t.Fatalf("取消后的候选未回滚: staged=%v err=%v", staged, err)
	}
}

func TestEditIdempotentTwoStoresCASCompetition(t *testing.T) {
	for _, sameKey := range []bool{false, true} {
		name := "different-keys"
		if sameKey {
			name = "same-key"
		}
		t.Run(name, func(t *testing.T) {
			f := setupMessages(t)
			_, in := editSeed(t, f)
			ref := readyEditAttachment(t, f, in.BotID, editFileID, "file")
			before := editSnapshot(t, f.other)
			full := fullEditInput(in, ref)
			keys := []string{idemKey, editSecondKey}
			if sameKey {
				keys[1] = keys[0]
			}
			type result struct {
				out Edited
				err error
			}
			start, results := make(chan struct{}), make(chan result, 2)
			for i, repo := range []*Repository{f.r, New(f.other)} {
				go func() {
					<-start
					out, err := repo.EditIdempotentApplication(messageContext, f.identity, keys[i], full)
					results <- result{out, err}
				}()
			}
			close(start)
			a, b := <-results, <-results
			if a.err != nil {
				a, b = b, a
			}
			if a.err != nil || a.out.Message.Revision != 2 || !reflect.DeepEqual(a.out.Message.AttachmentRefs, []AttachmentReference{ref}) {
				t.Fatalf("竞争中没有一个有效编辑: %+v %v", a.out, a.err)
			}
			if sameKey {
				if b.err != nil || !reflect.DeepEqual(a.out, b.out) {
					t.Fatalf("同键竞争未重放同一个结果: %+v %v", b.out, b.err)
				}
			} else if !errors.Is(b.err, ErrRevisionConflict) || !reflect.DeepEqual(b.out, Edited{}) {
				t.Fatalf("不同键竞争未得到 CAS 冲突: %+v %v", b.out, b.err)
			}
			after := editSnapshot(t, f.other)
			if len(after["changes"]) != len(before["changes"])+1 || len(after["idempotency"]) != len(before["idempotency"])+1 {
				t.Fatal("两个 Store 消耗了多个编辑提交")
			}
		})
	}
}
