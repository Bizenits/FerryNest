package agent

import (
	"reflect"
	"testing"
)

func TestAddressCandidates(t *testing.T) {
	want := []string{"https://nas:22080", "http://nas:22080", "http://nas:8080", "https://nas", "http://nas"}
	if got := addressCandidates("nas"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := addressCandidates("nas:9000"); !reflect.DeepEqual(got, []string{"https://nas:9000", "http://nas:9000"}) {
		t.Fatalf("got %v", got)
	}
}
