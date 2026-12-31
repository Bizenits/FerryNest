package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/stclient"
	"golang.org/x/crypto/bcrypt"
)

// The engine restarts its API listener whenever its password is written.
// An unchanged password must not be written again, and after a change
// nothing may be sent before the API answers again.
func TestSetGUIPassword(t *testing.T) {
	var hash atomic.Value
	hash.Store("")
	var writes atomic.Int32
	var downFrom, downUntil atomic.Int64
	down := func() bool { n := time.Now().UnixNano(); return n > downFrom.Load() && n < downUntil.Load() }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/rest/config/gui" {
			if r.Method == "PATCH" {
				var in struct{ Password string }
				_ = json.NewDecoder(r.Body).Decode(&in)
				h, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.MinCost)
				hash.Store(string(h))
				writes.Add(1)
				// still answers for a moment, then restarts
				downFrom.Store(time.Now().Add(150 * time.Millisecond).UnixNano())
				downUntil.Store(time.Now().Add(700 * time.Millisecond).UnixNano())
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"user": guiUser, "password": hash.Load().(string)})
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := stclient.New(srv.URL, "k")
	for i := 0; i < 3; i++ {
		if err := setGUIPassword(ctx, st, "secret"); err != nil {
			t.Fatal(err)
		}
		if now := time.Now().UnixNano(); now < downUntil.Load() {
			t.Fatal("returned before the API was back")
		}
	}
	if n := writes.Load(); n != 1 {
		t.Fatalf("password written %d times", n)
	}
	if err := setGUIPassword(ctx, st, "other"); err != nil || writes.Load() != 2 {
		t.Fatalf("a new password must be written: %v, %d writes", err, writes.Load())
	}
}

func TestNextRetry(t *testing.T) {
	var d time.Duration
	for i, want := range []time.Duration{10, 20, 40, 80, 160, 300, 300} {
		if d = nextRetry(d); d != want*time.Second {
			t.Fatalf("retry %d after %v, want %vs", i, d, int64(want))
		}
	}
}

func TestCompletionInterval(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		20 * time.Millisecond: completionEvery, 2 * time.Second: 40 * time.Second, 10 * time.Second: 2 * time.Minute} {
		if got := completionInterval(took); got != want {
			t.Errorf("%v: got %v, want %v", took, got, want)
		}
	}
}
