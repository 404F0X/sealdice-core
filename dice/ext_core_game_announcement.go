package dice

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

type gameAnnouncementRecord struct {
	GameID          string `json:"game_id"`
	CreatorID       string `json:"creator_id"`
	CreatorName     string `json:"creator_name"`
	PublisherID     int64  `json:"publisher_id"`
	Body            string `json:"body"`
	Status          string `json:"status"`
	AnnouncementID  string `json:"announcement_id"`
	PendingDeleteID string `json:"pending_delete_id,omitempty"`
}

type gameAnnouncementManager struct {
	locks sync.Map // group ID -> *sync.Mutex
	get   func(string) (string, error)
	set   func(string, string) error
}

func gameAnnouncementContent(record *gameAnnouncementRecord, ended bool) string {
	label := "招募中"
	if ended {
		label = "已满员"
	}
	return fmt.Sprintf("【%s】\n%s\n\n团号：%s", label, record.Body, record.GameID)
}

func (manager *gameAnnouncementManager) load(groupID string) ([]gameAnnouncementRecord, error) {
	raw, err := manager.get("game-announcements:v1:" + groupID)
	if err != nil || raw == "" {
		return nil, err
	}
	var records []gameAnnouncementRecord
	err = json.Unmarshal([]byte(raw), &records)
	return records, err
}

func (manager *gameAnnouncementManager) save(groupID string, records []gameAnnouncementRecord) error {
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return manager.set("game-announcements:v1:"+groupID, string(raw))
}

func (manager *gameAnnouncementManager) execute(groupID, actorID, actorName string, privilege int, publisherID int64,
	body string, sender groupAnnouncementSender) (string, error) {
	lockValue, _ := manager.locks.LoadOrStore(groupID, &sync.Mutex{})
	lock := lockValue.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	records, err := manager.load(groupID)
	if err != nil {
		return "团记录读取失败，请稍后重试。", err
	}
	var current *gameAnnouncementRecord
	if len(records) > 0 {
		current = &records[len(records)-1]
	}
	if body == "" {
		if current == nil {
			return "本群还没有团记录。", nil
		}
		label := map[string]string{"publishing": "招募公告待确认", "recruiting": "招募中", "ending": "满员公告待确认", "ended": "已满员"}[current.Status]
		if current.PendingDeleteID != "" {
			label += "；旧公告待清理"
		}
		return fmt.Sprintf("团号：%s\n状态：%s\n创建者：%s\n%s", current.GameID, label, current.CreatorName, current.Body), nil
	}
	if sender == nil {
		return "当前连接不支持群公告。", nil
	}
	if current != nil && (body == "人满" || current.Status != "ended" || current.PendingDeleteID != "") && current.PublisherID != publisherID {
		return "此团由其他骰子账号发布，请使用原账号处理。", nil
	}
	if body == "人满" {
		if current == nil {
			return "本群还没有团记录。", nil
		}
		if actorID != current.CreatorID && privilege < 50 {
			return "只有本团创建者或群管理员可以标记人满。", nil
		}
		switch current.Status {
		case "ended":
			if current.PendingDeleteID == "" {
				return "本团已经满员。", nil
			}
			return manager.cleanup(groupID, records, sender)
		case "publishing":
			return "招募公告尚未确认，请先用原挂团正文重试。", nil
		case "ending":
			return manager.publish(groupID, records, sender, true, true)
		case "recruiting":
			current.Status = "ending"
			if err := manager.save(groupID, records); err != nil {
				return "满员请求保存失败，请稍后重试。", err
			}
			return manager.publish(groupID, records, sender, true, false)
		default:
			return "团记录状态异常，未修改公告。", errors.New("invalid stored game announcement status")
		}
	}
	if current != nil && (current.Status != "ended" || current.PendingDeleteID != "") {
		if current.Status == "publishing" && current.Body == body && (actorID == current.CreatorID || privilege >= 50) {
			return manager.publish(groupID, records, sender, false, true)
		}
		return "本群已有未满员的团或旧公告待清理，请先使用 .挂团 人满。", nil
	}
	if publisherID <= 0 {
		return "无法取得本骰账号，未发布公告。", errors.New("missing announcement publisher ID")
	}
	var nonce [4]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "团号生成失败，请稍后重试。", err
	}
	records = append(records, gameAnnouncementRecord{
		GameID: hex.EncodeToString(nonce[:]), CreatorID: actorID, CreatorName: actorName,
		PublisherID: publisherID, Body: body, Status: "publishing",
	})
	// Persist intent before publishing. Its unique visible marker lets a later
	// invocation recover a remote ID even if the post-publish write fails.
	if err := manager.save(groupID, records); err != nil {
		return "团记录保存失败，未发布公告。", err
	}
	return manager.publish(groupID, records, sender, false, false)
}

func (manager *gameAnnouncementManager) recoverID(groupID string, record *gameAnnouncementRecord,
	sender groupAnnouncementSender, ended bool) (string, error) {
	numericGroupID, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil || numericGroupID <= 0 || record.PublisherID <= 0 {
		return "", errors.New("invalid stored announcement group or publisher")
	}
	announcements, err := sender.GetGroupAnnouncements(groupID)
	if err != nil && !errors.Is(err, errAnnouncementListIncomplete) {
		return "", err
	}
	var found string
	want := gameAnnouncementContent(record, ended)
	for _, announcement := range announcements {
		if announcement.GroupID != numericGroupID || announcement.UserID != record.PublisherID || announcement.Content != want {
			continue
		}
		if announcement.ID == "" || found != "" {
			return "", errors.New("announcement recovery did not identify one exact ID")
		}
		found = announcement.ID
	}
	if found == "" && errors.Is(err, errAnnouncementListIncomplete) {
		return "", err
	}
	return found, nil
}

