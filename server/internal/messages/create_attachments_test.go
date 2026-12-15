package messages

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"relaynest/server/internal/bots"
	"relaynest/server/internal/idempotency"
	"relaynest/server/internal/storage"
)

func TestCreateAttachmentsReceipt(t *testing.T) {
	f := setupMessages(t)
	file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
	image := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
	in := CreateRequest{Format: "plain", Attachments: []AttachmentReference{file, image}}
	in.Attachments[0].ID = strings.ToUpper(file.ID)
	first, err := f.r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, f.input().PushTargets)
	if err != nil || first.Delivery != nil || len(first.Pushes) != 1 || !reflect.DeepEqual(first.Attachments, []AttachmentReference{file, image}) || in.Attachments[0].ID != strings.ToUpper(file.ID) {
		t.Fatal("首次绑定及输入隔离", err)
	}
	current := loadEditedMessage(t, f.other, f.a.Bot.ID, first.Message.ID)
	if !reflect.DeepEqual(current.AttachmentRefs, first.Attachments) {
		t.Fatal("当前关联与首版不一致")
	}
	edit := fullEditInput(EditTextButtonsInput{BotID: f.a.Bot.ID, MessageID: first.Message.ID, ExpectedRevision: 1, Format: "plain", Text: "edited"})
	if _, err := f.r.EditIdempotentApplication(messageContext, f.identity, idemKey, edit); err != nil {
		t.Fatal(err)
	}
	execMessages(t, f.other, "DELETE FROM attachments")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.other.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(messageContext, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := New(store)
	before := editSnapshot(t, store)
	in.Attachments[0] = file
	replay, err := r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, nil)
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatal("重启后未恢复首版", err)
	}
	in.Attachments = []AttachmentReference{image, file}
	if _, err := r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, nil); !errors.Is(err, idempotency.ErrConflict) {
		t.Fatal("顺序冲突应先于资源查询", err)
	}
	if !reflect.DeepEqual(before, editSnapshot(t, store)) {
		t.Fatal("重放产生副作用")
	}
}

func TestCreateAttachmentsRollback(t *testing.T) {
	for name, ddl := range map[string]string{
		"link":       `CREATE TRIGGER fault BEFORE INSERT ON message_attachments WHEN NEW.position=1 BEGIN SELECT RAISE(IGNORE);END`,
		"changes":    `CREATE TRIGGER fault BEFORE INSERT ON changes BEGIN SELECT RAISE(IGNORE);END`,
		"push":       `CREATE TRIGGER fault BEFORE INSERT ON push_jobs BEGIN SELECT RAISE(ABORT,'fault');END`,
		"receipt":    `CREATE TRIGGER fault BEFORE INSERT ON idempotency BEGIN SELECT RAISE(IGNORE);END`,
		"lost-link":  `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN DELETE FROM message_attachments;END`,
		"generation": `CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN UPDATE bot_credentials SET generation=generation+1;END`,
		"commit":     `CREATE TABLE parent(id PRIMARY KEY);CREATE TABLE child(id REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN INSERT INTO child VALUES(1);END`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setupMessages(t)
			file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
			image := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
			execMessages(t, f.s, ddl)
			before := editSnapshot(t, f.other)
			in := CreateRequest{Format: "plain", Text: "x", Attachments: []AttachmentReference{image, file}}
			out, err := f.r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, f.input().PushTargets)
			if err == nil || !reflect.DeepEqual(out, Created{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatal("故障未彻底回滚", err)
			}
		})
	}
}

func TestCreateAttachmentsIsolation(t *testing.T) {
	f := setupMessages(t)
	webhook, err := f.b.Authenticate(messageContext, f.a.Bot.ID, bots.WebhookKey, f.a.WebhookKey.Key)
	if err != nil {
		t.Fatal(err)
	}
	file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
	in := CreateRequest{Format: "plain", Attachments: []AttachmentReference{file}}
	foreign := readyEditAttachment(t, f, f.bbot.Bot.ID, editImageID, "image")
	before := editSnapshot(t, f.other)
	bad := CreateRequest{Format: "plain", Attachments: []AttachmentReference{file, file}}
	if _, err := idemAdmin(f, f.a.Bot.ID, idemKey, bad); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		refs []AttachmentReference
		want error
	}{
		{bad.Attachments, ErrInvalid},
		{[]AttachmentReference{foreign}, ErrEditAttachmentUnavailable},
		{[]AttachmentReference{{ID: file.ID, Kind: "image"}}, ErrInvalid},
	} {
		if _, err := f.r.CreateIdempotentApplication(messageContext, webhook, idemKey, CreateRequest{Format: "plain", Attachments: tc.refs}, nil); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
		t.Fatal("无效附件写入")
	}
	execMessages(t, f.s, "UPDATE attachments SET state='missing' WHERE id=?", file.ID)
	if _, err := f.r.CreateIdempotentApplication(messageContext, webhook, idemKey, in, nil); !errors.Is(err, ErrEditAttachmentUnavailable) {
		t.Fatal(err)
	}
	execMessages(t, f.s, "UPDATE attachments SET state='ready' WHERE id=?", file.ID)
	out, err := f.r.CreateIdempotentApplication(messageContext, webhook, idemKey, in, nil)
	if err != nil || !reflect.DeepEqual(out.Attachments, in.Attachments) {
		t.Fatal(err)
	}
}

