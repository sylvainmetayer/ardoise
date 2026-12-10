package main

// Saisie hors ligne : le service worker (sw.js, servi à la racine pour couvrir tout le site), la page de la file
// d'attente et l'identifiant d'idempotence des formulaires. Tout reste facultatif : sans JavaScript, rien ne change.

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"sort"
)

//go:embed sw.js
var swSource string

// newIdem : un identifiant tiré au hasard, pour le champ caché « idem » du formulaire d'ajout.
func newIdem() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// validIdem : un identifiant court, sans rien d'autre que des chiffres hexadécimaux et des tirets (UUID ou newIdem).
func validIdem(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r == '-') {
			return false
		}
	}
	return true
}

// swScript : le service worker, précédé de la version de l'appli (une empreinte de static/ et de sw.js) et de la
// liste des fichiers statiques à garder. Un changement de l'un ou l'autre change le nom du cache : l'ancien est jeté.
func swScript() ([]byte, error) {
	var files []string
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, "/"+p)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		b, err := staticFS.ReadFile(f[1:])
		if err != nil {
			return nil, err
		}
		h.Write([]byte(f + "\x00"))
		h.Write(b)
		h.Write([]byte{0})
	}
	h.Write([]byte(swSource))
	list, _ := json.Marshal(files)
	ver, _ := json.Marshal(hex.EncodeToString(h.Sum(nil))[:16])
	return []byte("const VERSION = " + string(ver) + ";\nconst FILES = " + string(list) + ";\n" + swSource), nil
}

func (s *server) serveSW(w http.ResponseWriter, r *http.Request) {
	body, err := swScript()
	if err != nil {
		http.Error(w, "service worker indisponible", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "no-cache") // le navigateur doit revoir le script à chaque contrôle de mise à jour
	h.Set("Service-Worker-Allowed", "/")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(body)
}

// webOffline : la page des dépenses en attente sur cet appareil (dessinée par static/horsligne.js). Le service worker
// la sert aussi à la place d'une page qu'il n'a pas gardée. Elle ne contient aucune donnée du serveur.
func (s *server) webOffline(w http.ResponseWriter, r *http.Request, c wctx) error {
	c.page.Title = c.page.T("Hors ligne")
	return s.render(w, http.StatusOK, "horsligne.html", c.page)
}
