//nolint:testpackage
package dice

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ds "github.com/sealdice/dicescript"
	"go.uber.org/zap"
)

type gameAnnouncementTestStorage struct {
	values map[string]string
	writes int
	failAt int
}

func (storage *gameAnnouncementTestStorage) manager() *gameAnnouncementManager {
	return &gameAnnouncementManager{
		get: func(key string) (string, error) { return storage.values[key], nil },
		set: func(key, value string) error {
			storage.writes++
			if storage.writes == storage.failAt {
				return errors.New("injected storage write failure")
			}
			storage.values[key] = value
			return nil
		},
	}
}

type gameAnnouncementTestAPI struct {
	groups    map[string][]groupAnnouncement
	sendCalls int
	deleted   []string
	sendErr   error
	deleteErr error
	emptyID   bool
	listErr   error
	listLimit int
}

func (api *gameAnnouncementTestAPI) SendGroupAnnouncement(groupID, content string) (string, error) {
	api.sendCalls++
	if api.sendErr != nil {
		return "", api.sendErr
	}
	group, _ := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	id := fmt.Sprintf("announcement-%d", api.sendCalls)
	api.groups[groupID] = append(api.groups[groupID], groupAnnouncement{
		GroupID: group, ID: id, Content: content, UserID: 10010,
	})
	if api.emptyID {
		return "", nil
	}
	return id, nil
}

func (api *gameAnnouncementTestAPI) GetGroupAnnouncements(groupID string) ([]groupAnnouncement, error) {
	announcements := api.groups[groupID]
	if api.listLimit > 0 && len(announcements) > api.listLimit {
		announcements = announcements[len(announcements)-api.listLimit:]
	}
	return append([]groupAnnouncement(nil), announcements...), api.listErr
}

func (api *gameAnnouncementTestAPI) DeleteGroupAnnouncement(groupID, id string) error {
	api.deleted = append(api.deleted, groupID+"/"+id)
	if api.deleteErr != nil {
		return api.deleteErr
	}
	for index, announcement := range api.groups[groupID] {
		if announcement.ID == id {
			api.groups[groupID] = append(api.groups[groupID][:index], api.groups[groupID][index+1:]...)
			return nil
		}
	}
	return errors.New("announcement does not exist")
}

func newGameAnnouncementTestManager() (*gameAnnouncementManager, *gameAnnouncementTestStorage, *gameAnnouncementTestAPI) {
	storage := &gameAnnouncementTestStorage{values: map[string]string{}}
	return storage.manager(), storage, &gameAnnouncementTestAPI{groups: map[string][]groupAnnouncement{}}
}

func runGameAnnouncement(manager *gameAnnouncementManager, api groupAnnouncementSender, body string) (string, error) {
	return manager.execute("QQ-Group:1", "QQ:20", "Alice", 0, 10010, body, api)
}

func TestGameAnnouncementNormalLifecyclePermissionsAndHistory(t *testing.T) {
	manager, _, api := newGameAnnouncementTestManager()
	api.groups["QQ-Group:1"] = []groupAnnouncement{{GroupID: 1, ID: "other-announcement", UserID: 999, Content: "其他群公告"}}
	body := "星期六晚  20点\nCOC调查团 --人数=4"
	if _, err := runGameAnnouncement(manager, api, body); err != nil {
		t.Fatal(err)
	}
	records, _ := manager.load("QQ-Group:1")
	if records[0].Body != body || records[0].Status != "recruiting" || records[0].AnnouncementID != "announcement-1" || len(records[0].GameID) != 8 {
		t.Fatalf("created record: %#v", records)
	}
	if api.groups["QQ-Group:1"][1].Content != gameAnnouncementContent(&records[0], false) {
		t.Fatal("recruiting announcement lost body/marker")
	}
	if reply, err := manager.execute("QQ-Group:1", "QQ:30", "Bob", 49, 10010, "人满", api); err != nil || !strings.Contains(reply, "只有本团创建者") {
		t.Fatalf("non-owner ended game: reply=%q err=%v", reply, err)
	}
	if api.sendCalls != 1 || len(api.deleted) != 0 {
		t.Fatal("unauthorized end changed announcements")
	}
	if reply, err := runGameAnnouncement(manager, api, "想覆盖旧团"); err != nil || !strings.Contains(reply, "已有未满员") || api.sendCalls != 1 {
		t.Fatal("active game was overwritten")
	}
	if reply, err := manager.execute("QQ-Group:1", "QQ:30", "Bob", 0, 10010, "", nil); err != nil || !strings.Contains(reply, "招募中") || !strings.Contains(reply, body) {
		t.Fatalf("member query failed: %q %v", reply, err)
	}
	if _, err := manager.execute("QQ-Group:1", "QQ:30", "Bob", 50, 10010, "人满", api); err != nil {
		t.Fatal(err)
	}
	records, _ = manager.load("QQ-Group:1")
	if records[0].Status != "ended" || records[0].PendingDeleteID != "" || records[0].AnnouncementID != "announcement-2" {
		t.Fatalf("ended record: %#v", records)
	}
	if len(api.deleted) != 1 || api.deleted[0] != "QQ-Group:1/announcement-1" || len(api.groups["QQ-Group:1"]) != 2 {
		t.Fatalf("wrong announcements deleted: %#v", api.deleted)
	}
	if _, err := runGameAnnouncement(manager, api, "下一个团"); err != nil {
		t.Fatal(err)
	}
	records, _ = manager.load("QQ-Group:1")
	if len(records) != 2 || records[0].Body != body || records[0].Status != "ended" || records[1].Status != "recruiting" {
		t.Fatalf("ended history was lost: %#v", records)
	}
}

