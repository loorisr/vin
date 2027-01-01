package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

type asset struct {
	data []byte
	mime string
	etag string
}

// staticHandler sert les fichiers embarqués. Le jeton __VERSION__ de sw.js est
// remplacé par une empreinte de tous les fichiers : toute modification du front
// change le service worker, et donc met à jour les téléphones déjà installés.
func staticHandler() http.Handler {
	assets := map[string]asset{}
	all := sha256.New()
	err := fs.WalkDir(webFS, "web", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := webFS.ReadFile(name)
		if err != nil {
			return err
		}
		fmt.Fprintf(all, "%s %d\n", name, len(data))
		all.Write(data)
		assets[strings.TrimPrefix(name, "web")] = asset{data: data, mime: contentType(name)}
		return nil
	})
	if err != nil {
		panic(err) // fichiers embarqués : impossible en pratique
	}
	sw := assets["/sw.js"]
	sw.data = bytes.ReplaceAll(sw.data, []byte("__VERSION__"), []byte(hex.EncodeToString(all.Sum(nil)[:6])))
	assets["/sw.js"] = sw
	for name, a := range assets {
		sum := sha256.Sum256(a.data)
		a.etag = `"` + hex.EncodeToString(sum[:8]) + `"`
		assets[name] = a
	}
	assets["/"] = assets["/index.html"]

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := assets[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", a.mime)
		w.Header().Set("Etag", a.etag)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(a.data))
	})
}

// contentType ne dépend pas de /etc/mime.types, absent de l'image scratch.
func contentType(name string) string {
	switch ext := path.Ext(name); ext {
	case ".webmanifest":
		return "application/manifest+json"
	case ".txt", "":
		return "text/plain; charset=utf-8"
	default:
		return mime.TypeByExtension(ext)
	}
}
