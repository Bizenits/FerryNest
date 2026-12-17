package pake

import "testing"

func run(t *testing.T, codeC, codeS, idS1, idS2 string) bool {
	t.Helper()
	c, cm, err := Start(Client, codeC, "ctx")
	if err != nil {
		t.Fatal(err)
	}
	s, sm, err := Start(Server, codeS, "ctx")
	if err != nil {
		t.Fatal(err)
	}
	ck, err := c.Finish(sm, "dev", idS1)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := s.Finish(cm, "dev", idS2)
	if err != nil {
		t.Fatal(err)
	}
	return Equal(ck.ClientConfirm, sk.ClientConfirm) && Equal(ck.ServerConfirm, sk.ServerConfirm) && Equal(ck.Shared, sk.Shared)
}

func TestPairing(t *testing.T) {
	if !run(t, "482913", "482913", "HUB", "HUB") {
		t.Fatal("same code must agree")
	}
	if run(t, "482913", "482914", "HUB", "HUB") {
		t.Fatal("different codes must not agree")
	}
	if run(t, "482913", "482913", "HUB", "OTHER") {
		t.Fatal("different hub identities must not agree")
	}
}

func TestBadMessage(t *testing.T) {
	c, _, _ := Start(Client, "1", "ctx")
	if _, err := c.Finish([]byte{4, 1, 2}, "a", "b"); err == nil {
		t.Fatal("garbage accepted")
	}
}
