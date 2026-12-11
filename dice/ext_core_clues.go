package dice

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"sealdice-core/utils"
)

type clueRecord struct {
	Text         string `json:"text"`
	RecorderID   string `json:"recorder_id"`
	RecorderName string `json:"recorder_name"`
	RecordedAt   int64  `json:"recorded_at"`
}

// One command owns the read/append/write lock for its core extension storage.
type clueStore struct {
	ext *ExtInfo
	mu  sync.Mutex
}

func (store *clueStore) load(groupID string) ([]clueRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.loadLocked(groupID)
}

func (store *clueStore) loadLocked(groupID string) ([]clueRecord, error) {
	raw, err := store.ext.StorageGet("clues:v1:" + groupID)
	if err != nil || raw == "" {
		return nil, err
	}
	var records []clueRecord
	if err := json.Unmarshal([]byte(raw), &records); err != nil {
		return nil, err
	}
	return records, nil
}

func (store *clueStore) append(groupID string, record clueRecord) (int, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	records, err := store.loadLocked(groupID)
	if err != nil {
		return 0, err
	}
	records = append(records, record)
	raw, err := json.Marshal(records)
	if err != nil {
		return 0, err
	}
	if err := store.ext.StorageSet("clues:v1:"+groupID, string(raw)); err != nil {
		return 0, err
	}
	return len(records), nil
}

func newClueCommand(ext *ExtInfo) *CmdItemInfo {
	store := &clueStore{ext: ext}
	return &CmdItemInfo{
		Name:              "线索",
		ShortHelp:         ".线索 [内容] // 记录内容；不带内容查看本群全部线索",
		Help:              ".线索 <内容> // 原样记录线索\n.线索 // 用合并转发查看本群全部线索\n仅限群聊；所有输入都作为正文记录。",
		DisabledInPrivate: true,
		Solve: func(ctx *MsgContext, msg *Message, arguments *CmdArgs) CmdExecuteResult {
			result := CmdExecuteResult{Matched: true, Solved: true}
			if ctx.IsPrivate || msg.MessageType != "group" || msg.GroupID == "" {
				ReplyToSender(ctx, msg, "线索仅限群聊使用。")
				return result
			}

			// Args/GetRestArgsFrom/CleanArgs collapse whitespace and remove kwargs.
			// RawArgs retains the original body after the command separator.
			content := strings.TrimSpace(arguments.RawArgs)
			if content != "" {
				index, err := store.append(msg.GroupID, clueRecord{
					Text: content, RecorderID: msg.Sender.UserID,
					RecorderName: msg.Sender.Nickname, RecordedAt: time.Now().Unix(),
				})
				if err != nil {
					ctx.Dice.Logger.Errorf("保存群线索失败: %v", err)
					ReplyToSender(ctx, msg, "线索保存失败，请稍后重试。")
					return result
				}
				ReplyToSender(ctx, msg, fmt.Sprintf("已记录线索 #%d。", index))
				return result
			}

			records, err := store.load(msg.GroupID)
			if err != nil {
				ctx.Dice.Logger.Errorf("读取群线索失败: %v", err)
				ReplyToSender(ctx, msg, "线索读取失败，请稍后重试。")
				return result
			}
			if len(records) == 0 {
				ReplyToSender(ctx, msg, "本群还没有线索。")
				return result
			}

			contents := make([]string, 0, len(records))
			for index, record := range records {
				recorder := record.RecorderName
				if recorder == "" {
					recorder = record.RecorderID
				}
				contents = append(contents, fmt.Sprintf("线索 #%d\n%s\n记录者：%s · %s",
					index+1, record.Text, recorder, time.Unix(record.RecordedAt, 0).UTC().Format("2006-01-02 15:04 MST")))
			}
			title := fmt.Sprintf("本群线索（共%d条）", len(records))
			if !TryReplyToSenderMergedForward(ctx, msg, title, contents) {
				for _, page := range utils.SplitLongText(title+"\n\n"+strings.Join(contents, "\n\n"), 14000, "线索列表（%d/%d）\n") {
					ReplyToSender(ctx, msg, page)
				}
			}
			return result
		},
	}
}
