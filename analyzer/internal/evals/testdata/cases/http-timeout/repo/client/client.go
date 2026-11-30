package client

import (
	"net/http"
	"time"
)

type API struct{ c *http.Client }

func Fetch(url string) (*http.Response, error) {
	return http.Get(url)
}

func Do(req *http.Request) (*http.Response, error) {
	return http.DefaultClient.Do(req)
}

func New() *API {
	return &API{c: &http.Client{}}
}

func NewSafe() *API {
	return &API{c: &http.Client{Timeout: 5 * time.Second}}
}

func (a *API) Get(url string) (*http.Response, error) {
	return a.c.Get(url) // method on a configured client: fine
}
