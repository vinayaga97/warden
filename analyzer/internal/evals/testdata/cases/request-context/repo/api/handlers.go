package api

import (
	"context"
	"net/http"
	"time"
)

func lookup(ctx context.Context, id string) string { return id }

func GetUser(w http.ResponseWriter, r *http.Request) {
	name := lookup(context.Background(), r.URL.Query().Get("id"))
	_, _ = w.Write([]byte(name))
}

func GetOrder(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	_, _ = w.Write([]byte(lookup(ctx, "o1")))
}

func Routes(mux *http.ServeMux) {
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_ = lookup(context.TODO(), "health")
	})
}

func BackgroundJob() {
	_ = lookup(context.Background(), "job") // not a handler: fine
}
