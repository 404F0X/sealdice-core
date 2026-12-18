//nolint:testpackage
package dice

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	milky "github.com/Szzrain/Milky-go-sdk"
)

func newMilkyGroupRefreshAdapter(t *testing.T, handler http.HandlerFunc) *PlatformAdapterMilky {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	session, err := milky.New("ws"+strings.TrimPrefix(server.URL, "http")+"/event", server.URL+"/api", "", noopMilkyLogger{})
	if err != nil {
		t.Fatal(err)
	}
	session.Client = server.Client()
	d := &Dice{Parent: &DiceManager{}}
	d.ImSession = &IMSession{Parent: d, ServiceAtNew: &SyncMap[string, *GroupInfo]{}}
	for _, id := range []string{"QQ-Group:100", "QQ-Group:200", "QQ-Group:300", "QQ-Group:400"} {
		d.ImSession.ServiceAtNew.Store(id, &GroupInfo{GroupID: id, GroupName: "old " + id})
		d.Parent.GroupNameCache.Store(id, &GroupNameCacheItem{Name: "old " + id, time: 123})
	}
	return &PlatformAdapterMilky{IntentSession: session, EndPoint: &EndPointInfo{Session: d.ImSession}}
}

func assertMilkyGroupRefreshName(t *testing.T, pa *PlatformAdapterMilky, groupID, want string, changed bool) {
	t.Helper()
	session := pa.EndPoint.Session
	group, ok := session.ServiceAtNew.Load(groupID)
	if !ok || group.GroupName != want {
		t.Fatalf("group %s = %+v, want name %q", groupID, group, want)
	}
	cache, ok := session.Parent.Parent.GroupNameCache.Load(groupID)
	if !ok || cache.Name != want {
		t.Fatalf("name cache %s = %+v, want %q", groupID, cache, want)
	}
	if changed {
		if group.UpdatedAtTime == 0 || cache.time == 123 {
			t.Fatalf("updated group %s was not marked dirty or cached", groupID)
		}
	} else if group.UpdatedAtTime != 0 || cache.time != 123 {
		t.Fatalf("untouched group %s was overwritten", groupID)
	}
}

func TestMilkyGroupInfoBatchOneForcedList(t *testing.T) {
	requests := 0
	pa := newMilkyGroupRefreshAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.URL.Path != "/api/get_group_list" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var request struct {
			NoCache bool `json:"no_cache"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.NoCache {
			t.Errorf("no_cache request = %+v, error = %v", request, err)
		}
		fmt.Fprint(w, `{"status":"ok","retcode":0,"data":{"groups":[{"group_id":100,"group_name":"new first"},{"group_id":200,"group_name":"新群名"},{"group_id":400,"group_name":"not selected"}]}}`)
	})

	pa.GetGroupInfoBatch([]string{"QQ-Group:100", "QQ-Group:200", "QQ-Group:300"})

	if requests != 1 {
		t.Fatalf("request count = %d, want one shared list", requests)
	}
	assertMilkyGroupRefreshName(t, pa, "QQ-Group:100", "new first", true)
	assertMilkyGroupRefreshName(t, pa, "QQ-Group:200", "新群名", true)
	assertMilkyGroupRefreshName(t, pa, "QQ-Group:300", "old QQ-Group:300", false)
	assertMilkyGroupRefreshName(t, pa, "QQ-Group:400", "old QQ-Group:400", false)
}

func TestMilkyGroupInfoBatchFailureKeepsCache(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP failure", http.StatusInternalServerError, "unavailable"},
		{"API failure", http.StatusOK, `{"status":"failed","retcode":120,"message":"unavailable"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			pa := newMilkyGroupRefreshAdapter(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path != "/api/get_group_list" {
					t.Errorf("unexpected fallback request %s", r.URL.Path)
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			})
			pa.GetGroupInfoBatch([]string{"QQ-Group:100", "QQ-Group:200"})
			if requests != 1 {
				t.Fatalf("failed batch made %d requests, want one", requests)
			}
			assertMilkyGroupRefreshName(t, pa, "QQ-Group:100", "old QQ-Group:100", false)
			assertMilkyGroupRefreshName(t, pa, "QQ-Group:200", "old QQ-Group:200", false)
		})
	}
}

func TestMilkyGroupInfoBatchEmptyDoesNotRequest(t *testing.T) {
	pa := &PlatformAdapterMilky{}
	pa.GetGroupInfoBatch(nil)
}

func TestMilkyGroupInfoAsyncPreservesForcedSingleFetch(t *testing.T) {
	requests := 0
	pa := newMilkyGroupRefreshAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/get_group_info" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var request struct {
			GroupID int64 `json:"group_id"`
			NoCache bool  `json:"no_cache"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.GroupID != 100 || !request.NoCache {
			t.Errorf("single-group request = %+v, error = %v", request, err)
		}
		fmt.Fprint(w, `{"status":"ok","retcode":0,"data":{"group":{"group_id":100,"group_name":"single group"}}}`)
	})
	pa.GetGroupInfoAsync("QQ-Group:100")
	if requests != 1 {
		t.Fatalf("single-group request count = %d, want one", requests)
	}
	assertMilkyGroupRefreshName(t, pa, "QQ-Group:100", "single group", true)
}
