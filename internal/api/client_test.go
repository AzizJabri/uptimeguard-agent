package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/platformtest"
)

func TestJobsAreKeptUntilTheyChange(t *testing.T) {
	platform := platformtest.New(t)
	platform.Jobs = `[{"id":1,"url":"tcp://a:1","check_interval":60}]`
	client := &api.Client{URL: platform.URL, Key: platform.Key}
	for _, want := range []bool{true, false} {
		if jobs, changed, err := client.Jobs(context.Background()); err != nil || changed != want || changed != (len(jobs) == 1) {
			t.Error(jobs, changed, err)
		}
	}
	if platform.Unchanged != 1 {
		t.Error("the list was sent again although it was the same")
	}
	client.ForgetJobs()
	if _, changed, err := client.Jobs(context.Background()); err != nil || !changed {
		t.Error(changed, err)
	}
}

func TestKeyIsNotSentElsewhere(t *testing.T) {
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen = true }))
	defer other.Close()
	redirecting := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer redirecting.Close()
	client := &api.Client{URL: redirecting.URL, Key: "upm_1"}
	if err := client.SendStatus(context.Background(), machine.Info{}); !api.HasStatus(err, 307) || stolen {
		t.Error(err, stolen)
	}
}

func TestWhatIsWorthTryingAgain(t *testing.T) {
	platform := platformtest.New(t)
	client := &api.Client{URL: platform.URL, Key: platform.Key}
	for code, temporary := range map[int]bool{400: false, 401: false, 402: false, 429: false, 500: true, 503: true} {
		platform.Answer = code
		if err := client.SendResults(context.Background(), nil); !api.HasStatus(err, code) || api.IsTemporary(err) != temporary || err.Error() != "No." {
			t.Error(code, err)
		}
	}
	platform.Close()
	if err := client.SendResults(context.Background(), nil); !api.IsTemporary(err) || !strings.HasPrefix(err.Error(), "the server can't be reached: ") {
		t.Error(err)
	}
}
