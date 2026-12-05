package daemon

import (
	"encoding/json"
	"testing"
)

func TestEventDTOShapes(t *testing.T) {
	e := EventDTO{Type: "progress", ID: "abc", Bytes: 10, Total: 100}
	got, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"progress","id":"abc","bytes":10,"total":100}`
	if string(got) != want {
		t.Fatalf("EventDTO JSON = %s, want %s", got, want)
	}
}
