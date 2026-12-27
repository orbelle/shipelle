package main

import (
	"net/http"
	"strings"
	"sync/atomic"
)

type writeCounter struct {
	next http.Handler
	n    atomic.Int64
}

func (c *writeCounter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		for _, prefix := range []string{"/arm/", "/vault/", "/blob/", "/acr/", "/sandbox/"} {
			if strings.HasPrefix(r.URL.Path, prefix) {
				c.n.Add(1)
			}
		}
	}
	c.next.ServeHTTP(w, r)
}

func (c *writeCounter) debug(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]int64{"writes": c.n.Load()})
}
