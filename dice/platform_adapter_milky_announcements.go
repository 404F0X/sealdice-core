package dice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var _ groupAnnouncementSender = (*PlatformAdapterMilky)(nil)

func announcementGroupID(groupID string) (int64, error) {
	id, err := strconv.ParseInt(ExtractQQGroupID(groupID), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("群公告的群号无效")
	}
	return id, nil
}

// Use the session's transport directly: the SDK request helper logs Authorization
// headers and its send helper discards the newly assigned announcement ID.
func (pa *PlatformAdapterMilky) announcementRequest(action string, payload any, result any) error {
	if pa == nil || pa.IntentSession == nil {
		return errors.New("公告服务尚未连接")
	}
	session := pa.IntentSession
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("公告请求格式错误")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(session.RestGateway, "/")+"/"+action, bytes.NewReader(body))
	if err != nil {
		return errors.New("公告服务地址无效")
	}
	request.Header.Set("Content-Type", "application/json")
	if session.Token != "" {
		request.Header.Set("Authorization", "Bearer "+session.Token)
	}
	client := http.Client{}
	if session.Client != nil {
		client = *session.Client
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("公告服务请求超时")
		}
		return errors.New("公告服务连接失败")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("公告接口 HTTP %d", response.StatusCode)
	}
	var envelope struct {
		Status  string          `json:"status"`
		RetCode int             `json:"retcode"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&envelope); err != nil {
		return errors.New("公告接口响应格式错误")
	}
	if envelope.Status != "ok" || envelope.RetCode != 0 {
		return fmt.Errorf("公告接口返回错误码 %d", envelope.RetCode)
	}
	if result != nil {
		if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
			return errors.New("公告接口缺少返回数据")
		}
		if err := json.Unmarshal(envelope.Data, result); err != nil {
			return errors.New("公告接口返回数据格式错误")
		}
	}
	return nil
}

func (pa *PlatformAdapterMilky) SendGroupAnnouncement(groupID, content string) (string, error) {
	id, err := announcementGroupID(groupID)
	if err != nil {
		return "", err
	}
	var result struct {
		ID string `json:"announcement_id"`
	}
	err = pa.announcementRequest("send_group_announcement", map[string]any{
		"group_id": id, "content": content, "image_url": "",
	}, &result)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(result.ID) == "" {
		return "", errors.New("公告发布响应缺少公告 ID")
	}
	return result.ID, nil
}

func (pa *PlatformAdapterMilky) GetGroupAnnouncements(groupID string) ([]groupAnnouncement, error) {
	id, err := announcementGroupID(groupID)
	if err != nil {
		return nil, err
	}
	var result struct {
		Announcements []groupAnnouncement `json:"announcements"`
		IsComplete    bool                `json:"is_complete"`
	}
	err = pa.announcementRequest("get_group_announcement_list", map[string]any{"group_id": id}, &result)
	if err == nil && !result.IsComplete {
		err = errAnnouncementListIncomplete
	}
	return result.Announcements, err
}

func (pa *PlatformAdapterMilky) DeleteGroupAnnouncement(groupID, announcementID string) error {
	id, err := announcementGroupID(groupID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(announcementID) == "" {
		return errors.New("待删除的公告 ID 为空")
	}
	return pa.announcementRequest("delete_group_announcement", map[string]any{
		"group_id": id, "announcement_id": announcementID,
	}, nil)
}
