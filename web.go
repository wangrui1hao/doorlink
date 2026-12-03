package main

import (
	"embed"
	"net/http"
)

//go:embed web/*
var webFiles embed.FS

func (s *station) serveWeb(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	files := map[string]string{"/": "web/index.html", "/app.js": "web/app.js", "/style.css": "web/style.css"}
	name, ok := files[r.URL.Path]
	if !ok {
		return false
	}
	content, err := webFiles.ReadFile(name)
	if err != nil {
		http.Error(w, "web asset unavailable", 500)
		return true
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	contentType := "text/html; charset=utf-8"
	if r.URL.Path == "/app.js" {
		contentType = "text/javascript; charset=utf-8"
	}
	if r.URL.Path == "/style.css" {
		contentType = "text/css; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(content)
	return true
}
