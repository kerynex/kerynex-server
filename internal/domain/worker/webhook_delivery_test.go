package worker

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWebhookStaysAtRegisteredEndpoint(t *testing.T) {
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer other.Close()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer endpoint.Close()
	consumer := NewWebhookConsumer(nil)
	code, err := consumer.doPost(endpoint.URL, []byte("{}"), "1", "test")
	if err == nil || code != http.StatusTemporaryRedirect || redirected.Load() != 0 {
		t.Fatal("unexpected webhook redirection")
	}
	code, err = consumer.doPost(endpoint.URL+"/ok", []byte("{}"), "1", "test")
	if err != nil || code != http.StatusNoContent {
		t.Fatal("registered endpoint rejected")
	}
}
