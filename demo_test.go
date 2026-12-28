package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Un serveur de démonstration ouvert à tous ne garde aucun fichier envoyé : ni pièce jointe, ni import.
func TestDemo(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.demo = "Remote-User", true
	if status, msg, err := srv.savePiece("p", 1, []byte("%PDF-1.4"), "a.pdf"); status != 403 || err != nil {
		t.Errorf("pièce acceptée : %d %q %v", status, msg, err)
	} else if _, ok := en[msg]; !ok {
		t.Errorf("message non traduit : %q", msg)
	}
	alice := browser{t, srv.routes(), "alice"}
	if rec := alice.do("POST", "/projets/importer", url.Values{}); rec.Code != 403 {
		t.Errorf("import : code %d", rec.Code)
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 0 {
		t.Errorf("projet créé par l'import : %v", ids)
	}
	// La page le dit et ne montre pas le formulaire qu'elle refuserait.
	if body := alice.page("/projets"); !strings.Contains(body, "Démonstration publique") || !strings.Contains(body, "https://ardoise.sylvain.dev/og-fr.png") || strings.Contains(body, "/projets/importer") {
		t.Error("page des projets : bandeau absent ou formulaire d'import montré")
	}
	srv.demo = false
	if body := alice.page("/projets"); strings.Contains(body, "Démonstration publique") || strings.Contains(body, "og:image") || !strings.Contains(body, "/projets/importer") {
		t.Error("hors démonstration : bandeau montré ou formulaire d'import absent")
	}
}

// Base pleine : la démonstration se lit encore mais n'écrit plus rien.
func TestDemoGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || st.size() < fi.Size() || st.size() == 0 {
		t.Fatalf("taille lue : %d (%v)", st.size(), err)
	}
	srv := newServer(st)
	hits := 0
	h := srv.demoGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	do := func(method string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/projets", nil))
		return rec.Code
	}
	srv.demoMax = 1 // déjà dépassée
	if do("GET") != 200 || do("POST") != http.StatusInsufficientStorage || do("DELETE") != http.StatusInsufficientStorage || hits != 1 {
		t.Errorf("base pleine : %d requête(s) passée(s)", hits)
	}
	srv.demoMax = demoMaxBytes
	if do("POST") != 200 {
		t.Error("écriture refusée sous la limite")
	}
}
