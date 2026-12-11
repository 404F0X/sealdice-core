//nolint:testpackage
package dice

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	ds "github.com/sealdice/dicescript"
	"go.uber.org/zap"
)

func newClueTestStore(t *testing.T, directory string) *clueStore {
	t.Helper()
	d := &Dice{Logger: zap.NewNop().Sugar()}
	d.BaseConfig.DataDir = directory
	ext := &ExtInfo{Name: "core", dice: d}
	t.Cleanup(func() { closeClueTestStorage(t, ext) })
	return &clueStore{ext: ext}
}

func closeClueTestStorage(t *testing.T, ext *ExtInfo) {
	t.Helper()
	wasOpen := ext.init
	if err := ext.StorageClose(); err != nil {
		t.Errorf("close clue storage: %v", err)
	}
	if wasOpen {
		// BuntDB Close releases the file immediately; its background manager
		// observes the closed flag on its next one-second tick.
		time.Sleep(time.Second + 20*time.Millisecond)
	}
}

func TestClueConcurrentAppendsKeepEveryRecord(t *testing.T) {
	store := newClueTestStore(t, t.TempDir())
	const count = 32
	var group sync.WaitGroup
	errors := make(chan error, count)
	for index := range count {
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := store.append("QQ-Group:1", clueRecord{Text: fmt.Sprintf("线索%d", index)})
			if err != nil {
				errors <- err
			}
		}()
	}
	group.Wait()
	close(errors)
	for err := range errors {
		t.Errorf("append clue: %v", err)
	}
	records, err := store.load("QQ-Group:1")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, record := range records {
		seen[record.Text] = true
	}
	if len(records) != count || len(seen) != count {
		t.Fatalf("stored %d records / %d distinct, want %d", len(records), len(seen), count)
	}
}

func TestClueGroupsRemainIsolatedAfterStorageReopen(t *testing.T) {
	directory := t.TempDir()
	store := newClueTestStore(t, directory)
	for _, id := range []string{"QQ-Group:1", "QQ-Group:2"} {
		_, err := store.append(id, clueRecord{
			Text: id + "\n  second line", RecorderID: "QQ:10", RecorderName: "Alice", RecordedAt: 1700000000,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ext.StorageClose(); err != nil {
		t.Fatal(err)
	}
	reopened := newClueTestStore(t, directory)
	for _, id := range []string{"QQ-Group:1", "QQ-Group:2"} {
		records, err := reopened.load(id)
		if err != nil || len(records) != 1 {
			t.Fatalf("load %s: records=%#v, err=%v", id, records, err)
		}
		if records[0].Text != id+"\n  second line" || records[0].RecorderID != "QQ:10" ||
			records[0].RecorderName != "Alice" || records[0].RecordedAt != 1700000000 {
			t.Fatalf("record did not survive unchanged: %#v", records[0])
		}
	}
}

type clueForwardSpy struct {
	*mockPlatformAdapter
	ok    bool
	calls int
	nodes []forwardNode
}

func (spy *clueForwardSpy) SendGroupForwardMsg(_ *MsgContext, _ string, nodes []forwardNode) bool {
	spy.calls++
	spy.nodes = nodes
	return spy.ok
}

func (*clueForwardSpy) SendPrivateForwardMsg(_ *MsgContext, _ string, _ []forwardNode) bool {
	return false
}

func TestClueCommandStoresOriginalBodyAndListsForward(t *testing.T) {
	d, endpoint, adapter, _ := newExecuteNewTestDice(t)
	ext := &ExtInfo{Name: "core", dice: d}
	t.Cleanup(func() { closeClueTestStorage(t, ext) })
	command := newClueCommand(ext)
	spy := &clueForwardSpy{mockPlatformAdapter: adapter, ok: true}
	endpoint.Adapter = spy
	endpoint.UserID = "QQ:10010"
	ctx := &MsgContext{
		Dice: d, EndPoint: endpoint, Session: d.ImSession,
		Group:  &GroupInfo{GroupID: "QQ-Group:100"},
		Player: &GroupPlayerInfo{Name: "Alice", UserID: "QQ:10", ValueMapTemp: &ds.ValueMap{}},
	}
	msg := &Message{Platform: "QQ", MessageType: "group", GroupID: ctx.Group.GroupID,
		Sender: SenderBase{UserID: "QQ:10", Nickname: "Alice"}}
	run := func(body string) {
		t.Helper()
		msg.Message = ".线索" + body
		args := CommandParse(msg.Message, []string{"线索"}, []string{"."}, "QQ", false)
		if args == nil {
			t.Fatal("clue command did not parse")
		}
		result := command.Solve(ctx, msg, args)
		if !result.Matched || !result.Solved || result.ShowHelp {
			t.Fatalf("command result: %#v", result)
		}
	}
	wantReply := func(text string) {
		t.Helper()
		got, ok := adapter.waitForMsg(time.Second)
		if !ok || !strings.Contains(got, text) {
			t.Fatalf("reply=%q, received=%v, want %q", got, ok, text)
		}
	}

	run("")
	wantReply("本群还没有线索")
	if spy.calls != 0 {
		t.Fatal("empty list attempted a forward")
	}
	bodies := []string{"门后  有脚印\n第二行\t缩进 --保留=原文", "help", "删除"}
	for index, body := range bodies {
		run(" " + body)
		wantReply(fmt.Sprintf("已记录线索 #%d", index+1))
	}
	records, err := (&clueStore{ext: ext}).load(msg.GroupID)
	if err != nil || len(records) != len(bodies) {
		t.Fatalf("stored clues: %#v, err=%v", records, err)
	}
	for index, body := range bodies {
		if records[index].Text != body || records[index].RecorderName != "Alice" || records[index].RecordedAt <= 0 {
			t.Fatalf("clue %d changed or lost recorder/time: %#v", index, records[index])
		}
	}
	run("")
	if spy.calls != 1 || len(spy.nodes) != len(bodies)+1 {
		t.Fatalf("forward calls=%d nodes=%d, want one title and one node per clue", spy.calls, len(spy.nodes))
	}
	for index, body := range bodies {
		if !strings.Contains(spy.nodes[index+1].Data.Content, body) ||
			!strings.Contains(spy.nodes[index+1].Data.Content, fmt.Sprintf("线索 #%d", index+1)) {
			t.Fatalf("forward node %d: %#v", index, spy.nodes[index+1])
		}
	}

	spy.ok = false
	run("")
	wantReply("门后  有脚印")
	endpoint.Adapter = adapter // Adapter without forward support uses the same fallback.
	run("")
	wantReply("本群线索（共3条）")

	if err := ext.StorageSet("clues:v1:"+msg.GroupID, "invalid-json"); err != nil {
		t.Fatal(err)
	}
	run(" 不应假报成功")
	wantReply("线索保存失败")
	run("")
	wantReply("线索读取失败")
	raw, err := ext.StorageGet("clues:v1:" + msg.GroupID)
	if err != nil || raw != "invalid-json" {
		t.Fatal("failed read overwrote existing storage")
	}

	ctx.IsPrivate = true
	msg.MessageType = "private"
	run(" 私聊内容")
	wantReply("线索仅限群聊")
}
