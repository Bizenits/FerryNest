package hubclient

import "testing"

func TestParseLink(t *testing.T) {
	cases := []struct{ in, hub, kind, code string }{
		{"https://sync.example.com/j/ABCD2345", "https://sync.example.com", "join", "ABCD2345"},
		{"http://1.2.3.4:8080/i/abcd2345/", "http://1.2.3.4:8080", "invite", "ABCD2345"},
		{"sync.example.com:8080", "http://sync.example.com:8080", "", ""},
		{"foldferry://join?link=https%3A%2F%2Fh.example%2Fsub%2Fj%2FQWERTY23", "https://h.example/sub", "join", "QWERTY23"},
		{" https://h.example/j/QWERTY23?utm=x ", "https://h.example", "join", "QWERTY23"},
	}
	for _, c := range cases {
		l, err := ParseLink(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if l.Hub != c.hub || l.Kind != c.kind || l.Code != c.code {
			t.Fatalf("%s: got %+v", c.in, l)
		}
	}
	if LooksLikeLink("hello world") || !LooksLikeLink("https://h.example/j/QWERTY23") {
		t.Fatal("LooksLikeLink")
	}
}

func TestOldSchemeStillWorks(t *testing.T) {
	l, err := ParseLink("opensync://join?link=https%3A%2F%2Fh.example%2Fj%2FQWERTY23")
	if err != nil || l.Code != "QWERTY23" || !LooksLikeLink("opensync://join?link=x") {
		t.Fatalf("old scheme: %+v %v", l, err)
	}
}
