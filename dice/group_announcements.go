package dice

import "errors"

var errAnnouncementListIncomplete = errors.New("公告列表未完整返回")

// groupAnnouncement identifies a single announcement in its group.
type groupAnnouncement struct {
	GroupID int64  `json:"group_id"`
	ID      string `json:"announcement_id"`
	Content string `json:"content"`
	UserID  int64  `json:"user_id"`
	Time    int64  `json:"time"`
}

// groupAnnouncementSender is implemented by adapters that can manage announcements.
// SendGroupAnnouncement must return the exact ID assigned by the remote service.
type groupAnnouncementSender interface {
	SendGroupAnnouncement(groupID, content string) (string, error)
	// An incomplete list is returned together with errAnnouncementListIncomplete.
	// Positive ID matches are usable; absence from that list proves nothing.
	GetGroupAnnouncements(groupID string) ([]groupAnnouncement, error)
	DeleteGroupAnnouncement(groupID, announcementID string) error
}