func TestGameAnnouncementConcurrentCreationPublishesOnlyOnce(t *testing.T) {
	manager, _, api := newGameAnnouncementTestManager()
	var wait sync.WaitGroup
	for index := range 16 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := manager.execute("QQ-Group:1", fmt.Sprintf("QQ:%d", index+20), "player", 0, 10010, "招募", api)
			if err != nil {
				t.Errorf("create game: %v", err)
			}
		}()
	}
	wait.Wait()
	records, err := manager.load("QQ-Group:1")
	if err != nil || len(records) != 1 || api.sendCalls != 1 {
		t.Fatalf("concurrent create: records=%#v sends=%d err=%v", records, api.sendCalls, err)
	}
}

func TestGameAnnouncementStorageSurvivesReopenAndGroupIsolation(t *testing.T) {
	directory := t.TempDir()
	open := func() (*gameAnnouncementManager, *ExtInfo) {
		d := &Dice{Logger: zap.NewNop().Sugar()}
		d.BaseConfig.DataDir = directory
		ext := &ExtInfo{Name: "core", dice: d}
		t.Cleanup(func() { closeClueTestStorage(t, ext) })
		return &gameAnnouncementManager{get: ext.StorageGet, set: ext.StorageSet}, ext
	}
	manager, ext := open()
	api := &gameAnnouncementTestAPI{groups: map[string][]groupAnnouncement{}}
	for _, group := range []string{"QQ-Group:1", "QQ-Group:2"} {
		if _, err := manager.execute(group, "QQ:20", "Alice", 0, 10010, "本群正文 "+group, api); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runGameAnnouncement(manager, api, "人满"); err != nil {
		t.Fatal(err)
	}
	if err := ext.StorageClose(); err != nil {
		t.Fatal(err)
	}
	reopened, _ := open()
	for index, group := range []string{"QQ-Group:1", "QQ-Group:2"} {
		records, err := reopened.load(group)
		if err != nil || len(records) != 1 || records[0].Body != "本群正文 "+group || records[0].CreatorID != "QQ:20" {
			t.Fatalf("reopened group=%s records=%#v err=%v", group, records, err)
		}
		want := []string{"ended", "recruiting"}[index]
		if records[0].Status != want || records[0].AnnouncementID == "" {
			t.Fatalf("group state crossed: %#v", records[0])
		}
	}
}

func TestGameAnnouncementPublicationFailureAndMissingIDRecover(t *testing.T) {
	t.Run("failed API is not success", func(t *testing.T) {
		manager, _, api := newGameAnnouncementTestManager()
		api.sendErr = errors.New("send failure")
		if _, err := runGameAnnouncement(manager, api, "正文"); err == nil {
			t.Fatal("failed API was reported as success")
		}
		records, _ := manager.load("QQ-Group:1")
		if records[0].Status != "publishing" || records[0].AnnouncementID != "" {
			t.Fatal("failed API committed recruiting state")
		}
		api.sendErr = nil
		if _, err := runGameAnnouncement(manager, api, "正文"); err != nil || len(api.groups["QQ-Group:1"]) != 1 {
			t.Fatalf("manual retry failed: %v", err)
		}
	})
	t.Run("missing ID is recovered without another publication", func(t *testing.T) {
		manager, storage, api := newGameAnnouncementTestManager()
		api.emptyID = true
		if _, err := runGameAnnouncement(manager, api, "正文"); err == nil {
			t.Fatal("empty ID was accepted")
		}
		api.emptyID = false
		manager = storage.manager() // New manager simulates a restart with no ID in memory.
		if _, err := runGameAnnouncement(manager, api, "正文"); err != nil || api.sendCalls != 1 {
			t.Fatalf("ID recovery resent announcement: sends=%d err=%v", api.sendCalls, err)
		}
	})
}

func TestGameAnnouncementStorageFailuresRecoverWithoutLosingRemoteID(t *testing.T) {
	for _, failure := range []struct {
		name      string
		write     int
		ended     bool
		wantSends int
	}{
		{"before create", 1, false, 0},
		{"after create", 2, false, 1},
		{"before end", 3, true, 1},
		{"after end publication", 4, true, 2},
		{"after old deletion", 5, true, 2},
	} {
		t.Run(failure.name, func(t *testing.T) {
			manager, storage, api := newGameAnnouncementTestManager()
			storage.failAt = failure.write
			body := "正文"
			if failure.ended {
				if _, err := runGameAnnouncement(manager, api, body); err != nil {
					t.Fatal(err)
				}
				body = "人满"
			}
			if _, err := runGameAnnouncement(manager, api, body); err == nil || api.sendCalls != failure.wantSends {
				t.Fatalf("write failure: sends=%d err=%v", api.sendCalls, err)
			}
			beforeDelete := len(api.deleted)
			manager = storage.manager()
			if _, err := runGameAnnouncement(manager, api, body); err != nil {
				t.Fatalf("recovery: %v", err)
			}
			wantSends := 1
			if failure.ended {
				wantSends = 2
			}
			if api.sendCalls != wantSends {
				t.Fatalf("recovery resent a known announcement: sends=%d want=%d", api.sendCalls, wantSends)
			}
			if failure.write == 5 && len(api.deleted) != beforeDelete {
				t.Fatal("recovery deleted an already absent old announcement again")
			}
		})
	}
}

func TestGameAnnouncementDeleteFailureRetriesOnlyStoredOldID(t *testing.T) {
	manager, storage, api := newGameAnnouncementTestManager()
	if _, err := runGameAnnouncement(manager, api, "正文"); err != nil {
		t.Fatal(err)
	}
	api.deleteErr = errors.New("delete failure")
	if _, err := runGameAnnouncement(manager, api, "人满"); err == nil {
		t.Fatal("failed deletion was reported as completed")
	}
	records, _ := manager.load("QQ-Group:1")
	if records[0].Status != "ended" || records[0].PendingDeleteID != "announcement-1" || records[0].AnnouncementID != "announcement-2" {
		t.Fatalf("lost pending old ID: %#v", records)
	}
	if reply, err := runGameAnnouncement(manager, api, "另一个团"); err != nil || !strings.Contains(reply, "待清理") || api.sendCalls != 2 {
		t.Fatal("pending cleanup was overwritten by a new game")
	}
	api.deleteErr = nil
	manager = storage.manager()
	if _, err := runGameAnnouncement(manager, api, "人满"); err != nil || api.sendCalls != 2 {
		t.Fatalf("cleanup republished ended announcement: %v", err)
	}
	if len(api.deleted) != 2 || api.deleted[0] != "QQ-Group:1/announcement-1" || api.deleted[1] != api.deleted[0] {
		t.Fatalf("cleanup targeted wrong IDs: %#v", api.deleted)
	}
}

func TestGameAnnouncementRecoveryChecksGroupPublisherAndExactMarker(t *testing.T) {
	manager, storage, api := newGameAnnouncementTestManager()
	storage.failAt = 2
	if _, err := runGameAnnouncement(manager, api, "正文"); err == nil {
		t.Fatal("expected post-publication write failure")
	}
	original := api.groups["QQ-Group:1"][0]
	foreignGroup, foreignPublisher, foreignMarker := original, original, original
	foreignGroup.GroupID, foreignGroup.ID = 2, "wrong-group"
	foreignPublisher.UserID, foreignPublisher.ID = 999, "wrong-publisher"
	foreignMarker.Content, foreignMarker.ID = "【招募中】\n正文\n\n团号：00000000", "wrong-marker"
	api.groups["QQ-Group:1"] = []groupAnnouncement{foreignGroup, foreignPublisher, foreignMarker, original}
	manager = storage.manager()
	if _, err := runGameAnnouncement(manager, api, "正文"); err != nil {
		t.Fatal(err)
	}
	records, _ := manager.load("QQ-Group:1")
	if records[0].AnnouncementID != original.ID || api.sendCalls != 1 {
		t.Fatalf("adopted wrong announcement: %#v", records)
	}
	if reply, err := manager.execute("QQ-Group:1", "QQ:20", "Alice", 100, 999, "人满", api); err != nil || !strings.Contains(reply, "原账号") || api.sendCalls != 1 {
		t.Fatal("a different publisher account mutated the game")
	}
}

type gameAnnouncementCommandTestAdapter struct {
	*mockPlatformAdapter
	*gameAnnouncementTestAPI
}

func TestGameAnnouncementCommandKeepsRawBodyAndRejectsPrivate(t *testing.T) {
	d, endpoint, adapter, _ := newExecuteNewTestDice(t)
	ext := &ExtInfo{Name: "core", dice: d}
	t.Cleanup(func() { closeClueTestStorage(t, ext) })
	api := &gameAnnouncementTestAPI{groups: map[string][]groupAnnouncement{}}
	endpoint.Adapter = &gameAnnouncementCommandTestAdapter{adapter, api}
	endpoint.UserID = "QQ:10010"
	command := newGameAnnouncementCommand(ext)
	ctx := &MsgContext{Dice: d, EndPoint: endpoint, Session: d.ImSession,
		Group: &GroupInfo{GroupID: "QQ-Group:1"}, Player: &GroupPlayerInfo{UserID: "QQ:20", ValueMapTemp: &ds.ValueMap{}}}
	msg := &Message{Platform: "QQ", MessageType: "group", GroupID: "QQ-Group:1", Sender: SenderBase{UserID: "QQ:20", Nickname: "Alice"}}
	run := func(body string) string {
		t.Helper()
		msg.Message = ".挂团" + body
		arguments := CommandParse(msg.Message, []string{"挂团"}, []string{"."}, "QQ", false)
		if arguments == nil {
			t.Fatal("command did not parse")
		}
		result := command.Solve(ctx, msg, arguments)
		if !result.Solved || result.ShowHelp {
			t.Fatalf("unexpected command result: %#v", result)
		}
		reply, ok := adapter.waitForMsg(time.Second)
		if !ok {
			t.Fatal("command did not reply")
		}
		return reply
	}
	if reply := run(""); !strings.Contains(reply, "还没有团") {
		t.Fatal(reply)
	}
	body := "help  挂团说明\n--时间=周六  八点"
	if reply := run(" " + body); !strings.Contains(reply, "已发布招募公告") || !strings.Contains(api.groups["QQ-Group:1"][0].Content, body) {
		t.Fatal("command changed raw multiline body")
	}
	if reply := run(""); !strings.Contains(reply, "招募中") || !strings.Contains(reply, body) {
		t.Fatal("query lost current state/body")
	}
	if reply := run(" 人满"); !strings.Contains(reply, "本团已满员") || api.sendCalls != 2 {
		t.Fatal(reply)
	}
	if !strings.HasPrefix(api.groups["QQ-Group:1"][0].Content, "【已满员】\n") {
		t.Fatal("full announcement lost its visible status")
	}
	if reply := run(""); !strings.Contains(reply, "状态：已满员") {
		t.Fatal(reply)
	}
	if reply := run(" 人满"); !strings.Contains(reply, "本团已经满员") || api.sendCalls != 2 {
		t.Fatal("repeating full command republished the announcement")
	}
	ctx.IsPrivate, msg.MessageType = true, "private"
	if reply := run(" 私聊团"); !strings.Contains(reply, "仅限群聊") || api.sendCalls != 2 {
		t.Fatal("private command published an announcement")
	}
}

func TestGameAnnouncementPartialListRecoversPositiveMatch(t *testing.T) {
	manager, storage, api := newGameAnnouncementTestManager()
	storage.failAt = 2
	if _, err := runGameAnnouncement(manager, api, "正文"); err == nil {
		t.Fatal("expected post-publication storage failure")
	}
	api.listErr = fmt.Errorf("partial page: %w", errAnnouncementListIncomplete)
	manager = storage.manager()
	if _, err := runGameAnnouncement(manager, api, "正文"); err != nil {
		t.Fatalf("positive match in partial list was rejected: %v", err)
	}
	records, _ := manager.load("QQ-Group:1")
	if api.sendCalls != 1 || records[0].Status != "recruiting" || records[0].AnnouncementID != "announcement-1" {
		t.Fatalf("partial recovery resent or lost ID: sends=%d records=%#v", api.sendCalls, records)
	}
}

func TestGameAnnouncementPartialListMissDoesNotRepublish(t *testing.T) {
	manager, storage, api := newGameAnnouncementTestManager()
	storage.failAt = 2
	if _, err := runGameAnnouncement(manager, api, "正文"); err == nil {
		t.Fatal("expected post-publication storage failure")
	}
	for index := range 20 {
		api.groups["QQ-Group:1"] = append(api.groups["QQ-Group:1"], groupAnnouncement{
			GroupID: 1, ID: fmt.Sprintf("other-%d", index), UserID: 10010, Content: "其他公告",
		})
	}
	api.listErr, api.listLimit = errAnnouncementListIncomplete, 20
	manager = storage.manager()
	if _, err := runGameAnnouncement(manager, api, "正文"); !errors.Is(err, errAnnouncementListIncomplete) {
		t.Fatalf("partial miss must remain unresolved: %v", err)
	}
	records, _ := manager.load("QQ-Group:1")
	if api.sendCalls != 1 || records[0].Status != "publishing" || records[0].AnnouncementID != "" {
		t.Fatalf("partial miss republished or committed: sends=%d records=%#v", api.sendCalls, records)
	}
}

func TestGameAnnouncementPartialListDeletesExactOldIDOutsidePage(t *testing.T) {
	for _, failFirstDelete := range []bool{false, true} {
		t.Run(fmt.Sprintf("first-delete-fails=%v", failFirstDelete), func(t *testing.T) {
			manager, storage, api := newGameAnnouncementTestManager()
			if _, err := runGameAnnouncement(manager, api, "正文"); err != nil {
				t.Fatal(err)
			}
			for index := range 20 {
				api.groups["QQ-Group:1"] = append(api.groups["QQ-Group:1"], groupAnnouncement{
					GroupID: 1, ID: fmt.Sprintf("unrelated-%d", index), UserID: 999, Content: "其他公告",
				})
			}
			api.listErr, api.listLimit = errAnnouncementListIncomplete, 20
			if failFirstDelete {
				api.deleteErr = errors.New("delete failure")
			}
			_, err := runGameAnnouncement(manager, api, "人满")
			if failFirstDelete {
				if err == nil {
					t.Fatal("failed deletion was accepted")
				}
				records, _ := manager.load("QQ-Group:1")
				if records[0].PendingDeleteID != "announcement-1" || records[0].Status != "ended" {
					t.Fatalf("partial list lost pending old ID: %#v", records)
				}
				api.deleteErr = nil
				manager = storage.manager()
				_, err = runGameAnnouncement(manager, api, "人满")
			}
			if err != nil {
				t.Fatal(err)
			}
			if api.sendCalls != 2 || len(api.deleted) == 0 {
				t.Fatalf("outside-page cleanup: sends=%d deletes=%#v", api.sendCalls, api.deleted)
			}
			for _, deleted := range api.deleted {
				if deleted != "QQ-Group:1/announcement-1" {
					t.Fatalf("cleanup deleted another announcement: %s", deleted)
				}
			}
			if len(api.groups["QQ-Group:1"]) != 21 {
				t.Fatalf("unrelated or ended announcements were lost: count=%d", len(api.groups["QQ-Group:1"]))
			}
			records, _ := manager.load("QQ-Group:1")
			if records[0].PendingDeleteID != "" || records[0].AnnouncementID != "announcement-2" {
				t.Fatalf("cleanup did not retain current ID: %#v", records)
			}
		})
	}
}
