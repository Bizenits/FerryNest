package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Bizenits/FerryNest/internal/stclient"
)

// While files stream in, the status loop must not hammer the engine:
// folder config is cached until something changes it, and FolderSummary
// events stand in for the expensive /rest/db/status.
func TestEngineStatusIsCached(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/rest/config/folders" {
			gets.Add(1)
			_, _ = w.Write([]byte(`[{"id":"f1"}]`))
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	st := stclient.New(srv.URL, "k")
	a := &Agent{cfg: &Config{}}
	for i := 0; i < 5; i++ {
		if _, err := a.engineFolders(context.Background(), st); err != nil {
			t.Fatal(err)
		}
	}
	if n := gets.Load(); n != 1 {
		t.Fatalf("folder config read %d times, want 1", n)
	}
	_ = st.Do(context.Background(), "PUT", "/rest/config/folders/f1", map[string]any{}, nil)
	_, _ = a.engineFolders(context.Background(), st)
	if n := gets.Load(); n != 2 {
		t.Fatalf("a config change must refresh the cache (reads %d)", n)
	}

	a.applyFolderSummary([]byte(`{"folder":"f1","summary":{"state":"syncing","needFiles":1234,"globalFiles":30000}}`))
	fs := a.folderStatus["f1"]
	if fs.State != "syncing" || fs.NeedFiles != 1234 || fs.GlobalFiles != 30000 || a.summaryAt["f1"].IsZero() {
		t.Fatalf("summary not applied: %+v", fs)
	}
}
