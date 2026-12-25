package ratelimit

import (
	"fmt"
	"testing"
	"time"
)

func TestPauseDoubles(t *testing.T) {
	l := &Limiter{}
	now := time.Now()
	for i := 0; i < 5; i++ {
		if ok, _ := l.Allow("a", now); !ok {
			t.Fatalf("try %d refused", i)
		}
		l.Failed("a", now)
	}
	if ok, wait := l.Allow("a", now); ok || wait != firstPause {
		t.Fatalf("after 5 failures: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("b", now); !ok {
		t.Fatal("another key must not be affected")
	}
	now = now.Add(firstPause)
	if ok, _ := l.Allow("a", now); !ok {
		t.Fatal("still paused after the pause")
	}
	l.Failed("a", now)
	if _, wait := l.Allow("a", now); wait != 2*firstPause {
		t.Fatalf("second pause %v", wait)
	}
	l.OK("a")
	if ok, _ := l.Allow("a", now); !ok {
		t.Fatal("OK must clear the pause")
	}
}

func TestGlobalCapAndSize(t *testing.T) {
	l := &Limiter{PerMinute: 10}
	now := time.Now()
	for i := 0; i < 10; i++ {
		l.Failed(fmt.Sprint(i), now)
	}
	if ok, wait := l.Allow("new", now); ok || wait <= 0 {
		t.Fatal("global cap not applied")
	}
	if ok, _ := l.Allow("new", now.Add(time.Minute)); !ok {
		t.Fatal("global cap must expire")
	}
	big := &Limiter{}
	for i := 0; i < maxKeys+10; i++ {
		big.Failed(fmt.Sprint(i), now)
	}
	if len(big.keys) > maxKeys {
		t.Fatalf("%d keys kept", len(big.keys))
	}
}