func (manager *gameAnnouncementManager) publish(groupID string, records []gameAnnouncementRecord,
	sender groupAnnouncementSender, ended, recover bool) (string, error) {
	current := &records[len(records)-1]
	var id string
	var err error
	if recover {
		id, err = manager.recoverID(groupID, current, sender, ended)
		if err != nil {
			return "公告状态核对失败，团记录已保留；请用原指令重试。", err
		}
	}
	if id == "" {
		id, err = sender.SendGroupAnnouncement(groupID, gameAnnouncementContent(current, ended))
		if err != nil {
			return "公告发布失败，团记录已保留；请用原指令重试。", err
		}
		if strings.TrimSpace(id) == "" {
			return "公告未返回准确 ID，团记录已保留；请用原指令重试确认。", errors.New("announcement publication returned an empty ID")
		}
	}
	if ended {
		if id == current.AnnouncementID {
			return "满员公告 ID 与旧公告相同，已停止清理。", errors.New("ended announcement reused the prior ID")
		}
		current.PendingDeleteID, current.Status = current.AnnouncementID, "ended"
	} else {
		current.Status = "recruiting"
	}
	current.AnnouncementID = id
	if err := manager.save(groupID, records); err != nil {
		return "公告已发布，但团记录保存失败；团号已保留，请用原指令恢复。", err
	}
	if ended {
		return manager.cleanup(groupID, records, sender)
	}
	return "已发布招募公告，团号：" + current.GameID + "。", nil
}

func (manager *gameAnnouncementManager) cleanup(groupID string, records []gameAnnouncementRecord,
	sender groupAnnouncementSender) (string, error) {
	current := &records[len(records)-1]
	if current.PendingDeleteID != "" {
		if current.PendingDeleteID == current.AnnouncementID {
			return "团公告 ID 冲突，已停止清理。", errors.New("pending announcement deletion targets the current ID")
		}
		announcements, err := sender.GetGroupAnnouncements(groupID)
		incomplete := errors.Is(err, errAnnouncementListIncomplete)
		if err != nil && !incomplete {
			return "满员公告已发布，旧公告核对失败；再次 .挂团 人满 可继续清理。", err
		}
		numericGroupID, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
		if err != nil {
			return "群号无效，旧公告待清理。", err
		}
		found := false
		for _, announcement := range announcements {
			if announcement.ID != current.PendingDeleteID {
				continue
			}
			if announcement.GroupID != numericGroupID || announcement.UserID != current.PublisherID {
				return "旧公告归属不匹配，已停止清理。", errors.New("pending announcement belongs to another group or publisher")
			}
			found = true
			break
		}
		// PendingDeleteID was returned by Send and persisted before cleanup.
		// A partial list cannot establish its absence; delete that exact ID.
		if found || incomplete {
			if err := sender.DeleteGroupAnnouncement(groupID, current.PendingDeleteID); err != nil {
				return "满员公告已发布，旧公告清理失败；再次 .挂团 人满 可继续清理。", err
			}
		}
		// Only a complete list can establish that a previously deleted ID is
		// already absent after the following storage write failed.
		current.PendingDeleteID = ""
		if err := manager.save(groupID, records); err != nil {
			return "旧公告已清理，但状态保存失败；再次 .挂团 人满 可补记。", err
		}
	}
	return "本团已满员，满员公告和团记录已保留。", nil
}

func newGameAnnouncementCommand(ext *ExtInfo) *CmdItemInfo {
	manager := &gameAnnouncementManager{get: ext.StorageGet, set: ext.StorageSet}
	return &CmdItemInfo{
		Name: "挂团", ShortHelp: ".挂团 // 查询；.挂团 <正文> // 发布招募公告；.挂团 人满",
		Help:              ".挂团 <正文> // 发布招募公告\n.挂团 // 查询本群当前团状态\n.挂团 人满 // 创建者或群管理员标记人满并保留满员公告",
		DisabledInPrivate: true,
		Solve: func(ctx *MsgContext, msg *Message, arguments *CmdArgs) CmdExecuteResult {
			result := CmdExecuteResult{Matched: true, Solved: true}
			if ctx.IsPrivate || msg.MessageType != "group" || msg.GroupID == "" {
				ReplyToSender(ctx, msg, "挂团仅限群聊使用。")
				return result
			}
			sender, _ := ctx.EndPoint.Adapter.(groupAnnouncementSender)
			reply, err := manager.execute(msg.GroupID, msg.Sender.UserID, msg.Sender.Nickname,
				ctx.PrivilegeLevel, ExtractQQEmitterUserID(ctx.EndPoint.UserID), strings.TrimSpace(arguments.RawArgs), sender)
			if err != nil {
				ctx.Dice.Logger.Errorf("挂团公告操作失败: %v", err)
			}
			ReplyToSender(ctx, msg, reply)
			return result
		},
	}
}
