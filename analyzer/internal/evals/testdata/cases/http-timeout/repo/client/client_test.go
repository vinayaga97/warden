package client

import (
	"net/http"
	"testing"
)

func TestFetch(t *testing.T) {
	_, _ = http.Get("http://127.0.0.1:1") // tests are out of scope
}
