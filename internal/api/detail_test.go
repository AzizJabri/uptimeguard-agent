package api

import "testing"

func TestReadDetail(t *testing.T) {
	for body, want := range map[string]string{
		`{"detail": "No."}`: "No.", `{"url": ["Bad."], "name": ["Missing."]}`: "name: Missing. url: Bad.", `{"url": ["Bad."]}`: "Bad.", `<html>`: "", `[]`: "",
	} {
		if got := readDetail([]byte(body)); got != want {
			t.Errorf("%s: %q", body, got)
		}
	}
}
