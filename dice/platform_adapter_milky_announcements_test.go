package dice

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	milky "github.com/Szzrain/Milky-go-sdk"
)

func TestMilkyAnnouncementPartialList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"status":"ok","retcode":0,"data":{"is_complete":false,"announcements":[{"group_id":20020,"announcement_id":"visible-id","user_id":10010}]}}`)
	}))
	defer server.Close()
	adapter := &PlatformAdapterMilky{IntentSession: &milky.Session{RestGateway: server.URL, Client: server.Client()}}
	announcements, err := adapter.GetGroupAnnouncements("QQ-Group:20020")
	if !errors.Is(err, errAnnouncementListIncomplete) || len(announcements) != 1 || announcements[0].ID != "visible-id" {
		t.Fatalf("partial list = (%+v, %v)", announcements, err)
	}
}

func TestMilkyAnnouncementLifecycle(t *testing.T) {
	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-announcement-token" {
			t.Errorf("unexpected request method or authentication")
		}
		var request struct {
			GroupID int64  `json:"group_id"`
			Content string `json:"content"`
			ID      string `json:"announcement_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.GroupID != 20020 {
			t.Errorf("invalid group request: %v", err)
		}
		operations = append(operations, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/send_group_announcement":
			if request.Content != "团名\n时间与地点 & 人数" {
				t.Errorf("content = %q", request.Content)
			}
			fmt.Fprint(w, `{"status":"ok","retcode":0,"data":{"announcement_id":"created-1"}}`)
		case "/api/get_group_announcement_list":
			fmt.Fprint(w, `{"status":"ok","retcode":0,"data":{"is_complete":true,"announcements":[{"group_id":20020,"announcement_id":"created-1","content":"团名","user_id":10010,"time":100}]}}`)
		case "/api/delete_group_announcement":
			if request.ID != "created-1" {
				t.Errorf("deleted ID = %q", request.ID)
			}
			fmt.Fprint(w, `{"status":"ok","retcode":0}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	adapter := &PlatformAdapterMilky{IntentSession: &milky.Session{
		RestGateway: server.URL + "/api", Token: "test-announcement-token", Client: server.Client(),
	}}
	id, err := adapter.SendGroupAnnouncement("QQ-Group:20020", "团名\n时间与地点 & 人数")
	if err != nil || id != "created-1" {
		t.Fatalf("send = (%q, %v)", id, err)
	}
	announcements, err := adapter.GetGroupAnnouncements("QQ-Group:20020")
	if err != nil || len(announcements) != 1 || announcements[0].ID != id || announcements[0].GroupID != 20020 || announcements[0].UserID != 10010 {
		t.Fatalf("list = (%+v, %v)", announcements, err)
	}
	if err := adapter.DeleteGroupAnnouncement("QQ-Group:20020", id); err != nil {
		t.Fatal(err)
	}
	if len(operations) != 3 {
		t.Fatalf("operation count = %d", len(operations))
	}
}

func TestMilkyAnnouncementFailures(t *testing.T) {
	for _, test := range []struct {
		name string
		code int
		body string
	}{
		{"HTTP error", 500, "private-upstream-content"},
		{"business error", 200, `{"status":"failed","retcode":120,"message":"private-upstream-content"}`},
		{"missing assigned ID", 200, `{"status":"ok","retcode":0,"data":{}}`},
		{"invalid JSON", 200, "private-upstream-content"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.code)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			adapter := &PlatformAdapterMilky{IntentSession: &milky.Session{RestGateway: server.URL, Client: server.Client()}}
			id, err := adapter.SendGroupAnnouncement("QQ-Group:20020", "团名")
			if id != "" || err == nil {
				t.Fatalf("failed send = (%q, %v)", id, err)
			}
			if strings.Contains(err.Error(), "private-upstream-content") {
				t.Fatal("upstream response body escaped through error")
			}
		})
	}
}

func TestMilkyAnnouncementDoesNotFollowRedirect(t *testing.T) {
	var reached bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		fmt.Fprint(w, `{"status":"ok","retcode":0}`)
	}))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	adapter := &PlatformAdapterMilky{IntentSession: &milky.Session{
		RestGateway: server.URL, Token: "test-announcement-token", Client: server.Client(),
	}}
	if err := adapter.DeleteGroupAnnouncement("QQ-Group:20020", "created-1"); err == nil || reached {
		t.Fatalf("redirect followed = %v, error = %v", reached, err)
	}
}