// 使用另一连接执行带保护条件的清理 SQL，验证两种拿锁顺序。这里不启动清理任务。
func TestCreateAttachmentsCleanupRace(t *testing.T) {
	for _, cleanupFirst := range []bool{true, false} {
		f := setupMessages(t)
		file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
		in := CreateRequest{Format: "plain", Attachments: []AttachmentReference{file}}
		started := make(chan struct{})
		done := make(chan error, 1)
		cleanup := func(tx *sql.Tx) error {
			result, err := tx.Exec("DELETE FROM attachments WHERE id=? AND NOT EXISTS(SELECT 1 FROM message_attachments WHERE attachment_id=?)", file.ID, file.ID)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if (n == 1) != cleanupFirst {
				return errors.New("清理结果与锁顺序不符")
			}
			return nil
		}
		create := func() error {
			_, err := f.r.CreateIdempotentApplication(messageContext, f.identity, idemKey, in, nil)
			return err
		}
		if cleanupFirst {
			err := f.other.Write(messageContext, func(tx *sql.Tx) error {
				if err := cleanup(tx); err != nil {
					return err
				}
				go func() { close(started); done <- create() }()
				<-started
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, ErrEditAttachmentUnavailable) {
				t.Fatal(err)
			}
		} else {
			f.r = NewWithFirstCreate(f.s, func(ctx context.Context, tx *sql.Tx, c Created) error {
				go func() { close(started); done <- f.other.Write(ctx, cleanup) }()
				<-started
				return nil
			})
			if err := create(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		state := editSnapshot(t, f.other)
		want := 1
		if cleanupFirst {
			want = 0
		}
		for _, table := range []string{"attachments", "message_attachments", "messages", "idempotency"} {
			if len(state[table]) != want {
				t.Fatal(table)
			}
		}
	}
}

func TestAdministratorCreateAttachmentsRollback(t *testing.T) {
	for name, ddl := range map[string]string{
		"relation":           `CREATE TRIGGER fault BEFORE INSERT ON message_attachments WHEN NEW.position=1 BEGIN SELECT RAISE(IGNORE);END`,
		"delivery":           `CREATE TRIGGER fault BEFORE INSERT ON deliveries BEGIN SELECT RAISE(IGNORE);END`,
		"partial-protection": `CREATE TRIGGER fault BEFORE INSERT ON delivery_attachments WHEN NEW.attachment_id='` + editFileID + `' BEGIN SELECT RAISE(IGNORE);END`,
		"receipt":            `CREATE TRIGGER fault BEFORE INSERT ON idempotency BEGIN SELECT RAISE(IGNORE);END`,
		"commit":             `CREATE TABLE parent(id PRIMARY KEY);CREATE TABLE child(id REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);CREATE TRIGGER fault AFTER INSERT ON idempotency BEGIN INSERT INTO child VALUES(1);END`,
	} {
		t.Run(name, func(t *testing.T) {
			f := setupMessages(t)
			file := readyEditAttachment(t, f, f.a.Bot.ID, editFileID, "file")
			image := readyEditAttachment(t, f, f.a.Bot.ID, editImageID, "image")
			execMessages(t, f.s, ddl)
			before := editSnapshot(t, f.other)
			out, err := idemAdmin(f, f.a.Bot.ID, idemKey, CreateRequest{Format: "markdown", Text: "正文", Attachments: []AttachmentReference{image, file}})
			if err == nil || !reflect.DeepEqual(out, Created{}) || !reflect.DeepEqual(before, editSnapshot(t, f.other)) {
				t.Fatal("管理员附件事务未完整回滚", err)
			}
		})
	}
}
