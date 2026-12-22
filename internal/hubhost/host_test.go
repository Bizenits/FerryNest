package hubhost

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
)

func free(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func opts(dir string, t *testing.T) Options {
	return Options{DataDir: dir, HTTPAddr: free(t), DiscoAddr: free(t), RelayAddr: free(t), StunAddr: "127.0.0.1:0"}
}

func TestStartServeRestart(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir, t)
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(h.HTTPPort) + "/api/v1/hub/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("info: %d", resp.StatusCode)
	}
	id := h.Server.HubID
	h.Close()
	if !HasData(dir) {
		t.Fatal("hub.json not written on close")
	}
	got, err := hub.ReadHubID(filepath.Join(dir, "hub-cert.pem"))
	if err != nil || got != id {
		t.Fatalf("ReadHubID = %v, %v; want %v", got, err, id)
	}
	// same folder again: same identity
	h2, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if h2.Server.HubID != id {
		t.Fatal("identity changed after restart")
	}
}

func TestSecondCopyFailsWithoutTouchingData(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir, t)
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	time.Sleep(50 * time.Millisecond)
	other := t.TempDir()
	o2 := o
	o2.DataDir = other
	_, err = Start(o2)
	var inUse *ErrInUse
	if !errors.As(err, &inUse) {
		t.Fatalf("want ErrInUse, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "hub.json")); err == nil {
		t.Fatal("data written although the server could not start")
	}
	if _, err := os.Stat(filepath.Join(other, "hub-cert.pem")); err == nil {
		t.Fatal("certificate created although the server could not start")
	}
}
