package client

import nethttp "net/http"

func Notify(url string) error {
	_, err := nethttp.Post(url, "application/json", nil)
	return err
}
