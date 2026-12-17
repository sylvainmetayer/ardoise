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
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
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

// idemKey : la clé réellement réservée. Elle lie l'identifiant du formulaire au projet, à la personne et au contenu
// saisi : un formulaire restauré par le navigateur (retour arrière, onglet dupliqué) puis modifié est une autre
// dépense, pas un rejeu. « as » n'entre pas dans le calcul : seul l'envoi par la file le porte.
func idemKey(pid, uid string, form url.Values) string {
	h := sha256.New()
	h.Write([]byte(pid + "\x00" + uid + "\x00"))
	for _, k := range slices.Sorted(maps.Keys(form)) {
		if k != "as" {
			h.Write([]byte(k + "\x00" + strings.Join(form[k], "\x00") + "\x00"))
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:40]
}

// swScript : le service worker, précédé de la version de l'appli (une empreinte de static/ et de sw.js) et de la
// liste des fichiers statiques à garder. Un changement de l'un ou l'autre change le nom du cache : l'ancien est jeté.
var swScript = sync.OnceValues(buildSW) // static/ est embarqué : le résultat ne change pas

// staticIndex : les fichiers de static/ et l'empreinte de leur contenu (et de sw.js). static/ est embarqué : calculé une fois.
var staticIndex = sync.OnceValues(staticHash)

func staticHash() (files []string, ver string) {
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, "/"+p)
		}
		return err
	})
	if err != nil {
		panic(err) // static/ est dans le binaire : il se lit toujours
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		b, err := staticFS.ReadFile(f[1:])
		if err != nil {
			panic(err)
		}
		h.Write([]byte(f + "\x00"))
		h.Write(b)
		h.Write([]byte{0})
	}
	h.Write([]byte(swSource))
	return files, hex.EncodeToString(h.Sum(nil))[:16]
}

// asset rend l'adresse d'un fichier de static/. Les styles et les scripts portent l'empreinte : après une mise à jour
// l'adresse change, et ni le cache du navigateur ni un service worker plus ancien ne peuvent servir l'ancien fichier.
// Les autres (icônes, polices, manifeste) sont appelés par leur nom depuis le CSS ou le manifeste, et ne bougent guère.
func asset(name string) string {
	if strings.HasSuffix(name, ".css") || strings.HasSuffix(name, ".js") {
		_, ver := staticIndex()
		return "/static/" + name + "?v=" + ver
	}
	return "/static/" + name
}

func buildSW() ([]byte, error) {
	files, v := staticIndex()
	kept := make([]string, len(files))
	for i, f := range files {
		kept[i] = asset(strings.TrimPrefix(f, "/static/")) // les adresses que les pages appellent
	}
	list, _ := json.Marshal(kept)
	ver, _ := json.Marshal(v)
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
